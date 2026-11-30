import { type NuevosDatabase } from '@nuevos/database';
import {
  type ChatSemanticSearchChunk,
  type FileSearchResult,
  RequestTrigger,
  type SemanticSearchSchemaType,
} from '@nuevos/types';
import { and, inArray } from 'drizzle-orm';
import pMap from 'p-map';

import { ChunkModel } from '@/database/models/chunk';
import { DocumentModel } from '@/database/models/document';
import { FileModel } from '@/database/models/file';
import { knowledgeBaseFiles } from '@/database/schemas';
import { readOriginalCharCount } from '@/database/utils/parsedDocument';
import { buildWorkspaceWhere } from '@/database/utils/workspace';
import { ContentChunk } from '@/server/modules/ContentChunk';
import { initModelRuntimeFromDB } from '@/server/modules/ModelRuntime';
import { FileService } from '@/server/services/file';

import { resolveFileEmbeddingModel } from './fileEmbeddingModel';

export interface FileContentResult {
  content: string;
  error?: string;
  fileId: string;
  filename: string;
  metadata?: Record<string, any> | null;
  originalCharCount?: number;
  preview?: string;
  totalCharCount?: number;
  totalLineCount?: number;
}

export interface SemanticSearchForChatResult {
  chunks: ChatSemanticSearchChunk[];
  documents: Array<{ content?: string; id: string; snippet?: string; title?: string }>;
  errors?: { vector?: string };
  fileResults: FileSearchResult[];
  totalResults: number;
}

const groupAndRankFiles = (chunks: ChatSemanticSearchChunk[], topK: number): FileSearchResult[] => {
  const fileMap = new Map<string, FileSearchResult>();

  for (const chunk of chunks) {
    const fileId = chunk.fileId || 'unknown';
    const fileName = chunk.fileName || `File ${fileId}`;

    if (!fileMap.has(fileId)) {
      fileMap.set(fileId, { fileId, fileName, relevanceScore: 0, topChunks: [] });
    }

    fileMap.get(fileId)!.topChunks.push({
      id: chunk.id,
      similarity: chunk.similarity,
      text: chunk.text || '',
    });
  }

  for (const fileResult of fileMap.values()) {
    fileResult.topChunks.sort((a, b) => b.similarity - a.similarity);
    const top3 = fileResult.topChunks.slice(0, 3);
    fileResult.relevanceScore =
      top3.reduce((sum, chunk) => sum + chunk.similarity, 0) / top3.length;
    fileResult.topChunks = top3;
  }

  return Array.from(fileMap.values())
    .sort((a, b) => b.relevanceScore - a.relevanceScore)
    .slice(0, topK);
};

/**
 * Knowledge Base RAG search and file content retrieval service.
 */
export class KnowledgeBaseSearchService {
  private serverDB: NuevosDatabase;
  private userId: string;
  private workspaceId?: string;
  private chunkModel: ChunkModel;
  private documentModel: DocumentModel;
  private fileModel: FileModel;
  private fileService: FileService;
  private contentChunk: ContentChunk;

  constructor(serverDB: NuevosDatabase, userId: string, workspaceId?: string) {
    this.serverDB = serverDB;
    this.userId = userId;
    this.workspaceId = workspaceId;
    this.chunkModel = new ChunkModel(serverDB, userId, workspaceId);
    this.documentModel = new DocumentModel(serverDB, userId, workspaceId);
    this.fileModel = new FileModel(serverDB, userId, workspaceId);
    this.fileService = new FileService(serverDB, userId, workspaceId);
    this.contentChunk = new ContentChunk();
  }

  async semanticSearchForChat(
    input: SemanticSearchSchemaType,
  ): Promise<SemanticSearchForChatResult> {
    const topK = input.topK ?? 20;
    const knowledgeIds = input.knowledgeIds ?? [];

    try {
      const { model, provider } = await resolveFileEmbeddingModel(
        this.serverDB,
        this.userId,
        this.workspaceId,
      );
      const modelRuntime = await initModelRuntimeFromDB(
        this.serverDB,
        this.userId,
        provider,
        this.workspaceId,
      );

      const query = input.query.length > 8000 ? input.query.slice(0, 8000) : input.query;
      const embeddings = await modelRuntime.embeddings(
        { dimensions: 1024, input: query, model },
        { metadata: { trigger: RequestTrigger.SemanticSearch }, user: this.userId },
      );

      let finalFileIds = input.fileIds ?? [];
      if (knowledgeIds.length > 0) {
        const knowledgeFiles = await this.serverDB.query.knowledgeBaseFiles.findMany({
          where: and(
            inArray(knowledgeBaseFiles.knowledgeBaseId, knowledgeIds),
            buildWorkspaceWhere(
              { userId: this.userId, workspaceId: this.workspaceId },
              knowledgeBaseFiles,
            ),
          ),
        });
        finalFileIds = knowledgeFiles.map((f) => f.fileId).concat(finalFileIds);
      }

      const chunks = await this.chunkModel.semanticSearchForChat({
        embedding: embeddings![0],
        fileIds: finalFileIds,
        query: input.query,
        topK,
      });

      const fileResults = groupAndRankFiles(chunks, topK);

      return {
        chunks,
        documents: [],
        fileResults,
        totalResults: chunks.length,
      };
    } catch (error) {
      const err = error as any;
      return {
        chunks: [],
        documents: [],
        errors: { vector: err?.message || err?.errorType || 'Vector search failed' },
        fileResults: [],
        totalResults: 0,
      };
    }
  }

  async getFileContents(ids: string[]): Promise<FileContentResult[]> {
    return pMap(
      ids,
      async (id) => {
        if (id.startsWith('docs_')) {
          const doc = await this.documentModel.findById(id);
          if (!doc) {
            return {
              content: '',
              error: 'Document not found',
              fileId: id,
              filename: `Unknown document ${id}`,
            };
          }
          const content = doc.content ?? '';
          const lines = content.split('\n');
          return {
            content,
            fileId: id,
            filename: doc.title || doc.filename || 'Untitled',
            metadata: doc.metadata,
            originalCharCount: readOriginalCharCount(doc.metadata),
            preview: lines.slice(0, 5).join('\n'),
            totalCharCount: content.length,
            totalLineCount: lines.length,
          };
        }

        const file = await this.fileModel.findById(id);
        if (!file) {
          return {
            content: '',
            error: 'File not found',
            fileId: id,
            filename: `Unknown file ${id}`,
          };
        }

        const doc = await this.documentModel.findByFileId(id);
        let content = doc?.content || '';
        let metadata = doc?.metadata ?? null;

        if (!content) {
          try {
            const bytes = await this.fileService.getFileByteArray(file.url);
            const { chunks } = await this.contentChunk.chunkContent({
              content: bytes,
              fileType: file.fileType,
              filename: file.name,
            });
            content = chunks.map((c) => c.text).join('\n\n');
          } catch (error) {
            return {
              content: '',
              error: `Failed to parse file: ${(error as Error).message}`,
              fileId: id,
              filename: file.name,
            };
          }
        }

        const lines = content.split('\n');
        return {
          content,
          fileId: id,
          filename: file.name,
          metadata,
          originalCharCount: readOriginalCharCount(metadata),
          preview: lines.slice(0, 5).join('\n'),
          totalCharCount: content.length,
          totalLineCount: lines.length,
        };
      },
      { concurrency: 3 },
    );
  }
}
