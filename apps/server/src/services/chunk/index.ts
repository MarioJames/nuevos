import { type NuevosDatabase } from '@nuevos/database';
import {
  AsyncTaskError,
  AsyncTaskErrorType,
  AsyncTaskStatus,
  AsyncTaskType,
  RequestTrigger,
} from '@nuevos/types';

import { AsyncTaskModel } from '@/database/models/asyncTask';
import { ChunkModel } from '@/database/models/chunk';
import { EmbeddingModel } from '@/database/models/embedding';
import { FileModel } from '@/database/models/file';
import { getChunkingLoaderType } from '@/libs/document-loaders/loaderType';
import { type ChunkContentParams, ContentChunk } from '@/server/modules/ContentChunk';
import { initModelRuntimeFromDB } from '@/server/modules/ModelRuntime';
import { FileService } from '@/server/services/file';
import { resolveFileEmbeddingModel } from '@/server/services/knowledgeBase/fileEmbeddingModel';

const MAX_FILE_PARSE_SIZE = 100 * 1024 * 1024; // 100 MB
const EMBEDDING_BATCH_SIZE = 50;

export class ChunkService {
  private serverDB: NuevosDatabase;
  private userId: string;
  private workspaceId?: string;
  private chunkClient: ContentChunk;
  private fileModel: FileModel;
  private chunkModel: ChunkModel;
  private embeddingModel: EmbeddingModel;
  private asyncTaskModel: AsyncTaskModel;
  private fileService: FileService;

  constructor(serverDB: NuevosDatabase, userId: string, workspaceId?: string) {
    this.serverDB = serverDB;
    this.userId = userId;
    this.workspaceId = workspaceId;

    this.chunkClient = new ContentChunk();
    this.fileModel = new FileModel(serverDB, userId, workspaceId);
    this.chunkModel = new ChunkModel(serverDB, userId, workspaceId);
    this.embeddingModel = new EmbeddingModel(serverDB, userId, workspaceId);
    this.asyncTaskModel = new AsyncTaskModel(serverDB, userId, workspaceId);
    this.fileService = new FileService(serverDB, userId, workspaceId);
  }

  async chunkContent(params: ChunkContentParams) {
    return this.chunkClient.chunkContent(params);
  }

  /**
   * Parse a stored file into text chunks and persist them to `chunks` / `file_chunks`.
   */
  async parseFileToChunks(fileId: string, skipExist?: boolean) {
    const file = await this.fileModel.findById(fileId);
    if (!file) return;
    if (skipExist && file.chunkTaskId) return;
    if (!getChunkingLoaderType(file.name)) return;
    if (file.chunkTaskId) {
      const previous = await this.asyncTaskModel.findById(file.chunkTaskId);
      if (previous?.status === AsyncTaskStatus.Success) return file.chunkTaskId;
    }

    const asyncTaskId = await this.asyncTaskModel.create({
      status: file.size > MAX_FILE_PARSE_SIZE ? AsyncTaskStatus.Error : AsyncTaskStatus.Processing,
      type: AsyncTaskType.Chunking,
    });
    await this.fileModel.update(fileId, { chunkTaskId: asyncTaskId });

    if (file.size > MAX_FILE_PARSE_SIZE) {
      await this.asyncTaskModel.update(asyncTaskId, {
        error: new AsyncTaskError(
          AsyncTaskErrorType.FileTooLargeToParse,
          `File size exceeds maximum parse limit (${MAX_FILE_PARSE_SIZE} bytes)`,
        ),
        status: AsyncTaskStatus.Error,
      });
      return asyncTaskId;
    }

    try {
      const content = await this.fileService.getFileByteArray(file.url);
      const { chunks } = await this.chunkClient.chunkContent({
        content,
        fileType: file.fileType,
        filename: file.name,
      });

      await this.chunkModel.bulkCreate(chunks, fileId);
      await this.asyncTaskModel.update(asyncTaskId, { status: AsyncTaskStatus.Success });
    } catch (error) {
      await this.asyncTaskModel.update(asyncTaskId, {
        error: new AsyncTaskError(
          AsyncTaskErrorType.ServerError,
          (error as Error).message || 'Failed to parse file into chunks',
        ),
        status: AsyncTaskStatus.Error,
      });
    }

    return asyncTaskId;
  }

  /**
   * Generate vector embeddings for all unembedded chunks of a file.
   */
  async embeddingFileChunks(fileId: string) {
    const file = await this.fileModel.findById(fileId);
    if (!file) return;
    if (file.embeddingTaskId) {
      const previous = await this.asyncTaskModel.findById(file.embeddingTaskId);
      if (previous?.status === AsyncTaskStatus.Success) return file.embeddingTaskId;
    }

    const asyncTaskId = await this.asyncTaskModel.create({
      status: AsyncTaskStatus.Processing,
      type: AsyncTaskType.Embedding,
    });
    await this.fileModel.update(fileId, { embeddingTaskId: asyncTaskId });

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

      const chunks = await this.chunkModel.getChunksTextByFileId(fileId);
      for (let i = 0; i < chunks.length; i += EMBEDDING_BATCH_SIZE) {
        const batch = chunks.slice(i, i + EMBEDDING_BATCH_SIZE);
        const texts = batch.map((c) => c.text ?? '');
        const vectors = await modelRuntime.embeddings(
          { dimensions: 1024, input: texts, model },
          { metadata: { trigger: RequestTrigger.SemanticSearch }, user: this.userId },
        );

        if (vectors?.length !== batch.length) {
          throw new Error('Embedding provider returned a different number of vectors than requested');
        }
        await this.embeddingModel.bulkCreate(
          batch.map((c, idx) => ({ chunkId: c.id, embeddings: vectors[idx], model })),
        );
      }

      await this.asyncTaskModel.update(asyncTaskId, { status: AsyncTaskStatus.Success });
    } catch (error) {
      await this.asyncTaskModel.update(asyncTaskId, {
        error: new AsyncTaskError(
          AsyncTaskErrorType.ServerError,
          (error as Error).message || 'Failed to embed file chunks',
        ),
        status: AsyncTaskStatus.Error,
      });
    }

    return asyncTaskId;
  }
}
