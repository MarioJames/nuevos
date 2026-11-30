export enum RecommendedSkillType {
  Builtin = 'builtin',
  Composio = 'composio',
  Nuevos = 'nuevos',
}

export interface RecommendedSkillItem {
  id: string;
  type: RecommendedSkillType;
}

export const RECOMMENDED_SKILLS: RecommendedSkillItem[] = [
  // Builtin skills
  { id: 'nuevos-agent', type: RecommendedSkillType.Builtin },
  { id: 'nuevos-skill-store', type: RecommendedSkillType.Builtin },
  { id: 'nuevos-artifacts', type: RecommendedSkillType.Builtin },
  { id: 'nuevos-user-memory', type: RecommendedSkillType.Builtin },
  { id: 'nuevos-cloud-sandbox', type: RecommendedSkillType.Builtin },
  { id: 'nuevos-task', type: RecommendedSkillType.Builtin },
  { id: 'nuevos-agent-documents', type: RecommendedSkillType.Builtin },
  { id: 'nuevos-message', type: RecommendedSkillType.Builtin },
  // Opt-in chat image/video generation: default-installed so Tools can pin them without Skill Store first.
  { id: 'nuevos-image-generation', type: RecommendedSkillType.Builtin },
  { id: 'nuevos-video-generation', type: RecommendedSkillType.Builtin },
  // Nuevos skills
  { id: 'notion', type: RecommendedSkillType.Nuevos },
  { id: 'posthog', type: RecommendedSkillType.Nuevos },
  { id: 'twitter', type: RecommendedSkillType.Nuevos },
  // Composio skills
  { id: 'gmail', type: RecommendedSkillType.Composio },
  { id: 'google-drive', type: RecommendedSkillType.Composio },
  { id: 'google-calendar', type: RecommendedSkillType.Composio },
  { id: 'slack', type: RecommendedSkillType.Composio },
];
