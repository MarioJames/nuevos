import { KnowledgeBaseIdentifier } from '@nuevos/builtin-tool-knowledge-base';
import { KnowledgeBaseExecutionRuntime } from '@nuevos/builtin-tool-knowledge-base/executionRuntime';

import { AgentModel } from '@/database/models/agent';
import { DocumentModel } from '@/database/models/document';
import { FileModel } from '@/database/models/file';
import { KnowledgeBaseModel } from '@/database/models/knowledgeBase';
import { KnowledgeRepo } from '@/database/repositories/knowledge';
import { FileService } from '@/server/services/file';
import { KnowledgeBaseSearchService } from '@/server/services/knowledgeBase';

import { type ServerRuntimeRegistration } from './types';

export const knowledgeBaseRuntime: ServerRuntimeRegistration = {
  factory: (context) => {
    const { userId, serverDB, agentId, workspaceId } = context;
    if (!userId || !serverDB) {
      throw new Error('userId and serverDB are required for Knowledge Base execution');
    }

    const fileModel = new FileModel(serverDB, userId, workspaceId);
    const knowledgeBaseModel = new KnowledgeBaseModel(serverDB, userId, workspaceId);
    const knowledgeRepo = new KnowledgeRepo(serverDB, userId, workspaceId);
    const documentModel = new DocumentModel(serverDB, userId, workspaceId);
    const fileService = new FileService(serverDB, userId, workspaceId);
    const searchService = new KnowledgeBaseSearchService(serverDB, userId, workspaceId);
    const agentModel = agentId ? new AgentModel(serverDB, userId, workspaceId) : null;

    const resolveAgentKnowledgeBaseIds = async (override?: string[]): Promise<string[]> => {
      if (override && override.length > 0) return override;
      if (!agentModel || !agentId) return [];
      const knowledge = await agentModel.getAgentAssignedKnowledge(agentId);
      return knowledge.knowledgeBases.filter((k) => k.enabled && k.id).map((k) => k.id as string);
    };

    return new KnowledgeBaseExecutionRuntime(
      {
        getFileContents: (fileIds) => searchService.getFileContents(fileIds),
        semanticSearchForChat: async ({ knowledgeIds, query, topK }) => {
          const effectiveKnowledgeIds = await resolveAgentKnowledgeBaseIds(knowledgeIds);
          if (effectiveKnowledgeIds.length === 0) {
            return { chunks: [], documents: [], fileResults: [], searchedKnowledgeBaseIds: [] };
          }
          const result = await searchService.semanticSearchForChat({
            knowledgeIds: effectiveKnowledgeIds,
            query,
            topK,
          });
          return {
            chunks: result.chunks,
            documents: result.documents as any,
            errors: result.errors,
            fileResults: result.fileResults,
            searchedKnowledgeBaseIds: effectiveKnowledgeIds,
          };
        },
      },
      {
        addFilesToKnowledgeBase: (knowledgeBaseId, ids) =>
          knowledgeBaseModel.addFilesToKnowledgeBase(knowledgeBaseId, ids),
        createKnowledgeBase: async ({ description, name }) => {
          const data = await knowledgeBaseModel.create({ description, name });
          return data?.id ?? '';
        },
        getKnowledgeBaseById: async (id) => {
          const item = await knowledgeBaseModel.findById(id);
          if (!item) return undefined;
          return {
            avatar: item.avatar ?? null,
            description: item.description,
            id: item.id,
            name: item.name,
            updatedAt: item.updatedAt,
          };
        },
        getKnowledgeBases: async () => {
          const items = await knowledgeBaseModel.query();
          return items.map((kb) => ({
            avatar: kb.avatar ?? null,
            description: kb.description,
            id: kb.id,
            name: kb.name,
            updatedAt: kb.updatedAt,
          }));
        },
        getKnowledgeItems: async ({ knowledgeBaseId, limit, offset }) => {
          const items = await knowledgeRepo.query({
            includeContent: false,
            knowledgeBaseId,
            limit: limit + 1,
            offset,
          });
          const hasMore = items.length > limit;
          const slice = hasMore ? items.slice(0, limit) : items;
          return {
            hasMore,
            items: slice.map((item) => ({
              fileType: item.fileType,
              id: item.id,
              name: item.name,
              size: item.size,
              sourceType: item.sourceType,
              updatedAt: item.updatedAt,
            })),
          };
        },
        removeFilesFromKnowledgeBase: (knowledgeBaseId, ids) =>
          knowledgeBaseModel.removeFilesFromKnowledgeBase(knowledgeBaseId, ids),
        removeKnowledgeBase: async (id) => {
          await knowledgeBaseModel.deleteWithFiles(id);
        },
      },
      {
        createDocument: async ({ content, fileType, knowledgeBaseId, parentId, title }) => {
          const doc = await documentModel.create({
            content: content ?? '',
            fileType: fileType ?? 'custom/document',
            knowledgeBaseId,
            parentId,
            source: 'agent',
            sourceType: 'api',
            title,
            totalCharCount: (content ?? '').length,
            totalLineCount: (content ?? '').split('\n').length,
          });
          return { id: doc.id };
        },
        getDocumentById: async (id) => {
          const doc = await documentModel.findById(id);
          if (!doc) return undefined;
          return {
            fileType: doc.fileType,
            id: doc.id,
            knowledgeBaseId: doc.knowledgeBaseId,
            parentId: doc.parentId,
            sourceType: doc.sourceType,
            title: doc.title,
          };
        },
        updateDocument: async ({ content, id, parentId, title }) => {
          await documentModel.update(id, {
            ...(content !== undefined
              ? {
                  content,
                  totalCharCount: content.length,
                  totalLineCount: content.split('\n').length,
                }
              : {}),
            ...(parentId !== undefined ? { parentId } : {}),
            ...(title !== undefined ? { title } : {}),
          });
          return { id };
        },
      },
      {
        getFileItemById: async (id) => {
          const item = await fileModel.findById(id);
          if (!item) return undefined;
          return {
            createdAt: item.createdAt,
            fileType: item.fileType,
            id: item.id,
            metadata: (item.metadata as Record<string, any> | null) ?? null,
            name: item.name,
            size: item.size,
            sourceType: 'file',
            updatedAt: item.updatedAt,
            url: await fileService.getFileAccessUrl(item),
          };
        },
        getKnowledgeItems: async ({ category, limit, offset, q, showFilesInKnowledgeBase }) => {
          const items = await knowledgeRepo.query({
            category,
            includeContent: false,
            limit: limit + 1,
            offset,
            q,
            showFilesInKnowledgeBase,
          });
          const hasMore = items.length > limit;
          const slice = hasMore ? items.slice(0, limit) : items;
          return {
            hasMore,
            items: await Promise.all(
              slice.map(async (item) => ({
                createdAt: item.createdAt,
                fileType: item.fileType,
                id: item.id,
                metadata: item.metadata ?? null,
                name: item.name,
                size: item.size,
                sourceType: item.sourceType,
                updatedAt: item.updatedAt,
                url:
                  item.sourceType === 'file'
                    ? await fileService.getFileAccessUrl(item)
                    : item.url || '',
              })),
            ),
          };
        },
      },
    );
  },
  identifier: KnowledgeBaseIdentifier,
};
