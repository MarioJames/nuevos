import { Button, createStaticStyles, cx, Empty, Result, Select } from '@lobehub/ui';
import { PageHeader, PageLoading } from '@lobehub/ui/dashboard';
import { api, call, get, text, useCan, useLanguage, useT } from '@nuevos/ui';
import { useState } from 'react';
import useSWR from 'swr';

interface Counts {
  runs: number;
  input_tokens: number;
  cached_tokens: number;
  output_tokens: number;
}

interface Day extends Counts {
  day: string;
}

interface Model extends Counts {
  model: string;
}

interface Agent extends Counts {
  agent: string;
}

interface Summary {
  scope: string;
  total: Counts;
  days: Day[];
  models: Model[];
  agents: Agent[];
}

interface Bar {
  day: string;
  runs: number;
  uncached: number;
  cached: number;
  output: number;
  total: number;
}

interface Tip {
  bar: Bar;
  x: number;
  y: number;
}

interface BreakdownRow {
  key: string;
  label: string;
  counts: Counts;
}

const RANGES = [7, 30, 90] as const;
type Range = (typeof RANGES)[number];

const styles = createStaticStyles(({ css, cssVar }) => ({
  axis: css`
    display: flex; justify-content: space-between; gap: 8px;
    margin-block-start: 8px;
    color: ${cssVar.colorTextTertiary}; font-size: 12px; white-space: nowrap;
  `,
  // The theme of a company may use one colour for several tokens, so this one is mixed from the next.
  barCached: css`background: color-mix(in srgb, ${cssVar.colorPrimary} 35%, ${cssVar.colorBgContainer});`,
  barOutput: css`background: ${cssVar.colorSuccess};`,
  barUncached: css`background: ${cssVar.colorPrimary};`,
  card: css`
    display: flex; flex-direction: column; gap: 6px;
    min-inline-size: 0; padding: 16px; border: 1px solid ${cssVar.colorBorderSecondary}; border-radius: 12px;
    background: ${cssVar.colorBgContainer};
  `,
  cardLabel: css`font-size: 12px; color: ${cssVar.colorTextSecondary};`,
  cardValue: css`overflow-wrap: anywhere; font-size: 24px; font-weight: 600; color: ${cssVar.colorText};`,
  cards: css`
    display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 12px;
    margin-block-start: 20px;
  `,
  cell: css`
    padding: 8px; border-block-end: 1px solid ${cssVar.colorBorderSecondary};
    color: ${cssVar.colorText}; vertical-align: middle; overflow-wrap: anywhere;
  `,
  chart: css`position: relative; margin-block-start: 12px;`,
  chartHead: css`display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 8px;`,
  column: css`
    display: flex; flex: 1; min-inline-size: 0; align-items: stretch; justify-content: flex-end;
    block-size: 100%; border-radius: 4px;
    &:hover { background: ${cssVar.colorFillQuaternary}; }
  `,
  fill: css`block-size: 100%; border-radius: 999px; background: ${cssVar.colorPrimary};`,
  h2: css`margin: 0; font-size: 16px; font-weight: 500; color: ${cssVar.colorText};`,
  head: css`
    padding: 8px; border-block-end: 1px solid ${cssVar.colorBorder};
    color: ${cssVar.colorTextSecondary}; font-weight: 500; text-align: start; vertical-align: bottom;
  `,
  headNum: css`text-align: end; vertical-align: bottom;`,
  legend: css`display: flex; align-items: center; gap: 6px;`,
  legendLabel: css`font-size: 12px; color: ${cssVar.colorTextSecondary};`,
  legends: css`display: flex; flex-wrap: wrap; align-items: center; gap: 12px;`,
  name: css`font-weight: 500;`,
  num: css`text-align: end; font-variant-numeric: tabular-nums; white-space: nowrap;`,
  plot: css`
    display: flex; align-items: flex-end; gap: 2px;
    block-size: 220px; padding-block-start: 8px;
    border-block-end: 1px solid ${cssVar.colorBorderSecondary};
  `,
  section: css`margin-block-start: 24px;`,
  seg: css`display: block; inline-size: 100%;`,
  share: css`display: flex; align-items: center; gap: 8px;`,
  shareText: css`flex: none; min-inline-size: 48px; text-align: end; font-size: 12px; color: ${cssVar.colorTextSecondary}; font-variant-numeric: tabular-nums;`,
  srOnly: css`
    position: absolute; overflow: hidden; inline-size: 1px; block-size: 1px;
    margin: 0; padding: 0; border: 0; clip-path: inset(50%); white-space: nowrap;
  `,
  stack: css`
    display: flex; flex-direction: column-reverse; overflow: hidden;
    inline-size: 100%; border-radius: 4px 4px 0 0;
  `,
  swatch: css`display: inline-block; inline-size: 10px; block-size: 10px; border-radius: 2px;`,
  table: css`inline-size: 100%; border-collapse: collapse; table-layout: fixed; font-size: 12px;`,
  tableWrap: css`margin-block-start: 12px;`,
  tooltip: css`
    position: fixed; z-index: 10; pointer-events: none;
    inline-size: max-content; max-inline-size: 220px;
    padding: 8px 12px; border: 1px solid ${cssVar.colorBorderSecondary}; border-radius: 8px;
    background: ${cssVar.colorBgElevated};
    box-shadow: 0 4px 12px color-mix(in srgb, ${cssVar.colorText} 12%, transparent);
    transform: translate(-50%, -100%);
  `,
  tooltipDay: css`margin-block-end: 6px; font-size: 12px; font-weight: 500; color: ${cssVar.colorText};`,
  tooltipRow: css`display: flex; justify-content: space-between; gap: 12px; font-size: 12px; color: ${cssVar.colorTextSecondary}; font-variant-numeric: tabular-nums;`,
  track: css`flex: 1; block-size: 6px; min-inline-size: 48px; overflow: hidden; border-radius: 999px; background: ${cssVar.colorFillTertiary};`,
}));

function rangeOf(days: Range) {
  const now = new Date();
  const to = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate()));
  const from = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate() - (days - 1)));
  return { from: from.toISOString().slice(0, 10), to: to.toISOString().slice(0, 10) };
}

function Breakdown({ heading, rows, title, total }: { heading: string; rows: BreakdownRow[]; title: string; total: number }) {
  const t = useT('usage');
  const language = useLanguage();
  const compact = (n: number) => new Intl.NumberFormat(language, { notation: 'compact', maximumFractionDigits: 1 }).format(n);
  const exact = (n: number) => new Intl.NumberFormat(language).format(n);
  const percent = (n: number) => new Intl.NumberFormat(language, { style: 'percent', maximumFractionDigits: 1 }).format(n);
  return (
    <section className={styles.section}>
      <h2 className={styles.h2}>{title}</h2>
      <div className={styles.tableWrap}>
        <table className={styles.table}>
          <colgroup>
            <col style={{ width: '24%' }} />
            <col style={{ width: '15%' }} />
            <col style={{ width: '13%' }} />
            <col style={{ width: '15%' }} />
            <col style={{ width: '12%' }} />
            <col style={{ width: '21%' }} />
          </colgroup>
          <thead>
            <tr>
              <th className={styles.head} scope="col">{heading}</th>
              <th className={cx(styles.head, styles.headNum)} scope="col">{t('column.runs')}</th>
              <th className={cx(styles.head, styles.headNum)} scope="col">{t('column.input')}</th>
              <th className={cx(styles.head, styles.headNum)} scope="col">{t('column.cached')}</th>
              <th className={cx(styles.head, styles.headNum)} scope="col">{t('column.output')}</th>
              <th className={cx(styles.head, styles.headNum)} scope="col">{t('column.share')}</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((row) => {
              const tokens = row.counts.input_tokens + row.counts.output_tokens;
              const share = total > 0 ? tokens / total : 0;
              return (
                <tr key={row.key}>
                  <td className={cx(styles.cell, styles.name)}>{row.label}</td>
                  <td className={cx(styles.cell, styles.num)} title={exact(row.counts.runs)}>{compact(row.counts.runs)}</td>
                  <td className={cx(styles.cell, styles.num)} title={exact(row.counts.input_tokens)}>{compact(row.counts.input_tokens)}</td>
                  <td className={cx(styles.cell, styles.num)} title={exact(row.counts.cached_tokens)}>{compact(row.counts.cached_tokens)}</td>
                  <td className={cx(styles.cell, styles.num)} title={exact(row.counts.output_tokens)}>{compact(row.counts.output_tokens)}</td>
                  <td className={styles.cell}>
                    <div className={styles.share}>
                      <div aria-hidden className={styles.track}><div className={styles.fill} style={{ width: `${Math.min(100, share * 100)}%` }} /></div>
                      <span className={styles.shareText}>{percent(share)}</span>
                    </div>
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
    </section>
  );
}

export default function Usage() {
  const t = useT('usage');
  const language = useLanguage();
  const [days, setDays] = useState<Range>(30);
  const [tip, setTip] = useState<Tip>();
  const range = rangeOf(days);
  const summary = useSWR(['usage/summary', range.from, range.to], () => call(api.GET('/v1/usage/summary', { params: { query: { from: range.from, to: range.to } } })));
  const canReadAgents = useCan('agents:read');
  const agents = useSWR(canReadAgents ? ['usage/agents'] : null, () => get<{ items: { id: string; name: string }[] }>('/v1/agents/items?size=200'));
  if (summary.error) {
    return <Result extra={<Button onClick={() => void summary.mutate()}>{text('system', 'retry')}</Button>} status="error" title={t('errors.failed')} />;
  }
  if (!summary.data) return <PageLoading />;

  const data: Summary = summary.data;
  const compact = (n: number) => new Intl.NumberFormat(language, { notation: 'compact', maximumFractionDigits: 1 }).format(n);
  const exact = (n: number) => new Intl.NumberFormat(language).format(n);
  const longDay = (day: string) => new Intl.DateTimeFormat(language, { dateStyle: 'medium', timeZone: 'UTC' }).format(new Date(`${day}T00:00:00Z`));
  const shortDay = (day: string) => new Intl.DateTimeFormat(language, { month: 'short', day: 'numeric', timeZone: 'UTC' }).format(new Date(`${day}T00:00:00Z`));
  const bars: Bar[] = data.days.map((d) => {
    const cached = Math.max(0, d.cached_tokens);
    const uncached = Math.max(0, d.input_tokens - cached);
    const output = Math.max(0, d.output_tokens);
    return { day: d.day, runs: d.runs, uncached, cached, output, total: uncached + cached + output };
  });
  const max = bars.reduce((m, b) => Math.max(m, b.total), 0);
  const axis = bars.length <= 7
    ? bars
    : [0, 0.25, 0.5, 0.75, 1].map((f) => bars[Math.round(f * (bars.length - 1))]).filter((b, i, all) => all.findIndex((x) => x.day === b.day) === i);
  const totalTokens = data.total.input_tokens + data.total.output_tokens;
  const empty = data.total.runs === 0 && data.total.input_tokens === 0 && data.total.cached_tokens === 0 && data.total.output_tokens === 0;
  const agentName = (id: string) => {
    if (!id) return t('agent.none');
    if (id === 'default') return text('agents', 'default.name');
    if (!canReadAgents) return id;
    return agents.data?.items.find((a) => a.id === id)?.name || id;
  };
  const legend = [
    { label: t('legend.uncached'), color: styles.barUncached },
    { label: t('legend.cached'), color: styles.barCached },
    { label: t('legend.output'), color: styles.barOutput },
  ];
  const modelRows: BreakdownRow[] = data.models.map((m) => ({ key: m.model, label: m.model, counts: m }));
  const agentRows: BreakdownRow[] = data.agents.map((a) => ({ key: a.agent, label: agentName(a.agent), counts: a }));

  return (
    <>
      <PageHeader
        action={
          <Select
            aria-label={t('range')}
            onChange={(v) => {
              const next = RANGES.find((r) => String(r) === String(v));
              if (next) setDays(next);
            }}
            options={RANGES.map((n) => ({ label: t(`range.${n}`), value: String(n) }))}
            style={{ width: 160 }}
            value={String(days)}
          />
        }
        description={data.scope === 'own' ? t('description.own') : t('description.all')}
        title={t('title')}
      />
      <div className={styles.cards}>
        {[
          { label: t('total.runs'), value: data.total.runs },
          { label: t('total.input'), value: data.total.input_tokens },
          { label: t('total.cached'), value: data.total.cached_tokens },
          { label: t('total.output'), value: data.total.output_tokens },
        ].map((item) => (
          <div className={styles.card} key={item.label} title={exact(item.value)}>
            <span className={styles.cardLabel}>{item.label}</span>
            <span className={styles.cardValue}>{compact(item.value)}</span>
          </div>
        ))}
      </div>
      {empty ? (
        <div className={styles.section}>
          <Empty description={t('empty')} />
        </div>
      ) : (
        <>
          <section className={styles.section}>
            <div className={styles.chartHead}>
              <h2 className={styles.h2}>{t('chart.title')}</h2>
              <div className={styles.legends}>
                {legend.map((item) => (
                  <div className={styles.legend} key={item.label}>
                    <span aria-hidden className={cx(styles.swatch, item.color)} />
                    <span className={styles.legendLabel}>{item.label}</span>
                  </div>
                ))}
              </div>
            </div>
            <div className={styles.chart}>
              <div aria-label={t('chart.title')} className={styles.plot} onMouseLeave={() => setTip(undefined)} role="img">
                {bars.map((bar) => (
                  <div
                    className={styles.column}
                    key={bar.day}
                    onMouseEnter={(e) => {
                      const r = e.currentTarget.getBoundingClientRect();
                      setTip({ bar, x: r.left + r.width / 2, y: r.top });
                    }}
                  >
                    <div className={styles.stack} style={{ height: `${max > 0 ? (bar.total / max) * 100 : 0}%` }}>
                      <span className={cx(styles.seg, styles.barUncached)} style={{ height: `${bar.total ? (bar.uncached / bar.total) * 100 : 0}%` }} />
                      <span className={cx(styles.seg, styles.barCached)} style={{ height: `${bar.total ? (bar.cached / bar.total) * 100 : 0}%` }} />
                      <span className={cx(styles.seg, styles.barOutput)} style={{ height: `${bar.total ? (bar.output / bar.total) * 100 : 0}%` }} />
                    </div>
                  </div>
                ))}
              </div>
              <div aria-hidden className={styles.axis}>
                {axis.map((bar) => <span key={bar.day}>{shortDay(bar.day)}</span>)}
              </div>
            </div>
            <div className={styles.srOnly}>
              <table>
                <caption>{t('chart.table')}</caption>
                <thead>
                  <tr>
                    <th scope="col">{t('table.day')}</th>
                    <th scope="col">{t('table.runs')}</th>
                    <th scope="col">{t('table.input')}</th>
                    <th scope="col">{t('table.cached')}</th>
                    <th scope="col">{t('table.output')}</th>
                  </tr>
                </thead>
                <tbody>
                  {bars.map((bar) => (
                    <tr key={bar.day}>
                      <th scope="row">{longDay(bar.day)}</th>
                      <td>{exact(bar.runs)}</td>
                      <td>{exact(bar.uncached)}</td>
                      <td>{exact(bar.cached)}</td>
                      <td>{exact(bar.output)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </section>
          <Breakdown heading={t('models.name')} rows={modelRows} title={t('models.title')} total={totalTokens} />
          <Breakdown heading={t('agents.name')} rows={agentRows} title={t('agents.title')} total={totalTokens} />
        </>
      )}
      {tip && (
        <div
          className={styles.tooltip}
          role="tooltip"
          style={{ left: Math.min(Math.max(tip.x, 120), Math.max(120, window.innerWidth - 120)), top: tip.y - 8 }}
        >
          <div className={styles.tooltipDay}>{longDay(tip.bar.day)}</div>
          <div className={styles.tooltipRow}><span>{t('total.runs')}</span><span>{exact(tip.bar.runs)}</span></div>
          <div className={styles.tooltipRow}><span>{t('legend.uncached')}</span><span>{exact(tip.bar.uncached)}</span></div>
          <div className={styles.tooltipRow}><span>{t('legend.cached')}</span><span>{exact(tip.bar.cached)}</span></div>
          <div className={styles.tooltipRow}><span>{t('legend.output')}</span><span>{exact(tip.bar.output)}</span></div>
        </div>
      )}
    </>
  );
}
