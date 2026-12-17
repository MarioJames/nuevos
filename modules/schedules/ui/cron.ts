/** The plans that people can choose without knowing cron. */
export const kinds = ['hourly', 'daily', 'weekdays', 'weekly', 'custom'] as const;
export type Kind = (typeof kinds)[number];
export interface Plan {
  cron: string;
  /** 0 is Sunday. */
  day: number;
  kind: Kind;
  /** "09:30" */
  time: string;
}

const two = (n: string) => n.padStart(2, '0');

export function parse(cron: string): Plan {
  const plan: Plan = { cron, day: 1, kind: 'custom', time: '09:00' };
  const m = /^(\d{1,2}) (\*|\d{1,2}) \* \* (\*|1-5|[0-6])$/.exec(cron.trim());
  if (!m) return plan;
  const [, minute, hour, days] = m;
  if (hour === '*') return days === '*' ? { ...plan, kind: 'hourly', time: `00:${two(minute)}` } : plan;
  const at = { ...plan, time: `${two(hour)}:${two(minute)}` };
  if (days === '*') return { ...at, kind: 'daily' };
  if (days === '1-5') return { ...at, kind: 'weekdays' };
  return { ...at, day: Number(days), kind: 'weekly' };
}

export function format({ cron, day, kind, time }: Plan) {
  const [hour, minute] = time.split(':').map(Number);
  return { custom: cron.trim(), daily: `${minute} ${hour} * * *`, hourly: `${minute} * * * *`, weekdays: `${minute} ${hour} * * 1-5`, weekly: `${minute} ${hour} * * ${day}` }[kind];
}
