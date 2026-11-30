// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from 'vitest';

import {
  AsyncTaskErrorType,
  AsyncTaskStatus,
} from '@/types/asyncTask';

import { ChunkService } from './index';

const {
  mockAsyncTaskModelCreate,
  mockAsyncTaskModelUpdate,
  mockChunkContent,
  mockFileModelFindById,
  mockFileModelUpdate,
} = vi.hoisted(() => ({
  mockAsyncTaskModelCreate: vi.fn(),
  mockAsyncTaskModelUpdate: vi.fn(),
  mockChunkContent: vi.fn(),
  mockFileModelFindById: vi.fn(),
  mockFileModelUpdate: vi.fn(),
}));

vi.mock('@/database/models/asyncTask', () => ({
  AsyncTaskModel: vi.fn(function () {
    return {
      create: mockAsyncTaskModelCreate,
      update: mockAsyncTaskModelUpdate,
    };
  }),
}));

vi.mock('@/database/models/file', () => ({
  FileModel: vi.fn(function () {
    return {
      findById: mockFileModelFindById,
      update: mockFileModelUpdate,
    };
  }),
}));

vi.mock('@/server/modules/ContentChunk', () => ({
  ContentChunk: vi.fn(function () {
    return {
      chunkContent: mockChunkContent,
    };
  }),
}));

describe('ChunkService', () => {
  const userId = 'test-user-id';
  const mockDb = {} as any;
  let service: ChunkService;

  beforeEach(() => {
    vi.clearAllMocks();

    mockAsyncTaskModelCreate.mockResolvedValue('task-1');
    mockAsyncTaskModelUpdate.mockResolvedValue(undefined);
    mockChunkContent.mockResolvedValue({ chunks: [{ id: 'chunk-1', index: 0, text: 'chunk' }] });
    mockFileModelFindById.mockResolvedValue({ id: 'file-1', name: 'file-1.pdf' });
    mockFileModelUpdate.mockResolvedValue(undefined);

    service = new ChunkService(mockDb, userId);
  });

  describe('chunkContent', () => {
    it('should delegate chunking to ContentChunk', async () => {
      const params = {
        content: new Uint8Array([1, 2, 3]),
        filename: 'test.md',
        fileType: 'text/markdown',
      };

      const result = await service.chunkContent(params);

      expect(mockChunkContent).toHaveBeenCalledWith(params);
      expect(result).toEqual({ chunks: [{ id: 'chunk-1', index: 0, text: 'chunk' }] });
    });
  });

  it('refuses to start an ingest task for an unknown file', async () => {
    mockFileModelFindById.mockResolvedValue(undefined);

    await expect(service.parseFileToChunks('missing')).resolves.toBeUndefined();
    await expect(service.embeddingFileChunks('missing')).resolves.toBeUndefined();
    expect(mockAsyncTaskModelCreate).not.toHaveBeenCalled();
  });

  it('rejects oversized files before reading from object storage', async () => {
    mockFileModelFindById.mockResolvedValue({
      id: 'large-file', name: 'large-file.pdf', size: 100 * 1024 * 1024 + 1,
    });

    await expect(service.parseFileToChunks('large-file')).resolves.toBe('task-1');
    expect(mockFileModelUpdate).toHaveBeenCalledWith('large-file', { chunkTaskId: 'task-1' });
    expect(mockAsyncTaskModelUpdate).toHaveBeenCalledWith('task-1', {
      error: expect.objectContaining({ name: AsyncTaskErrorType.FileTooLargeToParse }),
      status: AsyncTaskStatus.Error,
    });
  });

  it('leaves an existing task alone when skipExist is set', async () => {
    mockFileModelFindById.mockResolvedValue({ name: 'file.txt', chunkTaskId: 'previous-task' });
    await expect(service.parseFileToChunks('file-1', true)).resolves.toBeUndefined();
    expect(mockAsyncTaskModelCreate).not.toHaveBeenCalled();
  });
});
