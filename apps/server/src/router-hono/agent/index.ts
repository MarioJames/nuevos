import { Hono } from 'hono';

import { execAgent } from './handlers/execAgent';
import { finalizeAbandoned } from './handlers/finalizeAbandoned';
import { reapOperations } from './handlers/reapOperations';
import { runStep, runStepHealth } from './handlers/runStep';
import { toolResult } from './handlers/toolResult';
import { bearerSecretAuth } from './middlewares/bearerSecretAuth';
import { qstashAuth } from './middlewares/qstashAuth';
import { qstashOrApiKeyAuth } from './middlewares/qstashOrApiKeyAuth';
import { serviceTokenAuth } from './middlewares/serviceTokenAuth';

/**
 * Hono router for `/api/agent/*` runtime harness endpoints.
 */
const app = new Hono().basePath('/api/agent');

app.post('/', qstashOrApiKeyAuth(), execAgent);
app.post('/run', qstashAuth(), runStep);
app.get('/run', runStepHealth);
app.post('/tool-result', serviceTokenAuth(), toolResult);
app.post('/finalize-abandoned', serviceTokenAuth(), finalizeAbandoned);
app.get('/finalize-abandoned', (c) =>
  c.json({
    healthy: true,
    message: 'Agent finalize-abandoned endpoint is running',
    timestamp: new Date().toISOString(),
  }),
);
app.get(
  '/reap-operations',
  bearerSecretAuth(() => process.env.CRON_SECRET),
  reapOperations,
);

export default app;
