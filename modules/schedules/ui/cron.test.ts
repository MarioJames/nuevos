import { expect, test } from 'bun:test';

import { format, parse } from './cron';

test('what people can choose survives being saved', () => {
  for (const [cron, kind] of Object.entries({ '0 9 * * 1': 'weekly', '30 18 * * 1-5': 'weekdays', '5 * * * *': 'hourly', '5 7 * * *': 'daily' })) {
    expect(parse(cron).kind).toBe(kind as never);
    expect(format(parse(cron))).toBe(cron);
  }
});

test('everything else stays as it was written', () => {
  for (const cron of ['*/5 * * * *', '0 9 1 * *', '0 9 * * 1,3', '0 * * * 1', '0 9 * 2 *']) {
    expect(parse(cron).kind).toBe('custom');
    expect(format(parse(cron))).toBe(cron);
  }
});
