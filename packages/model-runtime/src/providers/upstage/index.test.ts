// @vitest-environment node
import { testProvider } from '../../providerTestUtils';
import { NuevosUpstageAI } from './index';

testProvider({
  Runtime: NuevosUpstageAI,
  provider: 'upstage',
  defaultBaseURL: 'https://api.upstage.ai/v1/solar',
  chatDebugEnv: 'DEBUG_UPSTAGE_CHAT_COMPLETION',
  chatModel: 'solar-pro',
});
