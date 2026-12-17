import { ActionIcon, Alert, Badge, Button, createStaticStyles, cssVar, Empty, Flexbox, Icon, Popover, Skeleton, Text } from '@lobehub/ui';
import { api, call, type Schemas, useLanguage, useT } from '@nuevos/ui';
import { Bell, CircleCheck, CircleX, Clock } from 'lucide-react';
import { useState } from 'react';
import { useNavigate } from 'react-router';
import useSWR, { mutate } from 'swr';

type Item = Schemas['NoticesItem'];

const KEY = 'notices/items';

const styles = createStaticStyles(({ css, cssVar }) => ({
  row: css`
    display: flex; gap: 8px; align-items: flex-start;
    box-sizing: border-box; width: 100%; padding: 8px; border: 0; border-radius: ${cssVar.borderRadius};
    font: inherit; text-align: start; background: transparent; cursor: pointer;
    &:hover { background: ${cssVar.colorFillQuaternary}; }
    &:focus-visible { outline: 2px solid ${cssVar.colorPrimary}; outline-offset: -2px; }
  `,
  text: css`overflow: hidden; flex: 1; min-width: 0;`,
  title: css`display: -webkit-box; overflow: hidden; -webkit-box-orient: vertical; -webkit-line-clamp: 2; word-break: break-word;`,
}));

const kinds = {
  done: { color: cssVar.colorSuccess, icon: CircleCheck, key: 'kind.done' },
  failed: { color: cssVar.colorError, icon: CircleX, key: 'kind.failed' },
  waiting: { color: cssVar.colorWarning, icon: Clock, key: 'kind.waiting' },
} as const;

/** The bell in the sidebar head: unread notices, and where each one leads. */
export default function NoticesBell() {
  const t = useT('notices');
  const language = useLanguage();
  const navigate = useNavigate();
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const { data, error } = useSWR(KEY, () => call(api.GET('/v1/notices/items')), {
    refreshInterval: () => (document.visibilityState === 'visible' ? 30_000 : 0),
    revalidateOnFocus: true,
  });
  const items = data?.items ?? [];
  const ago = (iso: string) => {
    const seconds = Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000);
    if (seconds < 60) return t('ago.now');
    const format = new Intl.RelativeTimeFormat(language, { numeric: 'always', style: 'long' });
    const minutes = Math.floor(seconds / 60);
    if (minutes < 60) return format.format(-minutes, 'minute');
    const hours = Math.floor(minutes / 60);
    if (hours < 24) return format.format(-hours, 'hour');
    const days = Math.floor(hours / 24);
    if (days < 30) return format.format(-days, 'day');
    return new Intl.DateTimeFormat(language, { dateStyle: 'medium' }).format(new Date(iso));
  };
  const read = async (keys?: string[]) => {
    await call(api.PUT('/v1/notices/read', { body: keys ? { keys } : {} })).catch(() => undefined);
    void mutate(KEY);
  };
  const go = (item: Item) => {
    setOpen(false);
    navigate(item.href);
    if (!item.read_at) void read([item.key]);
  };
  const panel = (
    <Flexbox gap={8} style={{ maxWidth: 'calc(100vw - 32px)', width: 360 }}>
      <Flexbox align="center" horizontal style={{ justifyContent: 'space-between' }}>
        <Text weight={500}>{t('title')}</Text>
        <Button disabled={!data || data.unread === 0} loading={busy} onClick={() => {
          setBusy(true);
          void read().finally(() => setBusy(false));
        }} size="small" type="text">
          {t('read.all')}
        </Button>
      </Flexbox>
      {error ? (
        <Flexbox gap={8}>
          <Alert title={t('failed')} type="error" />
          <Button onClick={() => void mutate(KEY)}>{t('retry')}</Button>
        </Flexbox>
      ) : !data ? (
        <Skeleton />
      ) : items.length === 0 ? (
        <Empty description={t('empty')} />
      ) : (
        <Flexbox gap={2} style={{ maxHeight: '56dvh', overflowY: 'auto' }}>
          {items.map((item) => {
            const kind = kinds[item.kind as keyof typeof kinds];
            return (
              <button className={styles.row} key={item.key} onClick={() => go(item)} title={item.title} type="button">
                <span style={{ color: kind?.color ?? cssVar.colorTextSecondary, display: 'inline-flex', flex: 'none', paddingTop: 2 }}>
                  <Icon icon={kind?.icon ?? Bell} size={18} />
                </span>
                <span className={styles.text}>
                  <span className={styles.title}>
                    <Text weight={item.read_at ? undefined : 600}>{item.title}</Text>
                  </span>
                  <Text type="secondary">
                    {kind ? `${t(kind.key)} · ` : ''}
                    {ago(item.created_at)}
                  </Text>
                </span>
              </button>
            );
          })}
        </Flexbox>
      )}
    </Flexbox>
  );
  return (
    <Popover content={panel} onOpenChange={setOpen} open={open} placement="bottomLeft" trigger="click">
      <Badge count={data?.unread ?? 0} overflowCount={99} size="small">
        <ActionIcon aria-label={t('title')} icon={Bell} size="small" title={t('title')} />
      </Badge>
    </Popover>
  );
}
