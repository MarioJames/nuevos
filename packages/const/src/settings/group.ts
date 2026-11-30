import type {
  NuevosGroupChatConfig,
  NuevosGroupFullConfig,
  NuevosGroupMetaConfig,
} from '@nuevos/types';

export const DEFAULT_CHAT_GROUP_CHAT_CONFIG: NuevosGroupChatConfig = {
  allowDM: true,
  openingMessage: '',
  openingQuestions: [],
  revealDM: false,
  systemPrompt: '',
};

export const DEFAULT_CHAT_GROUP_META_CONFIG: NuevosGroupMetaConfig = {
  description: '',
  title: '',
};

export const DEFAULT_CHAT_GROUP_CONFIG: NuevosGroupFullConfig = {
  chat: DEFAULT_CHAT_GROUP_CHAT_CONFIG,
  meta: DEFAULT_CHAT_GROUP_META_CONFIG,
};
