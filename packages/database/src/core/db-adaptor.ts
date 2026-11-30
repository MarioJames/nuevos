import type { NuevosDatabase } from '../type';
import { getDBInstance } from './web-server';

let cachedDB: NuevosDatabase | null = null;

export const getServerDB = async (): Promise<NuevosDatabase> => {
  if (cachedDB) return cachedDB;

  cachedDB = getDBInstance();
  return cachedDB;
};

/**
 * Lazy proxy for the default database instance so importing server modules
 * does not throw when DATABASE_URL is intentionally omitted (e.g. in-memory mode).
 */
export const serverDB = new Proxy({} as NuevosDatabase, {
  get(_target, prop, receiver) {
    if (!cachedDB) {
      cachedDB = getDBInstance();
    }
    return Reflect.get(cachedDB as object, prop, receiver);
  },
});
