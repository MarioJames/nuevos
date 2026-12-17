import type { Entry } from '@nuevos/ui';

import { address, iconOf, listApps } from './installed';

/** The apps of installed plugins in the menu. */
export default async (): Promise<Entry[]> =>
  (await listApps()).items.map((a) => ({ area: a.area, group: 'apps', href: address(a), icon: iconOf(a), label: a.title }));
