import { Alert, Button, createStaticStyles, cssVar, Empty, Flexbox, Input, Modal, Skeleton, Text, toast } from '@lobehub/ui';
import { PageHeader } from '@lobehub/ui/dashboard';
import { Action, api, ApiError, call, DialogAction, text, useCan, useLanguage, useSignal, useT, type Schemas } from '@nuevos/ui';
import { CircleCheck, Copy, Download, Pencil, Trash2 } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import useSWR from 'swr';

type Device = Schemas['DevicesDevice'];
type Pairing = Schemas['DevicesPairing'];

const styles = createStaticStyles(({ css, cssVar }) => ({
  cell: css`
    padding: 8px; border-block-end: 1px solid ${cssVar.colorBorderSecondary};
    color: ${cssVar.colorText}; vertical-align: middle; overflow-wrap: anywhere;
  `,
  code: css`
    max-height: 240px; overflow: auto; margin: 0; padding: 8px 12px; border-radius: 8px;
    font-size: 12px; white-space: pre-wrap; word-break: break-word;
    background: ${cssVar.colorFillTertiary}; color: ${cssVar.colorTextSecondary};
  `,
  dot: css`
    display: inline-block; flex: none; inline-size: 8px; block-size: 8px; border-radius: 50%;
    background: ${cssVar.colorSuccess};
  `,
  head: css`
    padding: 8px; border-block-end: 1px solid ${cssVar.colorBorderSecondary};
    color: ${cssVar.colorTextSecondary}; font-weight: 500; text-align: start; vertical-align: bottom;
  `,
  table: css`inline-size: 100%; border-collapse: collapse; font-size: 14px;`,
}));

const reason = (e: unknown) => (e instanceof ApiError ? e.message : text('system', 'errors.internal'));

interface Target {
  arch: string;
  os: string;
}

const TARGETS: Target[] = [
  { arch: 'amd64', os: 'linux' },
  { arch: 'arm64', os: 'linux' },
  { arch: 'amd64', os: 'darwin' },
  { arch: 'arm64', os: 'darwin' },
  { arch: 'amd64', os: 'windows' },
  { arch: 'arm64', os: 'windows' },
];

const fileOf = (target: Target) => `nuevos-device-${target.os}-${target.arch}${target.os === 'windows' ? '.exe' : ''}`;

interface UAData {
  architecture?: string;
  bitness?: string;
  getHighEntropyValues?: (hints: string[]) => Promise<{ architecture?: string; bitness?: string; platform?: string }>;
  platform?: string;
}

const uaData = (): UAData | undefined => (navigator as Navigator & { userAgentData?: UAData }).userAgentData;

const archOf = (text: string): string => {
  const s = text.toLowerCase();
  if (s.includes('arm64') || s.includes('aarch64')) return 'arm64';
  if (s.includes('x86') || s.includes('amd64') || s.includes('x64') || s.includes('win64') || s.includes('intel')) return 'amd64';
  if (s.includes('arm')) return 'arm64';
  return 'amd64';
};

const osOf = (text: string): string => {
  const s = text.toLowerCase();
  if (s.includes('win')) return 'windows';
  if (s.includes('mac')) return 'darwin';
  return 'linux';
};

/** The download for this browser's system, from navigator hints when there are any. */
function detectTarget(): Target {
  const data = uaData();
  const text = `${data?.platform ?? ''} ${navigator.platform ?? ''} ${navigator.userAgent ?? ''}`;
  return { arch: archOf(`${data?.architecture ?? ''} ${text}`), os: osOf(text) };
}

function Rename({ device, onDone }: { device: Device; onDone: () => void }) {
  const t = useT('devices');
  const [draft, setDraft] = useState(device.name);
  const count = [...draft.trim()].length;
  return (
    <DialogAction
      do={async () => {
        await call(api.PATCH('/v1/devices/items/{id}', { body: { name: draft.trim() }, params: { path: { id: device.id } } }));
        onDone();
      }}
      icon={Pencil}
      label={t('rename')}
      needs="devices:write"
      onOpen={() => setDraft(device.name)}
      ready={count >= 1 && count <= 64}
      submit={text('system', 'save')}
      success={t('renamed')}
      title={t('rename')}
    >
      <Flexbox gap={8}>
        <Input autoFocus label={t('name')} maxLength={64} onChange={(e) => setDraft(e.target.value)} value={draft} />
        {(count < 1 || count > 64) && <Text type="danger">{t('error.name')}</Text>}
      </Flexbox>
    </DialogAction>
  );
}

function Failed({ error, retry }: { error: unknown; retry: () => void }) {
  return (
    <Flexbox gap={12}>
      <Alert title={reason(error)} type="error" />
      <Flexbox>
        <Button onClick={retry}>{text('system', 'retry')}</Button>
      </Flexbox>
    </Flexbox>
  );
}

export default function Devices() {
  const t = useT('devices');
  const language = useLanguage();
  const canWrite = useCan('devices:write');
  const list = useSWR('devices/items', () => call(api.GET('/v1/devices/items')));
  useSignal('devices', () => void list.mutate());
  const items = list.data?.items ?? [];
  const reload = () => void list.mutate();

  const [pairOpen, setPairOpen] = useState(false);
  const [pairing, setPairing] = useState<Pairing | null>(null);
  const [pairError, setPairError] = useState<unknown>(null);
  const [connected, setConnected] = useState<Device | null>(null);
  const [now, setNow] = useState(() => Date.now());
  const [target, setTarget] = useState<Target>(detectTarget);
  const baseline = useRef<Set<string> | null>(null);

  // The browser freezes some hints; the precise architecture is there on request.
  useEffect(() => {
    let alive = true;
    uaData()
      ?.getHighEntropyValues?.(['architecture', 'bitness', 'platform'])
      .then((v) => {
        if (!alive || !v) return;
        setTarget((prev) => {
          const a = (v.architecture ?? '').toLowerCase();
          const arch = a.includes('arm') ? 'arm64' : a.includes('x86') ? 'amd64' : prev.arch;
          return { arch, os: v.platform ? osOf(v.platform) : prev.os };
        });
      })
      .catch(() => undefined);
    return () => {
      alive = false;
    };
  }, []);

  const startPairing = async () => {
    setPairError(null);
    try {
      const next = await call(api.POST('/v1/devices/pairings'));
      setPairing(next);
      setPairError(null);
      setNow(Date.now());
    } catch (e) {
      setPairing(null);
      setPairError(e);
    }
  };

  const openPair = () => {
    baseline.current = list.data ? new Set(list.data.items.map((d) => d.id)) : null;
    setPairing(null);
    setPairError(null);
    setConnected(null);
    setNow(Date.now());
    setPairOpen(true);
    void startPairing();
  };

  const closePair = () => {
    setPairOpen(false);
    setPairing(null);
    setPairError(null);
    setConnected(null);
    baseline.current = null;
  };

  // A device that was not there when the dialog opened is the one just paired.
  useEffect(() => {
    if (!pairOpen || !list.data) return;
    if (baseline.current === null) {
      baseline.current = new Set(list.data.items.map((d) => d.id));
      return;
    }
    const known = baseline.current;
    const found = list.data.items.find((d) => !known.has(d.id));
    if (found) setConnected(found);
  }, [pairOpen, list.data]);

  useEffect(() => {
    if (!pairOpen || !pairing || connected) return;
    const id = setInterval(() => setNow(Date.now()), 15_000);
    return () => clearInterval(id);
  }, [pairOpen, pairing, connected]);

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

  const osLabel = (os: string) =>
    os === 'linux' ? t('system.linux') : os === 'darwin' ? t('system.darwin') : os === 'windows' ? t('system.windows') : os;

  const copyCommand = async () => {
    if (!pairing) return;
    try {
      await navigator.clipboard.writeText(pairing.command);
      toast.success(t('pair.copied'));
    } catch {
      toast.error(t('pair.copy_failed'));
    }
  };

  const others = TARGETS.filter((x) => !(x.os === target.os && x.arch === target.arch));
  const minutes = pairing ? Math.max(0, Math.ceil((new Date(pairing.expires_at).getTime() - now) / 60_000)) : 0;
  const noUrl = pairError instanceof ApiError && pairError.code === 'no_url';

  return (
    <>
      <PageHeader
        action={canWrite ? <Button onClick={openPair} type="primary">{t('connect')}</Button> : undefined}
        description={t('description')}
        title={t('title')}
      />
      <Flexbox gap={24} style={{ marginBlockStart: 24, maxWidth: 820 }}>
        {list.error ? (
          <Failed error={list.error} retry={reload} />
        ) : !list.data ? (
          <Skeleton />
        ) : items.length === 0 ? (
          <Empty description={t('empty')}>
            {canWrite && (
              <Button onClick={openPair} type="primary">
                {t('connect')}
              </Button>
            )}
          </Empty>
        ) : (
          <table className={styles.table}>
            <thead>
              <tr>
                <th className={styles.head} scope="col">{t('name')}</th>
                <th className={styles.head} scope="col">{t('system')}</th>
                <th className={styles.head} scope="col">{t('status')}</th>
                <th className={styles.head} scope="col">{text('system', 'actions')}</th>
              </tr>
            </thead>
            <tbody>
              {items.map((d) => (
                <tr key={d.id}>
                  <td className={styles.cell}>
                    <Text>{d.name}</Text>
                  </td>
                  <td className={styles.cell}>
                    <Flexbox gap={2}>
                      <Text>{osLabel(d.os)}</Text>
                      <Text type="secondary">{d.arch}</Text>
                    </Flexbox>
                  </td>
                  <td className={styles.cell}>
                    {d.online ? (
                      <Flexbox align="center" gap={8} horizontal>
                        <span aria-hidden className={styles.dot} />
                        <Text>{t('online')}</Text>
                      </Flexbox>
                    ) : d.seen_at ? (
                      <Flexbox gap={2}>
                        <Text>{t('offline')}</Text>
                        <Text type="secondary">{t('last_seen', { time: ago(d.seen_at) })}</Text>
                      </Flexbox>
                    ) : (
                      <Text type="secondary">{t('never')}</Text>
                    )}
                  </td>
                  <td className={styles.cell}>
                    <Flexbox gap={8} horizontal>
                      <Rename device={d} onDone={reload} />
                      <Action
                        confirm={{ content: t('remove.content'), title: t('remove.title', { name: d.name }) }}
                        danger
                        do={async () => {
                          await call(api.DELETE('/v1/devices/items/{id}', { params: { path: { id: d.id } } }));
                          reload();
                        }}
                        icon={Trash2}
                        label={t('remove')}
                        needs="devices:write"
                        success={t('removed')}
                      />
                    </Flexbox>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </Flexbox>

      <Modal
        footer={
          connected ? (
            <Button onClick={closePair} type="primary">
              {t('pair.done')}
            </Button>
          ) : (
            <Button onClick={closePair}>{text('system', 'cancel')}</Button>
          )
        }
        onCancel={closePair}
        open={pairOpen}
        title={t('connect')}
        width={640}
      >
        {pairError ? (
          <Flexbox gap={12}>
            <Alert title={noUrl ? t('pair.no_url') : reason(pairError)} type="error" />
            {!noUrl && (
              <Flexbox>
                <Button onClick={() => void startPairing()}>
                  {text('system', 'retry')}
                </Button>
              </Flexbox>
            )}
          </Flexbox>
        ) : connected ? (
          <Flexbox align="center" gap={12} horizontal style={{ paddingBlock: 12 }}>
            <span style={{ color: cssVar.colorSuccess, display: 'inline-flex' }}>
              <CircleCheck size={20} />
            </span>
            <Text>{t('pair.connected', { name: connected.name })}</Text>
          </Flexbox>
        ) : !pairing ? (
          <Skeleton />
        ) : (
          <Flexbox gap={20}>
            <Flexbox gap={10}>
              <Text weight={500}>{t('pair.step1')}</Text>
              <Flexbox>
                <Button download={fileOf(target)} href={`/downloads/${fileOf(target)}`} icon={Download} type="primary">
                  {t('pair.download', { system: `${osLabel(target.os)} ${target.arch}` })}
                </Button>
              </Flexbox>
              <Flexbox gap={4}>
                <Text type="secondary">{t('pair.other')}</Text>
                <Flexbox gap={4} horizontal style={{ flexWrap: 'wrap' }}>
                  {others.map((o) => (
                    <Button download={fileOf(o)} href={`/downloads/${fileOf(o)}`} key={fileOf(o)} size="small" type="text">
                      {`${osLabel(o.os)} ${o.arch}`}
                    </Button>
                  ))}
                </Flexbox>
              </Flexbox>
            </Flexbox>
            <Flexbox gap={10}>
              <Text weight={500}>{t('pair.step2')}</Text>
              <Flexbox align="flex-start" gap={8} horizontal>
                <pre className={styles.code} style={{ flex: 1 }}>{pairing.command}</pre>
                <Button icon={Copy} onClick={() => void copyCommand()}>
                  {t('pair.copy')}
                </Button>
              </Flexbox>
              <Text type="secondary">
                {t('pair.note')} {t('pair.remaining', { minutes })}
              </Text>
            </Flexbox>
          </Flexbox>
        )}
      </Modal>
    </>
  );
}
