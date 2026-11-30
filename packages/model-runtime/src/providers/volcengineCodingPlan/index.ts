import { ModelProvider } from '@nuevos/model-bank';

import { createOpenAICompatibleRuntime } from '../../core/openaiCompatible';
import { processMultiProviderModelList } from '../../utils/modelParse';

export const NuevosVolcengineCodingPlanAI = createOpenAICompatibleRuntime({
  baseURL: 'https://ark.cn-beijing.volces.com/api/coding/v3',
  chatCompletion: {
    handlePayload: (payload) => {
      const { model, thinking, ...rest } = payload;

      return {
        ...rest,
        ...(thinking?.type === 'enabled' &&
          thinking?.budget_tokens !== 0 && {
            enable_thinking: true,
            thinking_budget: thinking?.budget_tokens || undefined,
          }),
        model,
        stream: true,
        ...(payload.tools && {
          parallel_tool_calls: true,
        }),
      } as any;
    },
  },
  debug: {
    chatCompletion: () => process.env.DEBUG_VOLCENGINE_CODING_PLAN_CHAT_COMPLETION === '1',
  },
  models: async () => {
    const { volcenginecodingplan } = await import('@nuevos/model-bank');
    return processMultiProviderModelList(
      volcenginecodingplan.map((m: { id: string }) => ({ id: m.id })),
      'volcenginecodingplan',
    );
  },
  provider: ModelProvider.VolcengineCodingPlan,
});
