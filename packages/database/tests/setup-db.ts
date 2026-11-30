import 'fake-indexeddb/auto';

import * as dotenv from 'dotenv';

dotenv.config();

if (process.env.TEST_SERVER_DB === '1') {
  const { afterAll } = await import('vitest');

  afterAll(async () => {
    const { getTestDB } = await import('../src/core/getTestDB');
    const { agentOperations } = await import('../src/schemas');
    const db = await getTestDB();
    await db.delete(agentOperations);
  });
}
