import { AsyncTaskStatus } from '@nuevos/types';
import { Hono } from 'hono';
import { z } from 'zod';

import { getServerDB } from '@/database/core/db-adaptor';
import { AsyncTaskModel } from '@/database/models/asyncTask';
import { getChunkingLoaderType } from '@/libs/document-loaders/loaderType';
import { ContentChunk } from '@/server/modules/ContentChunk';
import { ChunkService } from '@/server/services/chunk';
import { KnowledgeBaseSearchService } from '@/server/services/knowledgeBase';

import { serviceTokenAuth } from '../agent/middlewares/serviceTokenAuth';

const app = new Hono().basePath('/api/rag');

const scope = z.object({
  userId: z.string().trim().min(1),
  workspaceId: z.string().trim().min(1).optional(),
});
const ids = z.array(z.string().trim().min(1));
const chunkInput = z.object({
  content: z.string(),
  encoding: z.enum(['base64', 'utf8']).default('utf8'),
  fileType: z.string().default('text/plain'),
  filename: z.string().trim().min(1),
});
const ingestInput = scope.extend({
  embed: z.boolean().optional(),
  fileId: z.string().trim().min(1),
});
const searchInput = scope.extend({
  fileIds: ids.optional(),
  knowledgeIds: ids.optional(),
  query: z.string().trim().min(1),
  topK: z.number().int().positive().max(100).optional(),
});
const readInput = scope.extend({ ids });

app.get('/health', (c) =>
  c.json({
    ok: true,
    service: '@nuevos/server:rag',
    timestamp: new Date().toISOString(),
  }),
);

app.post('/chunk', serviceTokenAuth(), async (c) => {
  const input = chunkInput.safeParse(await c.req.json().catch(() => undefined));
  if (!input.success) return c.json({ error: 'Invalid chunk request' }, 400);

  const { content, encoding, fileType, filename } = input.data;
  if (!getChunkingLoaderType(filename)) return c.json({ error: 'Unsupported file type' }, 415);
  if (encoding === 'base64' && content && !z.base64().safeParse(content).success) {
    return c.json({ error: 'Invalid base64 content' }, 400);
  }

  const bytes =
    encoding === 'base64' ? Buffer.from(content, 'base64') : new TextEncoder().encode(content);
  try {
    const { chunks } = await new ContentChunk().chunkContent({ content: bytes, fileType, filename });
    return c.json({ chunks, total: chunks.length });
  } catch {
    return c.json({ error: 'Could not parse file content' }, 422);
  }
});

app.post('/ingest', serviceTokenAuth(), async (c) => {
  const input = ingestInput.safeParse(await c.req.json().catch(() => undefined));
  if (!input.success) return c.json({ error: 'Invalid ingest request' }, 400);
  if (!process.env.DATABASE_URL) return c.json({ error: 'Database not configured' }, 503);

  const { embed, fileId, userId, workspaceId } = input.data;
  const db = await getServerDB();
  const chunkService = new ChunkService(db, userId, workspaceId);
  const taskModel = new AsyncTaskModel(db, userId, workspaceId);

  const chunkTaskId = await chunkService.parseFileToChunks(fileId);
  if (!chunkTaskId) return c.json({ error: 'File unavailable or unsupported' }, 422);
  const chunkTask = await taskModel.findById(chunkTaskId);
  if (chunkTask?.status !== AsyncTaskStatus.Success) {
    return c.json({ chunkTaskId, error: 'File chunking failed' }, 422);
  }

  if (!embed) return c.json({ chunkTaskId, ok: true });

  const embeddingTaskId = await chunkService.embeddingFileChunks(fileId);
  const embeddingTask = embeddingTaskId && await taskModel.findById(embeddingTaskId);
  if (!embeddingTask || embeddingTask.status !== AsyncTaskStatus.Success) {
    return c.json({ chunkTaskId, embeddingTaskId, error: 'File embedding failed' }, 422);
  }
  return c.json({ chunkTaskId, embeddingTaskId, ok: true });
});

app.post('/search', serviceTokenAuth(), async (c) => {
  const input = searchInput.safeParse(await c.req.json().catch(() => undefined));
  if (!input.success) return c.json({ error: 'Invalid search request' }, 400);
  if (!process.env.DATABASE_URL) return c.json({ error: 'Database not configured' }, 503);

  const { userId, workspaceId, ...query } = input.data;
  const searchService = new KnowledgeBaseSearchService(await getServerDB(), userId, workspaceId);
  const result = await searchService.semanticSearchForChat(query);
  return c.json(result);
});

app.post('/read', serviceTokenAuth(), async (c) => {
  const input = readInput.safeParse(await c.req.json().catch(() => undefined));
  if (!input.success) return c.json({ error: 'Invalid read request' }, 400);
  if (!process.env.DATABASE_URL) return c.json({ error: 'Database not configured' }, 503);

  const { ids, userId, workspaceId } = input.data;
  const searchService = new KnowledgeBaseSearchService(await getServerDB(), userId, workspaceId);
  return c.json({ files: await searchService.getFileContents(ids) });
});

export default app;
