import type { ChatModelCard } from '@nuevos/types';
import type { AiModelSettings } from '@nuevos/model-bank';
import { ModelProvider } from '@nuevos/model-bank';

import type { OpenAICompatibleFactoryOptions } from '../../core/openaiCompatible';
import { createOpenAICompatibleRuntime } from '../../core/openaiCompatible';
import { resolveParameters } from '../../core/parameterResolver';

export interface MistralModelCard {
  capabilities: {
    function_calling: boolean;
    vision: boolean;
  };
  description: string;
  id: string;
  max_context_length: number;
}

const adjustableReasoningSettings = {
  extendParams: ['enableReasoning'],
} as const satisfies AiModelSettings;

const isAdjustableReasoningModel = (id: string) =>
  ['mistral-medium-3.5', 'mistral-small-latest', 'mistral-small-2603'].includes(id.toLowerCase());

const resolveReasoningEffort = (payload: any) => {
  if (payload.reasoning_effort) return payload.reasoning_effort;

  if (payload.thinking?.type === 'enabled') return 'high';
  if (payload.thinking?.type === 'disabled') return 'none';
};

export const params = {
  baseURL: 'https://api.mistral.ai/v1',
  chatCompletion: {
    // Mistral API does not support stream_options: { include_usage: true }
    excludeUsage: true,
    handlePayload: (payload) => {
      // Resolve parameters with normalization
      const resolvedParams = resolveParameters(
        { max_tokens: payload.max_tokens, temperature: payload.temperature, top_p: payload.top_p },
        { normalizeTemperature: true },
      );
      const reasoningEffort = resolveReasoningEffort(payload);

      return {
        ...resolvedParams,
        messages: payload.messages as any,
        model: payload.model,
        ...(reasoningEffort && { reasoning_effort: reasoningEffort }),
        stream: true,
        ...(payload.tools && { tools: payload.tools }),
      };
    },
    noUserId: true,
  },
  debug: {
    chatCompletion: () => process.env.DEBUG_MISTRAL_CHAT_COMPLETION === '1',
  },
  models: async ({ client }) => {
    const { DEFAULT_MODEL_LIST } = await import('@nuevos/model-bank');

    const modelsPage = (await client.models.list()) as any;
    const modelList: MistralModelCard[] = modelsPage.data;

    return modelList
      .map((model) => {
        const knownModel = DEFAULT_MODEL_LIST.find(
          (m) => model.id.toLowerCase() === m.id.toLowerCase(),
        );

        return {
          contextWindowTokens: model.max_context_length,
          description: model.description,
          displayName: knownModel?.displayName ?? undefined,
          enabled: knownModel?.enabled || false,
          functionCall: model.capabilities.function_calling,
          id: model.id,
          reasoning: knownModel?.abilities?.reasoning || false,
          settings:
            knownModel?.settings ??
            (isAdjustableReasoningModel(model.id) ? adjustableReasoningSettings : undefined),
          vision: model.capabilities.vision,
        };
      })
      .filter(Boolean) as ChatModelCard[];
  },
  provider: ModelProvider.Mistral,
} satisfies OpenAICompatibleFactoryOptions;

export const NuevosMistralAI = createOpenAICompatibleRuntime(params);
