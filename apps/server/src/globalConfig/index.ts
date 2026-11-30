import { knowledgeEnv } from '@/envs/knowledge';
import { llmEnv } from '@/envs/llm';

import { parseFilesConfig } from './parseFilesConfig';
import { parseSystemAgent } from './parseSystemAgent';

export * from './parseDefaultAgent';
export * from './parseFilesConfig';
export * from './parseSystemAgent';

export const getServerDefaultFilesConfig = () =>
  parseFilesConfig(knowledgeEnv.DEFAULT_FILES_CONFIG);

export const getServerGlobalConfig = async () => ({
  aiProvider: {},
  defaultAgent: {},
  knowledge: getServerDefaultFilesConfig(),
  llm: llmEnv,
  systemAgent: parseSystemAgent(process.env.SYSTEM_AGENT),
});
