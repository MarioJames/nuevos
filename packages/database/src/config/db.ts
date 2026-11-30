import { z } from 'zod';

const dbEnvSchema = z.object({
  DATABASE_DRIVER: z.enum(['neon', 'node']).default('node'),
  DATABASE_POOL_ACQUIRE_TIMEOUT: z.coerce.number().optional(),
  DATABASE_STATEMENT_TIMEOUT: z.coerce.number().optional(),
  DATABASE_TEST_URL: z.string().optional(),
  DATABASE_URL: z.string().optional(),
  KEY_VAULTS_FALLBACK_SECRET: z.string().optional(),
  KEY_VAULTS_SECRET: z.string().optional(),
  REMOVE_GLOBAL_FILE: z.boolean().default(true),
});

export const getServerDBConfig = () =>
  dbEnvSchema.parse({
    DATABASE_DRIVER: process.env.DATABASE_DRIVER || 'node',
    DATABASE_POOL_ACQUIRE_TIMEOUT: process.env.DATABASE_POOL_ACQUIRE_TIMEOUT,
    DATABASE_STATEMENT_TIMEOUT: process.env.DATABASE_STATEMENT_TIMEOUT,
    DATABASE_TEST_URL: process.env.DATABASE_TEST_URL,
    DATABASE_URL: process.env.DATABASE_URL,
    KEY_VAULTS_FALLBACK_SECRET: process.env.KEY_VAULTS_FALLBACK_SECRET,
    KEY_VAULTS_SECRET: process.env.KEY_VAULTS_SECRET,
    REMOVE_GLOBAL_FILE: process.env.DISABLE_REMOVE_GLOBAL_FILE !== '0',
  });

export const serverDBEnv = getServerDBConfig();
