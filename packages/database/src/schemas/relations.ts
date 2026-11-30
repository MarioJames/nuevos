import { relations } from 'drizzle-orm';
import { index, pgTable, primaryKey, text, uuid, varchar } from 'drizzle-orm/pg-core';

import { createdAt } from './_helpers';
import { agents, agentsFiles, agentsKnowledgeBases } from './agent';
import { asyncTasks } from './asyncTask';
import { chatGroups, chatGroupsAgents } from './chatGroup';
import { documents, files, knowledgeBases } from './file';
import { messageGroups, messages, messagesFiles, messageTranslates } from './message';
import { chunks, documentChunks, unstructuredChunks } from './rag';
import { sessionGroups, sessions } from './session';
import { threads, topicDocuments, topics } from './topic';
import { users } from './user';
import { workspaces } from './workspace';

export const agentsToSessions = pgTable(
  'agents_to_sessions',
  {
    agentId: text('agent_id')
      .notNull()
      .references(() => agents.id, { onDelete: 'cascade' }),
    sessionId: text('session_id')
      .notNull()
      .references(() => sessions.id, { onDelete: 'cascade' }),
    userId: text('user_id')
      .references(() => users.id, { onDelete: 'cascade' })
      .notNull(),
    workspaceId: text('workspace_id').references(() => workspaces.id, { onDelete: 'cascade' }),
  },
  (t) => [
    primaryKey({ columns: [t.agentId, t.sessionId] }),
    index('agents_to_sessions_session_id_idx').on(t.sessionId),
    index('agents_to_sessions_agent_id_idx').on(t.agentId),
    index('agents_to_sessions_user_id_idx').on(t.userId),
    index('agents_to_sessions_workspace_id_idx').on(t.workspaceId),
  ],
);

export const filesToSessions = pgTable(
  'files_to_sessions',
  {
    fileId: text('file_id')
      .notNull()
      .references(() => files.id, { onDelete: 'cascade' }),
    sessionId: text('session_id')
      .notNull()
      .references(() => sessions.id, { onDelete: 'cascade' }),
    userId: text('user_id')
      .references(() => users.id, { onDelete: 'cascade' })
      .notNull(),
    workspaceId: text('workspace_id').references(() => workspaces.id, { onDelete: 'cascade' }),
  },
  (t) => ({
    pk: primaryKey({ columns: [t.fileId, t.sessionId] }),
    userIdIdx: index('files_to_sessions_user_id_idx').on(t.userId),
    workspaceIdIdx: index('files_to_sessions_workspace_id_idx').on(t.workspaceId),
    fileIdIdx: index('files_to_sessions_file_id_idx').on(t.fileId),
    sessionIdIdx: index('files_to_sessions_session_id_idx').on(t.sessionId),
  }),
);

export const fileChunks = pgTable(
  'file_chunks',
  {
    fileId: varchar('file_id').references(() => files.id, { onDelete: 'cascade' }),
    chunkId: uuid('chunk_id').references(() => chunks.id, { onDelete: 'cascade' }),
    createdAt: createdAt(),
    userId: text('user_id')
      .references(() => users.id, { onDelete: 'cascade' })
      .notNull(),
    workspaceId: text('workspace_id').references(() => workspaces.id, { onDelete: 'cascade' }),
  },
  (t) => ({
    pk: primaryKey({ columns: [t.fileId, t.chunkId] }),
    userIdIdx: index('file_chunks_user_id_idx').on(t.userId),
    workspaceIdIdx: index('file_chunks_workspace_id_idx').on(t.workspaceId),
    fileIdIdx: index('file_chunks_file_id_idx').on(t.fileId),
    chunkIdIdx: index('file_chunks_chunk_id_idx').on(t.chunkId),
  }),
);

export const sessionsRelations = relations(sessions, ({ many, one }) => ({
  agentsToSessions: many(agentsToSessions),
  filesToSessions: many(filesToSessions),
  group: one(sessionGroups, {
    fields: [sessions.groupId],
    references: [sessionGroups.id],
  }),
  user: one(users, {
    fields: [sessions.userId],
    references: [users.id],
  }),
}));

export const agentsRelations = relations(agents, ({ many, one }) => ({
  agentsToSessions: many(agentsToSessions),
  files: many(agentsFiles),
  knowledgeBases: many(agentsKnowledgeBases),
  user: one(users, {
    fields: [agents.userId],
    references: [users.id],
  }),
}));

export const agentsToSessionsRelations = relations(agentsToSessions, ({ one }) => ({
  agent: one(agents, {
    fields: [agentsToSessions.agentId],
    references: [agents.id],
  }),
  session: one(sessions, {
    fields: [agentsToSessions.sessionId],
    references: [sessions.id],
  }),
}));

export const agentsFilesRelations = relations(agentsFiles, ({ one }) => ({
  agent: one(agents, {
    fields: [agentsFiles.agentId],
    references: [agents.id],
  }),
  file: one(files, {
    fields: [agentsFiles.fileId],
    references: [files.id],
  }),
}));

export const agentsKnowledgeBasesRelations = relations(agentsKnowledgeBases, ({ one }) => ({
  agent: one(agents, {
    fields: [agentsKnowledgeBases.agentId],
    references: [agents.id],
  }),
  knowledgeBase: one(knowledgeBases, {
    fields: [agentsKnowledgeBases.knowledgeBaseId],
    references: [knowledgeBases.id],
  }),
}));

export const filesRelations = relations(files, ({ many, one }) => ({
  chunkingTask: one(asyncTasks, {
    fields: [files.chunkTaskId],
    references: [asyncTasks.id],
  }),
  embeddingTask: one(asyncTasks, {
    fields: [files.embeddingTaskId],
    references: [asyncTasks.id],
  }),
  fileChunks: many(fileChunks),
  unstructuredChunks: many(unstructuredChunks),
  user: one(users, {
    fields: [files.userId],
    references: [users.id],
  }),
}));

export const documentsRelations = relations(documents, ({ many, one }) => ({
  documentChunks: many(documentChunks),
  file: one(files, {
    fields: [documents.fileId],
    references: [files.id],
  }),
  user: one(users, {
    fields: [documents.userId],
    references: [users.id],
  }),
}));

export const messagesRelations = relations(messages, ({ many, one }) => ({
  agent: one(agents, {
    fields: [messages.agentId],
    references: [agents.id],
  }),
  messageGroup: one(messageGroups, {
    fields: [messages.messageGroupId],
    references: [messageGroups.id],
  }),
  messagesFiles: many(messagesFiles),
  parent: one(messages, {
    fields: [messages.parentId],
    references: [messages.id],
  }),
  session: one(sessions, {
    fields: [messages.sessionId],
    references: [sessions.id],
  }),
  thread: one(threads, {
    fields: [messages.threadId],
    references: [threads.id],
  }),
  topic: one(topics, {
    fields: [messages.topicId],
    references: [topics.id],
  }),
  translate: one(messageTranslates, {
    fields: [messages.id],
    references: [messageTranslates.id],
  }),
  user: one(users, {
    fields: [messages.userId],
    references: [users.id],
  }),
}));

export const chatGroupsRelations = relations(chatGroups, ({ many, one }) => ({
  agents: many(chatGroupsAgents),
  user: one(users, {
    fields: [chatGroups.userId],
    references: [users.id],
  }),
}));

export const topicDocumentsRelations = relations(topicDocuments, ({ one }) => ({
  document: one(documents, {
    fields: [topicDocuments.documentId],
    references: [documents.id],
  }),
  topic: one(topics, {
    fields: [topicDocuments.topicId],
    references: [topics.id],
  }),
}));
