import { inArray } from 'drizzle-orm';

import { users } from '../schemas';
import type { NuevosDatabase } from '../type';

export const deleteTestUsers = async (db: NuevosDatabase, ids?: string[]) => {
  if (ids) {
    await db.delete(users).where(inArray(users.id, ids));
    return;
  }

  await db.delete(users);
};
