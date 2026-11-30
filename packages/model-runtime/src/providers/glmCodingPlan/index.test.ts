// @vitest-environment node
import { ModelProvider } from '@nuevos/model-bank';

import { testProvider } from '../../providerTestUtils';
import { NuevosGLMCodingPlanAI } from './index';

const provider = ModelProvider.GLMCodingPlan;
const defaultBaseURL = 'https://open.bigmodel.cn/api/coding/paas/v4';

testProvider({
  Runtime: NuevosGLMCodingPlanAI,
  provider,
  defaultBaseURL,
  chatDebugEnv: 'DEBUG_GLM_CODING_PLAN_CHAT_COMPLETION',
  chatModel: 'GLM-4.7',
  test: {
    skipAPICall: true,
  },
});
