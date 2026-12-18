import { Alert, Button, Flexbox, Input, Result, Tag, Text, toast } from '@lobehub/ui';
import { PageLoading } from '@lobehub/ui/dashboard';
import { Action, api, ApiError, call, DialogAction, find, refreshMenu, text, useCan, useT } from '@nuevos/ui';
import { ChevronDown, ChevronRight, ExternalLink } from 'lucide-react';
import { type ReactNode, useEffect, useRef, useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router';
import useSWR from 'swr';

import { Enabled, PluginMark } from './Head';
import { address, type Connection, listConnections } from './installed';

type Status = Connection['status'];
const STATUS_TEXT: Record<Status, 'status.new' | 'status.values' | 'status.login' | 'status.key' | 'status.connected' | 'status.failed'> = {
  connected: 'status.connected',
  failed: 'status.failed',
  key: 'status.key',
  login: 'status.login',
  new: 'status.new',
  values: 'status.values',
};
const WHAT_TEXT: Record<
  string,
  | 'skipped.what.skill'
  | 'skipped.what.server'
  | 'skipped.what.agent'
  | 'skipped.what.app'
  | 'skipped.what.permissions'
  | 'skipped.what.hooks'
  | 'skipped.what.other'
> = {
  agent: 'skipped.what.agent',
  app: 'skipped.what.app',
  hooks: 'skipped.what.hooks',
  other: 'skipped.what.other',
  permissions: 'skipped.what.permissions',
  server: 'skipped.what.server',
  skill: 'skipped.what.skill',
};
const WHY_TEXT: Record<string, 'skipped.why.local' | 'skipped.why.invalid' | 'skipped.why.unsupported'> = {
  invalid: 'skipped.why.invalid',
  local: 'skipped.why.local',
  unsupported: 'skipped.why.unsupported',
};

const hostOf = (url: string) => {
  try {
    return new URL(url).host || url;
  } catch {
    return url;
  }
};

function Section({ children, id, title }: { children: ReactNode; id?: string; title: string }) {
  return (
    <section id={id}>
      <Flexbox gap={12}>
        <Text strong style={{ fontSize: 16 }}>
          {title}
        </Text>
        {children}
      </Flexbox>
    </section>
  );
}

function AgreeButton({ canManage, label, loading, onClick }: { canManage: boolean; label: string; loading: boolean; onClick: () => void }) {
  if (!canManage) return null;
  return (
    <Flexbox align="start">
      <Button disabled={!canManage} loading={loading} onClick={onClick} type="primary">
        {label}
      </Button>
    </Flexbox>
  );
}

/** What a plugin may do, in words. */
function Permissions({ of }: { of: Record<string, string> }) {
  const t = useT('plugins');
  const all = Object.entries(of ?? {});
  if (!all.length) return <Text type="secondary">{t('can.nothing')}</Text>;
  return (
    <Flexbox gap={4} horizontal wrap="wrap">
      {all.map(([permission, range]) => {
        const [module, verb] = permission.split(':');
        const what = module === 'runs' ? t('runs') : (find(module, 'title') ?? module);
        if (verb !== 'read' && verb !== 'write') return <Tag color="error" key={permission}>{permission}</Tag>;
        return (
          <Tag key={permission}>
            {t(verb === 'write' ? (range === 'own' ? 'can.write.own' : 'can.write.all') : range === 'own' ? 'can.read.own' : 'can.read.all', { what })}
          </Tag>
        );
      })}
    </Flexbox>
  );
}

function KeyDialog({ plugin, server, onDone }: { plugin: string; server: string; onDone: () => void }) {
  const t = useT('plugins');
  const [key, setKey] = useState('');
  return (
    <DialogAction
      do={async () => {
        await call(api.PUT('/v1/plugins/connections/{plugin}/{server}/key', { body: { key }, params: { path: { plugin, server } } }));
        onDone();
      }}
      label={t('action.key')}
      needs="plugins:write"
      onOpen={() => setKey('')}
      ready={Boolean(key.trim())}
      title={t('action.key')}
    >
      <Input
        autoFocus
        label={t('action.key.label')}
        onChange={(e) => setKey(e.target.value)}
        type="password"
        value={key}
      />
      <Text type="secondary">{t('action.key.hint')}</Text>
    </DialogAction>
  );
}

function ServiceRow({
  conn,
  onDone,
  plugin,
  server,
}: {
  conn?: Connection;
  onDone: () => void;
  plugin: string;
  server: { name: string; token?: boolean; url: string };
}) {
  const t = useT('plugins');
  const [openTools, setOpenTools] = useState(false);
  const [busy, setBusy] = useState(false);
  const [checking, setChecking] = useState(false);
  const status: Status | undefined = conn?.status;
  const check = async () => {
    setChecking(true);
    try {
      await call(api.POST('/v1/plugins/connections/{plugin}/{server}/check', { params: { path: { plugin, server: server.name } } }));
      onDone();
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : text('system', 'errors.internal'));
      onDone();
    } finally {
      setChecking(false);
    }
  };
  const login = async () => {
    setBusy(true);
    try {
      const { url } = await call(
        api.POST('/v1/plugins/connections/{plugin}/{server}/login', {
          body: { return_to: `${location.origin}/plugins/callback` },
          params: { path: { plugin, server: server.name } },
        }),
      );
      location.assign(url);
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : text('system', 'errors.internal'));
      setBusy(false);
    }
  };
  const tools = conn?.tools ?? [];
  return (
    <Flexbox gap={8}>
      <Flexbox align="center" gap={12} horizontal justify="space-between">
        <Flexbox gap={2} style={{ minWidth: 0 }}>
          <Flexbox align="center" gap={8} horizontal>
            <Text strong>{server.name}</Text>
            <Text ellipsis type="secondary">
              {hostOf(server.url)}
            </Text>
          </Flexbox>
          <Text type="secondary">
            {status ? t(STATUS_TEXT[status]) : checking ? t('status.checking') : t('status.new')}
          </Text>
          {server.token && <Text type="secondary">{t('service.token')}</Text>}
        </Flexbox>
        <Flexbox align="center" gap={8} horizontal style={{ flex: 'none' }}>
          {status === 'login' && (
            <Button loading={busy} onClick={() => void login()} type="primary">
              {t('action.login')}
            </Button>
          )}
          {status === 'key' && <KeyDialog onDone={onDone} plugin={plugin} server={server.name} />}
          {status === 'values' && (
            <Button
              onClick={() => document.getElementById('plugin-values')?.scrollIntoView({ behavior: 'smooth' })}
            >
              {t('values.title')}
            </Button>
          )}
          {(status === 'connected' || status === 'failed') && (
            <>
              <Button loading={checking} onClick={() => void check()}>
                {t('action.reconnect')}
              </Button>
              <Action
                confirm={{ content: t('disconnect.content'), title: t('disconnect.title') }}
                danger
                do={async () => {
                  await call(api.DELETE('/v1/plugins/connections/{plugin}/{server}', { params: { path: { plugin, server: server.name } } }));
                  onDone();
                }}
                label={t('action.disconnect')}
                needs="plugins:write"
                success={t('action.disconnected')}
              />
            </>
          )}
        </Flexbox>
      </Flexbox>
      {conn?.error && (status === 'key' ? <Alert title={t('key.refused')} type="warning" /> : <Alert description={conn.error} title={t('status.failed')} type="warning" />)}
      {tools.length > 0 && (
        <Flexbox align="start" gap={8}>
          <Button icon={openTools ? ChevronDown : ChevronRight} onClick={() => setOpenTools(!openTools)} type="text">
            {openTools ? t('service.tools.hide') : `${t('service.tools')} (${tools.length})`}
          </Button>
          {openTools && (
            <Flexbox gap={8}>
              {tools.map((tool) => (
                <Flexbox align="center" gap={8} horizontal key={tool.name} style={{ minWidth: 0 }}>
                  <Text strong>{tool.title || tool.name}</Text>
                  {tool.description && (
                    <Text ellipsis type="secondary">
                      {tool.description}
                    </Text>
                  )}
                  {tool.changes && <Tag color="warning">{t('service.changes')}</Tag>}
                </Flexbox>
              ))}
            </Flexbox>
          )}
        </Flexbox>
      )}
      {status === 'connected' && tools.length === 0 && <Text type="secondary">{t('service.no.tools')}</Text>}
    </Flexbox>
  );
}

type PackValue = { key: string; title: string; description: string; default: string; secret: boolean; required: boolean };

function ValuesForm({ onDone, plugin, savedKeys, values }: { onDone: () => void; plugin: string; savedKeys: string[]; values: PackValue[] }) {
  const t = useT('plugins');
  const can = useCan('plugins:write');
  const [draft, setDraft] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState(false);
  const [wrong, setWrong] = useState<unknown>();
  const filled = Object.fromEntries(Object.entries(draft).filter(([, v]) => v !== ''));
  const save = async () => {
    setBusy(true);
    setWrong(undefined);
    try {
      await call(api.PUT('/v1/plugins/values/{plugin}', { body: { values: filled }, params: { path: { plugin } } }));
      setDraft({});
      toast.success(t('values.saved.done'));
      onDone();
    } catch (e) {
      setWrong(e);
    } finally {
      setBusy(false);
    }
  };
  return (
    <Flexbox gap={12}>
      <Text type="secondary">{t('values.hint')}</Text>
      {values.map((v) => {
        const saved = savedKeys.includes(v.key);
        const current = draft[v.key] ?? '';
        return (
          <Flexbox gap={4} key={v.key}>
            <Input
              disabled={!can}
              label={`${v.title || v.key}${v.required ? ` · ${t('values.required')}` : ''}`}
              onChange={(e) => setDraft((d) => ({ ...d, [v.key]: e.target.value }))}
              placeholder={saved ? t('values.saved') : v.default || undefined}
              type={v.secret ? 'password' : undefined}
              value={current}
            />
            {v.description && <Text type="secondary">{v.description}</Text>}
          </Flexbox>
        );
      })}
      {wrong !== undefined && (
        <Alert
          description={wrong instanceof ApiError && wrong.code === 'bad_plugin' ? wrong.detail : undefined}
          title={wrong instanceof ApiError ? wrong.message : text('system', 'errors.internal')}
          type="error"
        />
      )}
      <Flexbox align="start">
        <Button disabled={!can || !Object.keys(filled).length} loading={busy} onClick={() => void save()}>
          {t('values.save')}
        </Button>
      </Flexbox>
    </Flexbox>
  );
}

export default function Plugin() {
  const t = useT('plugins');
  const canManage = useCan('plugins:manage');
  const navigate = useNavigate();
  const { name: rawName } = useParams();
  const name = rawName ? decodeURIComponent(rawName) : '';
  const detail = useSWR(name && ['plugins/detail', name], () =>
    call(api.GET('/v1/plugins/items/{name}', { params: { path: { name } } })),
  );
  const connections = useSWR(name && ['plugins/connections', name], listConnections, { shouldRetryOnError: false });
  const saved = useSWR(name && ['plugins/values', name], () =>
    call(api.GET('/v1/plugins/values/{plugin}', { params: { path: { plugin: name } } })),
  );
  const attempted = useRef<Set<string>>(new Set());
  const [allowing, setAllowing] = useState(false);

  const data = detail.data;
  const contents = data?.contents;
  const plugin = data?.plugin;
  const builtin = plugin?.builtin ?? false;

  // Check each service once when it is new (or not known yet).
  useEffect(() => {
    if (!contents || !connections.data) return;
    for (const server of contents.servers) {
      const conn = connections.data.items.find((c) => c.plugin === name && c.server === server.name);
      if ((conn && conn.status !== 'new') || attempted.current.has(server.name)) continue;
      attempted.current.add(server.name);
      void call(api.POST('/v1/plugins/connections/{plugin}/{server}/check', { params: { path: { plugin: name, server: server.name } } }))
        .then(() => void connections.mutate())
        .catch(() => void connections.mutate());
    }
    // connections.mutate is stable in practice; attempted guards the single check.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [contents, connections.data, name]);

  if (detail.error)
    return (
      <Result
        extra={
          <Button onClick={() => void detail.mutate()}>{text('system', 'retry')}</Button>
        }
        status="error"
        title={detail.error instanceof ApiError ? detail.error.message : text('system', 'errors.internal')}
      />
    );
  if (!data || !contents || !plugin) return <PageLoading />;

  const reloadAll = async () => {
    refreshMenu();
    await Promise.all([detail.mutate(), connections.mutate(), saved.mutate()]);
  };
  const connOf = (server: string) => connections.data?.items.find((c) => c.plugin === name && c.server === server);
  const update = async () => {
    await call(api.POST('/v1/plugins/imports/address', { body: { names: [name], url: plugin.source } }));
    await reloadAll();
  };
  const allowPermissions = async () => {
    setAllowing(true);
    try {
      await call(
        api.PUT('/v1/plugins/items/{name}/permissions', { body: { permissions: contents.permissions ?? {} }, params: { path: { name } } }),
      );
      toast.success(t('permissions.enabled'));
      refreshMenu();
      void detail.mutate();
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : text('system', 'errors.internal'));
    } finally {
      setAllowing(false);
    }
  };
  const asksPermissions = Boolean(contents.permissions && Object.keys(contents.permissions).length);
  const appAddress = contents.app ? address({ area: contents.app.area, plugin: name }) : '';

  return (
    <Flexbox gap={28} style={{ maxWidth: 880 }}>
      <Flexbox gap={12}>
        <Link to="/plugins">
          <Text type="secondary">{t('back')}</Text>
        </Link>
        <Flexbox align="start" gap={16} horizontal justify="space-between">
          <Flexbox align="center" gap={12} horizontal style={{ minWidth: 0 }}>
            <PluginMark plugin={plugin} size={44} />
            <Flexbox gap={2} style={{ minWidth: 0 }}>
              <Text strong style={{ fontSize: 20 }}>
                {plugin.title || name}
              </Text>
              <Flexbox align="center" gap={12} horizontal wrap="wrap">
                {plugin.version && <Text type="secondary">{t('version', { version: plugin.version })}</Text>}
                {plugin.author && <Text type="secondary">{t('author', { author: plugin.author })}</Text>}
                {plugin.company && <Tag>{t('company')}</Tag>}
                {builtin && <Tag>{t('builtin')}</Tag>}
                {contents.homepage && (
                  <a href={contents.homepage} rel="noreferrer" target="_blank">
                    <Flexbox align="center" gap={4} horizontal>
                      <ExternalLink size={14} />
                      <Text>{t('homepage')}</Text>
                    </Flexbox>
                  </a>
                )}
              </Flexbox>
            </Flexbox>
          </Flexbox>
          <Flexbox align="center" gap={8} horizontal style={{ flex: 'none' }}>
            <Enabled onDone={reloadAll} plugin={plugin} />
            {!builtin && !plugin.company && plugin.source && (
              <Action do={update} label={t('update')} needs="plugins:manage" success={t('updated')} />
            )}
            {!builtin && !plugin.company && (
              <Action
                confirm={{ content: t('delete.content'), title: t('delete.title', { name: plugin.title || name }) }}
                danger
                do={async () => {
                  await call(api.DELETE('/v1/plugins/items/{name}', { params: { path: { name } } }));
                  refreshMenu();
                  navigate('/plugins');
                }}
                label={t('remove')}
                needs="plugins:manage"
                success={t('removed')}
              />
            )}
          </Flexbox>
        </Flexbox>
        {plugin.description && <Text>{plugin.description}</Text>}
      </Flexbox>

      {contents.servers.length > 0 && (
        <Section title={t('services')}>
          <Flexbox gap={20}>
            {contents.servers.map((server) => (
              <ServiceRow conn={connOf(server.name)} key={server.name} onDone={() => void connections.mutate()} plugin={name} server={server} />
            ))}
          </Flexbox>
        </Section>
      )}

      {contents.values.length > 0 && (
        <Section id="plugin-values" title={t('values.title')}>
          <ValuesForm onDone={() => void reloadAll()} plugin={name} savedKeys={saved.data?.keys ?? []} values={contents.values} />
        </Section>
      )}

      {contents.skills.length > 0 && (
        <Section title={t('skills')}>
          <Flexbox gap={8}>
            {contents.skills.map((s) => (
              <Flexbox gap={2} key={s.name}>
                <Text strong>{s.name}</Text>
                {s.description && <Text type="secondary">{s.description}</Text>}
              </Flexbox>
            ))}
          </Flexbox>
        </Section>
      )}

      {contents.agents.length > 0 && (
        <Section title={t('agents')}>
          <Flexbox gap={8}>
            {contents.agents.map((a) => (
              <Flexbox gap={2} key={a.name}>
                <Text strong>{a.name}</Text>
                {a.description && <Text type="secondary">{a.description}</Text>}
              </Flexbox>
            ))}
          </Flexbox>
        </Section>
      )}

      {asksPermissions && (
        <Section title={t('permissions.title')}>
          <Flexbox gap={12}>
            <Text type="secondary">{t('permissions.hint')}</Text>
            <Flexbox gap={4}>
              <Text>{t('app.can')}</Text>
              <Permissions of={contents.permissions ?? {}} />
            </Flexbox>
            {plugin.company ? (
              <Text type="secondary">{t('permissions.company')}</Text>
            ) : data.agreed ? (
              <Text type="secondary">{t('permissions.agreed')}</Text>
            ) : (
              <AgreeButton canManage={canManage} label={t('permissions.allow')} loading={allowing} onClick={() => void allowPermissions()} />
            )}
          </Flexbox>
        </Section>
      )}

      {contents.app && (
        <Section title={t('app.title')}>
          <Flexbox gap={12}>
            <Flexbox align="center" gap={8} horizontal>
              <Text type="secondary">{t('app.host')}</Text>
              <Text>{hostOf(contents.app.url)}</Text>
            </Flexbox>
            {data.agreed && plugin.enabled && (
              <Flexbox align="start">
                <Button onClick={() => navigate(appAddress)}>{t('app.open')}</Button>
              </Flexbox>
            )}
            {!data.agreed && !asksPermissions && (
              <AgreeButton canManage={canManage} label={t('app.allow')} loading={allowing} onClick={() => void allowPermissions()} />
            )}
          </Flexbox>
        </Section>
      )}

      {contents.skipped.length > 0 && (
        <Section title={t('skipped.title')}>
          <Flexbox gap={8}>
            {contents.skipped.map((s) => (
              <Text key={`${s.what}-${s.name}`}>
                {t('skipped.line', { name: s.name, what: t(WHAT_TEXT[s.what] ?? 'skipped.what.other'), why: t(WHY_TEXT[s.why] ?? 'skipped.why.unsupported') })}
              </Text>
            ))}
          </Flexbox>
        </Section>
      )}
    </Flexbox>
  );
}
