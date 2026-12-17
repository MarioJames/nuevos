import { writeFileSync } from 'node:fs';

import { read, types } from './declare.ts';

const d = read();
if (d.problems.length) {
  console.error(d.problems.join('\n'));
  process.exit(1);
}
writeFileSync(`${import.meta.dirname}/src/types.gen.ts`, types(d));
