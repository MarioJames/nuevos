import { and, eq } from 'drizzle-orm';

import { agents, agentsFiles, agentsKnowledgeBases, files, knowledgeBases } from '../schemas';
import type { NuevosDatabase } from '../type';
import { buildWorkspaceWhere } from '../utils/workspace';

export class AgentModel {
  private userId: string;
  private workspaceId?: string;
  private db: NuevosDatabase;

  constructor(db: NuevosDatabase, userId: string, workspaceId?: string) {
    this.userId = userId;
    this.workspaceId = workspaceId;
    this.db = db;
  }

  getAgentConfigById = async (id: string) => {
    return this.db.query.agents.findFirst({
      where: and(
        eq(agents.id, id),
        buildWorkspaceWhere({ userId: this.userId, workspaceId: this.workspaceId }, agents),
      ),
    });
  };

  getAgentAssignedKnowledge = async (id: string) => {
    const knowledgeBaseResult = await this.db
      .select({
        enabled: agentsKnowledgeBases.enabled,
        id: knowledgeBases.id,
        name: knowledgeBases.name,
      })
      .from(agentsKnowledgeBases)
      .innerJoin(knowledgeBases, eq(agentsKnowledgeBases.knowledgeBaseId, knowledgeBases.id))
      .where(
        and(
          eq(agentsKnowledgeBases.agentId, id),
          buildWorkspaceWhere(
            { userId: this.userId, workspaceId: this.workspaceId },
            agentsKnowledgeBases,
          ),
        ),
      );

    const fileResult = await this.db
      .select({
        enabled: agentsFiles.enabled,
        id: files.id,
        name: files.name,
      })
      .from(agentsFiles)
      .innerJoin(files, eq(agentsFiles.fileId, files.id))
      .where(
        and(
          eq(agentsFiles.agentId, id),
          buildWorkspaceWhere({ userId: this.userId, workspaceId: this.workspaceId }, agentsFiles),
        ),
      );

    return {
      files: fileResult,
      knowledgeBases: knowledgeBaseResult,
    };
  };
}
