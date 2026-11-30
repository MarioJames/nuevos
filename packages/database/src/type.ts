import type { NeonDatabase } from 'drizzle-orm/neon-serverless';
import type { NodePgDatabase } from 'drizzle-orm/node-postgres';

import type * as schema from './schemas';

export type NuevosDatabaseSchema = typeof schema;
export type NuevosDatabase = NodePgDatabase<NuevosDatabaseSchema> | NeonDatabase<NuevosDatabaseSchema>;
export type Transaction = Parameters<Parameters<NuevosDatabase['transaction']>[0]>[0];
