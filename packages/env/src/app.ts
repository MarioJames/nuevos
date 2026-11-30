import { z } from 'zod';

export const getAppConfig = () => ({
  AGENT_GATEWAY_SERVICE_TOKEN: process.env.AGENT_GATEWAY_SERVICE_TOKEN,
  APP_URL: z.url().parse(
    process.env.APP_URL || `http://localhost:${process.env.HONO_PORT || process.env.PORT || 3011}`,
  ),
  enableQueueAgentRuntime: process.env.AGENT_RUNTIME_MODE === 'queue',
});

export const appEnv = getAppConfig();
