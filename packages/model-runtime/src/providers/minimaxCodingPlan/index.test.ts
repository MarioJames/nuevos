// @vitest-environment node
import { ModelProvider } from '@nuevos/model-bank';

import { testProvider } from '../../providerTestUtils';
import { NuevosMinimaxCodingPlanAI } from './index';

const provider = ModelProvider.MinimaxCodingPlan;
const defaultBaseURL = 'https://api.minimaxi.com/v1';

testProvider({
  Runtime: NuevosMinimaxCodingPlanAI,
  provider,
  defaultBaseURL,
  chatDebugEnv: 'DEBUG_MINIMAX_CODING_PLAN_CHAT_COMPLETION',
  chatModel: 'MiniMax-M2.7',
  test: {
    skipAPICall: true,
  },
});
