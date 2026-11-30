// @vitest-environment node
import { ModelProvider } from '@nuevos/model-bank';

import { testProvider } from '../../providerTestUtils';
import { NuevosAi21AI } from './index';

testProvider({
  Runtime: NuevosAi21AI,
  provider: ModelProvider.Ai21,
  defaultBaseURL: 'https://api.ai21.com/studio/v1',
  chatDebugEnv: 'DEBUG_AI21_CHAT_COMPLETION',
  chatModel: 'deepseek-r1',
});
