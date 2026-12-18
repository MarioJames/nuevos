import { Alert, Button, Checkbox, createStaticStyles, Empty, Flexbox, Input, Modal, Tabs, Tag, Text } from '@lobehub/ui';
import { PageHeader, PageLoading } from '@lobehub/ui/dashboard';
import { api, ApiError, call, refreshMenu, send, text, useCan, useT } from '@nuevos/ui';
import { useRef, useState } from 'react';
import { Link, useNavigate } from 'react-router';
import useSWR from 'swr';

import { Enabled, PluginMark } from './Head';
import { type Connection, type Imported, type Plugin, listConnections, listPlugins } from './installed';

const styles = createStaticStyles(({ css, cssVar }) => ({
  card: css`
    box-sizing: border-box; min-width: 0; padding: 16px; border: 1px solid ${cssVar.colorBorderSecondary};
    border-radius: ${cssVar.borderRadiusLG}; background: ${cssVar.colorBgContainer}; cursor: pointer;
    &:hover { border-color: ${cssVar.colorBorder}; }
  `,
  grid: css`
    display: grid; gap: 12px;
    grid-template-columns: repeat(auto-fill, minmax(min(300px, 100%), 1fr));
  `,
  link: css`color: inherit; text-decoration: none; &:hover { color: ${cssVar.colorPrimary}; }`,
}));

/** What stops this person from using a service of the plugin, if anything. */
function waiting(connections: Connection[] | undefined, name: string): 'needs.login' | 'needs.values' | 'needs.key' | 'needs.failed' | undefined {
  const mine = (connections ?? []).filter((c) => c.plugin === name);
  if (mine.some((c) => c.status === 'login')) return 'needs.login';
  if (mine.some((c) => c.status === 'values')) return 'needs.values';
  if (mine.some((c) => c.status === 'key')) return 'needs.key';
  if (mine.some((c) => c.status === 'failed')) return 'needs.failed';
  return undefined;
}

type Mode = 'file' | 'address' | 'service';

function AddPlugin({ onInstalled }: { onInstalled: (installed: Plugin[]) => void }) {
  const t = useT('plugins');
  const can = useCan('plugins:manage');
  const fileInput = useRef<HTMLInputElement>(null);
  const [open, setOpen] = useState(false);
  const [mode, setMode] = useState<Mode>('file');
  const [file, setFile] = useState<File>();
  const [url, setUrl] = useState('');
  const [serviceName, setServiceName] = useState('');
  const [serviceUrl, setServiceUrl] = useState('');
  const [found, setFound] = useState<Imported['found']>();
  const [picked, setPicked] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const [wrong, setWrong] = useState<unknown>();

  if (!can) return null;
  const show = () => {
    setMode('file');
    setFile(undefined);
    setUrl('');
    setServiceName('');
    setServiceUrl('');
    setFound(undefined);
    setPicked([]);
    setWrong(undefined);
    setOpen(true);
  };
  const ready = found
    ? picked.length > 0
    : mode === 'file'
      ? Boolean(file)
      : mode === 'address'
        ? Boolean(url.trim())
        : Boolean(serviceName.trim() && serviceUrl.trim());

  const finish = (installed: Plugin[]) => {
    setOpen(false);
    setWrong(undefined);
    onInstalled(installed);
  };
  const settle = (answer: Imported) => {
    if (answer.found?.length && !found) {
      setFound(answer.found);
      return;
    }
    finish(answer.installed ?? []);
  };
  const submit = async () => {
    setBusy(true);
    setWrong(undefined);
    try {
      if (mode === 'service' && !found) {
        const plugin = await call(
          api.POST('/v1/plugins/imports/service', { body: { title: serviceName.trim(), url: serviceUrl.trim() } }),
        );
        finish([plugin]);
        return;
      }
      if (mode === 'file') {
        const form = new FormData();
        form.append('file', file!);
        if (found) form.append('names', picked.join(','));
        settle(await send<Imported>('POST', '/v1/plugins/imports/file', form));
        return;
      }
      settle(
        await call(
          api.POST('/v1/plugins/imports/address', {
            body: { names: found ? picked : undefined, url: url.trim() },
          }),
        ),
      );
    } catch (e) {
      setWrong(e);
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <Button onClick={show} type="primary">
        {t('add')}
      </Button>
      <Modal
        cancelText={text('system', 'cancel')}
        confirmLoading={busy}
        okButtonProps={{ disabled: !ready }}
        okText={found ? t('found.install') : t('import.submit')}
        onCancel={() => setOpen(false)}
        onOk={() => void submit()}
        open={open}
        title={t('add')}
        width={640}
      >
        <Flexbox gap={16}>
          {found ? (
            <>
              <Text>{t('found.hint')}</Text>
              {found.map((choice) => (
                <Checkbox
                  checked={picked.includes(choice.name)}
                  key={choice.name}
                  onChange={(checked) =>
                    setPicked((prev) => (checked ? [...prev, choice.name] : prev.filter((n) => n !== choice.name)))
                  }
                >
                  <Flexbox gap={2}>
                    <Text strong>{choice.title}</Text>
                    {choice.description && <Text type="secondary">{choice.description}</Text>}
                  </Flexbox>
                </Checkbox>
              ))}
            </>
          ) : (
            <>
              <Tabs
                activeKey={mode}
                items={[
                  { key: 'file', label: t('import.file') },
                  { key: 'address', label: t('import.address') },
                  { key: 'service', label: t('import.service') },
                ]}
                onChange={(key) => setMode(key as Mode)}
              />
              {mode === 'file' && (
                <Flexbox gap={8}>
                  <Text type="secondary">{t('import.file.hint')}</Text>
                  <Flexbox align="center" gap={8} horizontal>
                    <Button onClick={() => fileInput.current?.click()}>{t('import.choose')}</Button>
                    {file && (
                      <Text ellipsis type="secondary">
                        {file.name}
                      </Text>
                    )}
                  </Flexbox>
                  <input
                    accept=".zip,.md"
                    hidden
                    onChange={(e) => setFile(e.target.files?.[0])}
                    ref={fileInput}
                    type="file"
                  />
                </Flexbox>
              )}
              {mode === 'address' && (
                <Input
                  autoFocus
                  label={t('import.address')}
                  onChange={(e) => setUrl(e.target.value)}
                  placeholder={t('import.address.placeholder')}
                  value={url}
                />
              )}
              {mode === 'service' && (
                <>
                  <Input
                    autoFocus
                    label={t('import.service.name')}
                    onChange={(e) => setServiceName(e.target.value)}
                    placeholder={t('import.service.name.example')}
                    value={serviceName}
                  />
                  <Input
                    label={t('import.service.address')}
                    onChange={(e) => setServiceUrl(e.target.value)}
                    placeholder={t('import.service.address.example')}
                    value={serviceUrl}
                  />
                </>
              )}
            </>
          )}
          {wrong !== undefined && (
            <Alert
              description={
                wrong instanceof ApiError && wrong.code === 'bad_plugin' ? wrong.detail : undefined
              }
              title={wrong instanceof ApiError ? wrong.message : text('system', 'errors.internal')}
              type="error"
            />
          )}
        </Flexbox>
      </Modal>
    </>
  );
}

export default function Plugins() {
  const t = useT('plugins');
  const canManage = useCan('plugins:manage');
  const navigate = useNavigate();
  const [search, setSearch] = useState('');
  const plugins = useSWR('plugins/items', listPlugins, { shouldRetryOnError: false });
  const connections = useSWR('plugins/connections', listConnections, { shouldRetryOnError: false });
  const items = plugins.data?.items ?? [];
  const shown = search.trim()
    ? items.filter((p) => `${p.title} ${p.name} ${p.description}`.toLowerCase().includes(search.trim().toLowerCase()))
    : items;
  const afterChange = async () => {
    refreshMenu();
    await Promise.all([plugins.mutate(), connections.mutate()]);
  };
  const afterInstall = (installed: Plugin[]) => {
    void afterChange();
    if (installed.length === 1) navigate(`/plugins/${installed[0].name}`);
  };

  return (
    <>
      <PageHeader
        action={canManage ? <AddPlugin onInstalled={afterInstall} /> : <Text type="secondary">{t('manage.note')}</Text>}
        description={t('description')}
        title={t('title')}
      />
      {plugins.error ? (
        <Alert
          action={
            <Button onClick={() => void plugins.mutate()}>{text('system', 'retry')}</Button>
          }
          title={plugins.error instanceof ApiError ? plugins.error.message : text('system', 'errors.internal')}
          type="error"
        />
      ) : !plugins.data ? (
        <PageLoading />
      ) : items.length === 0 ? (
        <Empty description={t('empty')}>
          <AddPlugin onInstalled={afterInstall} />
        </Empty>
      ) : (
        <Flexbox gap={16} style={{ marginBlockStart: 16 }}>
          {items.length >= 10 && (
            <Input
              allowClear
              style={{ maxWidth: 360 }}
              aria-label={t('search')}
              onChange={(e) => setSearch(e.target.value)}
              placeholder={t('search')}
              value={search}
            />
          )}
          <Flexbox className={styles.grid} gap={12}>
            {shown.map((p) => (
              <Card
                key={p.name}
                onDone={afterChange}
                onOpen={() => navigate(`/plugins/${p.name}`)}
                plugin={p}
                waitingFor={waiting(connections.data?.items, p.name)}
              />
            ))}
          </Flexbox>
        </Flexbox>
      )}
    </>
  );
}

function Card({
  onDone,
  onOpen,
  plugin,
  waitingFor,
}: {
  onDone: () => Promise<void>;
  onOpen: () => void;
  plugin: Plugin;
  waitingFor?: 'needs.login' | 'needs.values' | 'needs.key' | 'needs.failed';
}) {
  const t = useT('plugins');
  const tags: string[] = [];
  if (plugin.skills > 0) tags.push(t('tag.skills', { count: plugin.skills }));
  if (plugin.servers > 0) tags.push(t('tag.servers', { count: plugin.servers }));
  if (plugin.agents > 0) tags.push(t('tag.agents', { count: plugin.agents }));
  if (plugin.app) tags.push(t('tag.app'));
  return (
    <div
      className={styles.card}
      role="button"
      tabIndex={0}
      onClick={(e) => {
        if ((e.target as HTMLElement).closest('[data-plugin-switch]')) return;
        onOpen();
      }}
      onKeyDown={(e) => {
        if (e.key === 'Enter') onOpen();
      }}
    >
      <Flexbox gap={12}>
        <Flexbox align="start" gap={12} horizontal justify="space-between">
          <Flexbox align="center" gap={12} horizontal style={{ minWidth: 0 }}>
            <PluginMark plugin={plugin} size={40} />
            <Flexbox gap={2} style={{ minWidth: 0 }}>
              <Link className={styles.link} onClick={(e) => e.stopPropagation()} to={`/plugins/${plugin.name}`}>
                <Text ellipsis strong>
                  {plugin.title || plugin.name}
                </Text>
              </Link>
              <Text ellipsis type="secondary">
                {plugin.description}
              </Text>
            </Flexbox>
          </Flexbox>
          <span data-plugin-switch>
            <Enabled onDone={onDone} plugin={plugin} />
          </span>
        </Flexbox>
        <Flexbox align="center" gap={6} horizontal wrap="wrap">
          {plugin.company && <Tag>{t('company')}</Tag>}
          {plugin.builtin && <Tag>{t('builtin')}</Tag>}
          {tags.map((tag) => (
            <Tag key={tag}>{tag}</Tag>
          ))}
          {waitingFor && <Tag color="warning">{t(waitingFor)}</Tag>}
        </Flexbox>
      </Flexbox>
    </div>
  );
}
