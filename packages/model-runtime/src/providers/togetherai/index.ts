import type { ChatModelCard } from '@nuevos/types';
import { ModelProvider } from '@nuevos/model-bank';

import type { OpenAICompatibleFactoryOptions } from '../../core/openaiCompatible';
import { createOpenAICompatibleRuntime } from '../../core/openaiCompatible';
import type { TogetherAIModel } from './type';

export const params = {
  baseURL: 'https://api.together.xyz/v1',
  constructorOptions: {
    defaultHeaders: {
      'X-Title': 'Nuevos Chat',
    },
  },
  debug: {
    chatCompletion: () => process.env.DEBUG_TOGETHERAI_CHAT_COMPLETION === '1',
  },
  models: async ({ client }) => {
    const { DEFAULT_MODEL_LIST } = await import('@nuevos/model-bank');

    const visionKeywords = ['qvq', 'vision'];

    const reasoningKeywords = ['deepseek-r1', 'qwq'];

    client.baseURL = 'https://api.together.xyz/api';

    const modelsPage = (await client.models.list()) as any;
    const modelList: TogetherAIModel[] = modelsPage.body;

    return modelList
      .map((model) => {
        const knownModel = DEFAULT_MODEL_LIST.find(
          (m) => model.id.toLowerCase() === m.id.toLowerCase(),
        );

        return {
          contextWindowTokens: knownModel?.contextWindowTokens ?? undefined,
          description: model.description,
          displayName: model.display_name,
          enabled: knownModel?.enabled || false,
          functionCall:
            model.description?.toLowerCase().includes('function calling') ||
            knownModel?.abilities?.functionCall ||
            false,
          id: model.id,
          maxOutput: model.context_length,
          reasoning:
            reasoningKeywords.some((keyword) => model.id.toLowerCase().includes(keyword)) ||
            knownModel?.abilities?.reasoning ||
            false,
          tokens: model.context_length,
          vision:
            model.description?.toLowerCase().includes('vision') ||
            visionKeywords.some((keyword) => model.id?.toLowerCase().includes(keyword)) ||
            knownModel?.abilities?.vision ||
            false,
        };
      })
      .filter(Boolean) as ChatModelCard[];
  },
  provider: ModelProvider.TogetherAI,
} satisfies OpenAICompatibleFactoryOptions;

export const NuevosTogetherAI = createOpenAICompatibleRuntime(params);

export type { TogetherAIModel } from './type';
