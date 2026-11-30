// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { ChunkModel } from '@/database/models/chunk';
import { DocumentModel } from '@/database/models/document';
import { FileModel } from '@/database/models/file';
import { knowledgeBaseFiles } from '@/database/schemas';
import { buildWorkspaceWhere } from '@/database/utils/workspace';
import { initModelRuntimeFromDB } from '@/server/modules/ModelRuntime';

import { FileService } from '../file';
import { resolveFileEmbeddingModel } from './fileEmbeddingModel';
import { KnowledgeBaseSearchService } from './index';

vi.mock('@/database/models/chunk', () => ({ ChunkModel: vi.fn() }));
vi.mock('@/database/models/document', () => ({ DocumentModel: vi.fn() }));
vi.mock('@/database/models/file', () => ({ FileModel: vi.fn() }));
vi.mock('../file', () => ({ FileService: vi.fn() }));
vi.mock('./fileEmbeddingModel', () => ({ resolveFileEmbeddingModel: vi.fn() }));
vi.mock('@/server/modules/ModelRuntime', () => ({ initModelRuntimeFromDB: vi.fn() }));
vi.mock('@/database/utils/workspace', () => ({
  buildWorkspaceWhere: vi.fn(function () {
    return 'WORKSPACE_SCOPE';
  }),
}));

describe('KnowledgeBaseSearchService', () => {
  const userId = 'user_test';
  let chunkModelMock: any;
  let documentModelMock: any;
  let fileModelMock: any;
  let fileServiceMock: any;
  let serverDB: any;
  let service: KnowledgeBaseSearchService;

  beforeEach(() => {
    vi.clearAllMocks();

    chunkModelMock = { semanticSearchForChat: vi.fn() };
    documentModelMock = { findById: vi.fn(), findByFileId: vi.fn() };
    fileModelMock = { findById: vi.fn() };
    fileServiceMock = { getFileByteArray: vi.fn() };
    serverDB = {
      query: {
        knowledgeBaseFiles: { findMany: vi.fn().mockResolvedValue([]) },
      },
    };

    vi.mocked(ChunkModel).mockImplementation(function () {
      return chunkModelMock;
    });
    vi.mocked(DocumentModel).mockImplementation(function () {
      return documentModelMock;
    });
    vi.mocked(FileModel).mockImplementation(function () {
      return fileModelMock;
    });
    vi.mocked(FileService).mockImplementation(function () {
      return fileServiceMock;
    });

    service = new KnowledgeBaseSearchService(serverDB, userId);
  });

  describe('getFileContents', () => {
    it('reads docs_* directly from documents table without touching files', async () => {
      documentModelMock.findById.mockResolvedValue({
        content: '# Title\n\nBody.',
        filename: 'note.md',
        id: 'docs_abc',
        metadata: { tag: 'note' },
        title: 'Title',
      });

      const result = await service.getFileContents(['docs_abc']);

      expect(documentModelMock.findById).toHaveBeenCalledWith('docs_abc');
      expect(fileModelMock.findById).not.toHaveBeenCalled();
      expect(result[0]).toMatchObject({
        content: '# Title\n\nBody.',
        fileId: 'docs_abc',
        filename: 'Title',
        metadata: { tag: 'note' },
      });
      expect(result[0].error).toBeUndefined();
    });

    it('returns "Document not found" when docs_* id is missing', async () => {
      documentModelMock.findById.mockResolvedValue(undefined);

      const result = await service.getFileContents(['docs_missing']);

      expect(result[0]).toMatchObject({
        content: '',
        error: 'Document not found',
        fileId: 'docs_missing',
      });
      expect(fileModelMock.findById).not.toHaveBeenCalled();
    });

    it('returns parsed content for file_* via documentModel.findByFileId', async () => {
      fileModelMock.findById.mockResolvedValue({ id: 'file_xyz', name: 'doc.pdf' });
      documentModelMock.findByFileId.mockResolvedValue({
        content: 'parsed body',
        metadata: { pages: 2 },
      });

      const result = await service.getFileContents(['file_xyz']);

      expect(documentModelMock.findByFileId).toHaveBeenCalledWith('file_xyz');
      expect(fileServiceMock.getFileByteArray).not.toHaveBeenCalled();
      expect(result[0]).toMatchObject({
        content: 'parsed body',
        fileId: 'file_xyz',
        filename: 'doc.pdf',
        metadata: { pages: 2 },
      });
    });

    it('reads the underlying object when no parsed document exists', async () => {
      fileModelMock.findById.mockResolvedValue({
        fileType: 'text/plain', id: 'file_new', name: 'fresh.txt', url: 'fresh.txt',
      });
      documentModelMock.findByFileId.mockResolvedValue(undefined);
      fileServiceMock.getFileByteArray.mockResolvedValue(new TextEncoder().encode('just parsed'));

      const result = await service.getFileContents(['file_new']);

      expect(fileServiceMock.getFileByteArray).toHaveBeenCalledWith('fresh.txt');
      expect(result[0]).toMatchObject({
        content: 'just parsed',
        fileId: 'file_new',
        filename: 'fresh.txt',
      });
      expect(result[0].error).toBeUndefined();
    });

    it('surfaces a parse failure as an error entry without throwing', async () => {
      fileModelMock.findById.mockResolvedValue({ id: 'file_bad', name: 'bad.pdf' });
      documentModelMock.findByFileId.mockResolvedValue(undefined);
      fileServiceMock.getFileByteArray.mockRejectedValue(new Error('parser exploded'));

      const result = await service.getFileContents(['file_bad']);

      expect(result[0]).toMatchObject({
        content: '',
        error: 'Failed to parse file: parser exploded',
        fileId: 'file_bad',
        filename: 'bad.pdf',
      });
    });

    it('returns "File not found" when file_* id is missing', async () => {
      fileModelMock.findById.mockResolvedValue(undefined);

      const result = await service.getFileContents(['file_missing']);

      expect(result[0]).toMatchObject({
        content: '',
        error: 'File not found',
        fileId: 'file_missing',
      });
    });

    it('handles mixed batch of docs_* and file_* in one call', async () => {
      documentModelMock.findById.mockResolvedValue({
        content: 'note content',
        filename: 'note.md',
        id: 'docs_a',
        title: 'Note',
      });
      fileModelMock.findById.mockResolvedValue({ id: 'file_b', name: 'paper.pdf' });
      documentModelMock.findByFileId.mockResolvedValue({
        content: 'paper content',
        metadata: null,
      });

      const result = await service.getFileContents(['docs_a', 'file_b']);

      expect(result).toHaveLength(2);
      expect(result.find((r) => r.fileId === 'docs_a')?.content).toBe('note content');
      expect(result.find((r) => r.fileId === 'file_b')?.content).toBe('paper content');
    });
  });

  describe('semanticSearchForChat', () => {
    beforeEach(() => {
      vi.mocked(resolveFileEmbeddingModel).mockResolvedValue({
        model: 'text-embedding-3-small',
        provider: 'openai',
      });
      vi.mocked(initModelRuntimeFromDB).mockResolvedValue({
        embeddings: vi.fn().mockResolvedValue([[0.1, 0.2, 0.3]]),
      } as any);
    });

    it('embeds the query with the resolved workspace model', async () => {
      vi.mocked(resolveFileEmbeddingModel).mockResolvedValue({
        model: 'text-embedding-3-large',
        provider: 'azure',
      });
      const embeddings = vi.fn().mockResolvedValue([[0.1, 0.2, 0.3]]);
      vi.mocked(initModelRuntimeFromDB).mockResolvedValue({ embeddings } as any);
      chunkModelMock.semanticSearchForChat.mockResolvedValue([]);

      const scopedService = new KnowledgeBaseSearchService(serverDB, userId, 'workspace-1');
      await scopedService.semanticSearchForChat({ fileIds: ['f1'], query: 'hello' });

      expect(resolveFileEmbeddingModel).toHaveBeenCalledWith(serverDB, userId, 'workspace-1');
      expect(initModelRuntimeFromDB).toHaveBeenCalledWith(serverDB, userId, 'azure', 'workspace-1');
      expect(embeddings).toHaveBeenCalledWith(
        expect.objectContaining({ input: 'hello', model: 'text-embedding-3-large' }),
        expect.anything(),
      );
    });

    it('groups chunks by file and ranks them by average top-3 similarity', async () => {
      chunkModelMock.semanticSearchForChat.mockResolvedValue([
        { id: 'c1', fileId: 'f1', fileName: 'a.pdf', similarity: 0.9, text: 'aaa' },
        { id: 'c2', fileId: 'f1', fileName: 'a.pdf', similarity: 0.8, text: 'bbb' },
        { id: 'c3', fileId: 'f2', fileName: 'b.pdf', similarity: 0.95, text: 'ccc' },
      ]);

      const result = await service.semanticSearchForChat({
        knowledgeIds: ['kb_1'],
        query: 'hello',
        topK: 5,
      });

      expect(result.fileResults).toHaveLength(2);
      // f2 has higher single-chunk similarity → ranked first
      expect(result.fileResults[0].fileId).toBe('f2');
      expect(result.fileResults[1].fileId).toBe('f1');
      // f1's topChunks are sorted desc by similarity
      expect(result.fileResults[1].topChunks.map((c) => c.id)).toEqual(['c1', 'c2']);
      expect(result.chunks).toHaveLength(3);
      expect(result.totalResults).toBe(3);
      expect(result.errors).toBeUndefined();
    });

    it('expands knowledgeIds into file_ids via knowledgeBaseFiles before vector search', async () => {
      serverDB.query.knowledgeBaseFiles.findMany.mockResolvedValue([
        { fileId: 'file_1' },
        { fileId: 'file_2' },
      ]);
      chunkModelMock.semanticSearchForChat.mockResolvedValue([]);

      await service.semanticSearchForChat({
        fileIds: ['file_extra'],
        knowledgeIds: ['kb_x'],
        query: 'hi',
      });

      expect(chunkModelMock.semanticSearchForChat).toHaveBeenCalledWith(
        expect.objectContaining({
          fileIds: ['file_1', 'file_2', 'file_extra'],
        }),
      );
    });

    it('scopes the knowledgeBaseFiles lookup to the caller (no cross-user KB resolution)', async () => {
      serverDB.query.knowledgeBaseFiles.findMany.mockResolvedValue([{ fileId: 'file_1' }]);
      chunkModelMock.semanticSearchForChat.mockResolvedValue([]);

      await service.semanticSearchForChat({
        knowledgeIds: ['kb_victim'],
        query: 'hi',
      });

      // ownership predicate must be built for the caller's userId + table
      expect(buildWorkspaceWhere).toHaveBeenCalledWith(
        { userId, workspaceId: undefined },
        knowledgeBaseFiles,
      );
      // and it must be combined into the actual findMany WHERE clause
      const { where } = serverDB.query.knowledgeBaseFiles.findMany.mock.calls[0][0];
      expect(where).toBeDefined();
    });

    it('reports a vector failure without returning partial matches', async () => {
      chunkModelMock.semanticSearchForChat.mockRejectedValue(new Error('vector search failed'));

      await expect(service.semanticSearchForChat({ fileIds: ['file_1'], query: 'hi' })).resolves
        .toMatchObject({ chunks: [], errors: { vector: 'vector search failed' }, totalResults: 0 });
    });
  });
});
