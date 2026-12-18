import { writeFileSync } from 'node:fs';

import { read, ROOT, types } from './declare.ts';

// The generated types are those of this repository only, even when
// NUEVOS_EXTRA is set in the environment.
const d = read(ROOT, []);
if (d.problems.length) {
  console.error(d.problems.join('\n'));
  process.exit(1);
}
writeFileSync(`${import.meta.dirname}/src/types.gen.ts`, types(d));
