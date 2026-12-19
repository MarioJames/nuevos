import { ActionIcon, Alert, Button, Flexbox, Input, RadioGroup, Result, Select, Switch, Text, TextArea, toast } from '@lobehub/ui';
import { PageHeader, PageLoading } from '@lobehub/ui/dashboard';
import { Action, ApiError, api, call, find, get, MARK_COLORS, Mark, text, useCan, useT, type Schemas } from '@nuevos/ui';
import { Plus, Trash2, X } from 'lucide-react';
import { useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router';
import useSWR, { mutate } from 'swr';

import { modelsForProgram } from './external';

type Agent = Schemas['AgentsAgent'];
type Device = Schemas['DevicesDevice'];
type External = NonNullable<Agent['external']>;

interface Program {
  asks?: boolean;
  auth?: string[];
  name: string;
  protocols?: string[];
  title: string;
}

interface Options {
  models: { images: boolean; name: string; protocol?: string }[];
  programs?: Program[];
  toolsets: string[];
}

interface Plugin {
  enabled: boolean;
  name: string;
  title: string;
}

const characters = (s: string) => [...s].length;
const revalidate = () => mutate((key) => typeof key === 'string' && key.startsWith('/v1/agents'));

function Form({ agent }: { agent?: Agent }) {
  const t = useT('agents');
  const navigate = useNavigate();
  const canWrite = useCan('agents:write', agent?.created_by);
  const canReadPlugins = useCan('plugins:read');
  const canReadKnowledge = useCan('knowledge:read');
  const options = useSWR('/v1/runs/options', () => get<Options>('/v1/runs/options'), { shouldRetryOnError: false });
  const pluginList = useSWR(canReadPlugins ? '/v1/plugins/items' : null, () => get<{ items: Plugin[] }>('/v1/plugins/items'), { shouldRetryOnError: false });
  const knowledgeList = useSWR(canReadKnowledge ? '/v1/knowledge/collections' : null, () => call(api.GET('/v1/knowledge/collections')), { shouldRetryOnError: false });
  const models = options.data?.models ?? [];
  const programs = options.data?.programs ?? [];
  const toolsets = options.data?.toolsets ?? [];

  const isNew = !agent;
  const isDefault = agent?.id === 'default';
  const isPlugin = Boolean(agent?.plugin) || Boolean(agent?.id.includes(':'));
  const fixed = isDefault || isPlugin;
  const colleague = Boolean(agent) && !fixed && !canWrite;
  const readOnly = isPlugin || (Boolean(agent) && !canWrite);
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState<unknown>();
  const [errors, setErrors] = useState<Record<string, string | undefined>>({});
  const [color, setColor] = useState(agent?.color ?? MARK_COLORS[0]);
  const [name, setName] = useState(agent?.name ?? '');
  const [description, setDescription] = useState(agent?.description ?? '');
  const [instructions, setInstructions] = useState(agent?.instructions ?? '');
  const [model, setModel] = useState(agent?.model ?? '');
  // Undefined until touched: a new agent gets every ability, an existing one its own.
  const [toolsetsOn, setToolsetsOn] = useState<string[] | undefined>(agent && !fixed ? agent.toolsets : undefined);
  const [allPlugins, setAllPlugins] = useState((agent?.plugins ?? null) === null);
  const [plugins, setPlugins] = useState<string[]>(agent?.plugins ?? []);
  const [allCollections, setAllCollections] = useState((agent?.collections ?? null) === null);
  const [collections, setCollections] = useState<string[]>(agent?.collections ?? []);
  const [questions, setQuestions] = useState<string[]>(agent?.questions?.length ? [...agent.questions] : readOnly ? [] : ['']);
  // The external setting is kept while the person looks at the other mode.
  const [mode, setMode] = useState<'device' | 'server'>(agent?.external ? 'device' : 'server');
  const [external, setExternal] = useState<External>(agent?.external ?? { auth: 'subscription', device: '', dir: '', program: '' });
  const canReadDevices = useCan('devices:read');
  const devices = useSWR(mode === 'device' && canReadDevices ? '/v1/devices/items' : null, () => call(api.GET('/v1/devices/items')), { shouldRetryOnError: false });
  const deviceItems: Device[] = devices.data?.items ?? [];
  const patchExternal = (patch: Partial<External>) => setExternal((e) => ({ ...e, ...patch }));

  // A new external setting starts with the first program the server offers.
  // An agent whose stored program is not offered keeps it, shown by its raw name.
  const programValue = external.program || programs[0]?.name || '';
  const currentProgram = programs.find((p) => p.name === programValue);
  const programOptions = [
    ...programs.map((p) => ({ label: p.title, value: p.name })),
    ...(programValue && !currentProgram ? [{ label: programValue, value: programValue }] : []),
  ];
  const unknownProgram = Boolean(programValue) && !currentProgram;
  const noApiAuth = !currentProgram?.auth?.includes('api');
  const programTitle = currentProgram?.title ?? programValue;
  // Offer running on a computer only when the server offers programs, or this agent already runs that way.
  const canRunOnDevice = programs.length > 0 || Boolean(agent?.external);

  const onToolsets = toolsetsOn ?? (isNew || fixed ? toolsets : []);
  const all = pluginList.data?.items ?? [];
  const enabled = all.filter((p) => p.enabled);
  const titleOf = (value: string) => all.find((p) => p.name === value)?.title ?? value;
  const pluginOptions = [
    ...enabled.map((p) => ({ label: p.title, value: p.name })),
    ...plugins
      .filter((value, i) => !enabled.some((p) => p.name === value) && plugins.indexOf(value) === i)
      .map((value) => ({ label: titleOf(value), value })),
  ];
  const knowledgeBases = knowledgeList.data ?? [];
  const knowledgeOff = knowledgeList.error instanceof ApiError && knowledgeList.error.status === 404;
  const collectionOptions = [
    ...knowledgeBases.map((c) => ({ label: c.name || c.id, value: c.id })),
    ...collections
      .filter((value, i) => !knowledgeBases.some((c) => c.id === value) && collections.indexOf(value) === i)
      .map((value) => ({ label: value, value })),
  ];
  const clear = (field: string) => setErrors((e) => ({ ...e, [field]: undefined }));
  const toggle = (set: (v: string[]) => void, current: string[], value: string, on: boolean) => set(on ? [...current, value] : current.filter((v) => v !== value));
  const toolTitle = (value: string) => (value === 'runs' ? t('tools.title') : (find(value, 'tools.title') ?? find(value, 'title') ?? value));
  const toolDescription = (value: string) => (value === 'runs' ? t('tools.description') : find(value, 'tools.description'));

  const shownName = name.trim() || (isDefault ? t('default.name') : '');
  const initial = [...shownName][0] ?? '?';
  const heading = isDefault ? t('default.name') : name.trim() || (isNew ? t('create') : t('edit'));

  const validate = () => {
    const next: Record<string, string | undefined> = {};
    const trimmed = name.trim();
    if (!trimmed) next.name = t('error.name.required');
    else if (characters(trimmed) > 60) next.name = t('error.name.too_long', { count: 60 });
    if (characters(description.trim()) > 200) next.description = t('error.description.too_long', { count: 200 });
    if (characters(instructions) > 20000) next.instructions = t('error.instructions.too_long', { count: 20000 });
    if (questions.map((q) => q.trim()).filter(Boolean).some((q) => characters(q) > 100)) next.questions = t('error.question.too_long', { count: 100 });
    if (mode === 'device') {
      if (!external.device) next.externalDevice = t('error.external.device');
      const dir = external.dir.trim();
      if (!dir) next.externalDir = t('error.external.dir');
      else if (!dir.startsWith('/') && !dir.startsWith('~')) next.externalDir = t('error.external.dir.path');
      if (external.auth === 'api' && !(external.model ?? '').trim()) next.externalModel = t('error.external.model');
    }
    setErrors(next);
    return !Object.values(next).some(Boolean);
  };

  const save = async () => {
    if (busy || fixed || readOnly || !validate()) return;
    setBusy(true);
    setFailed(undefined);
    const id = agent?.id ?? `a_${crypto.randomUUID().replaceAll('-', '')}`;
    try {
      await call(
        api.PUT('/v1/agents/items/{id}', {
          body: {
            collections: allCollections ? null : collections,
            color,
            description: description.trim(),
            external: mode === 'device'
              ? {
                  auth: external.auth,
                  device: external.device,
                  dir: external.dir.trim(),
                  ...(external.auth === 'api' ? { model: (external.model ?? '').trim() } : {}),
                  program: programValue,
                }
              : undefined,
            instructions,
            model,
            name: name.trim(),
            plugins: allPlugins ? null : plugins,
            questions: questions.map((q) => q.trim()).filter(Boolean),
            toolsets: onToolsets,
          },
          params: { path: { id } },
        }),
      );
      await revalidate();
      if (isNew) navigate(`/chat/with/${id}`);
      else toast.success(t('saved'));
    } catch (e) {
      setFailed(e);
    } finally {
      setBusy(false);
    }
  };

  const modelChoices = [
    { label: t('model.default'), value: '__default__' },
    ...models.map((m) => ({ label: m.name, value: m.name })),
    ...(model && !models.some((m) => m.name === model) ? [{ label: model, value: model }] : []),
  ];

  const externalModels = modelsForProgram(models, currentProgram);
  const externalModelChoices = [
    ...externalModels.map((m) => ({ label: m.name, value: m.name })),
    ...(external.model && !externalModels.some((m) => m.name === external.model) ? [{ label: external.model, value: external.model }] : []),
  ];
  const systemLabel = (os: string) =>
    os === 'linux' ? t('external.system.linux') : os === 'darwin' ? t('external.system.macos') : os === 'windows' ? t('external.system.windows') : os;
  const deviceOptions = deviceItems.map((d) => ({
    label: `${d.name} · ${systemLabel(d.os)} · ${d.online ? t('external.device.online') : t('external.device.offline')}`,
    value: d.id,
  }));
  // A program keeps a model only if it can speak to it.
  const onProgram = (program: string) => {
    setExternal((e) => {
      const next = programs.find((p) => p.name === program);
      const auth = !next?.auth?.includes('api') && e.auth === 'api' ? 'subscription' : e.auth;
      const keep = auth === 'api' && modelsForProgram(models, next).some((m) => m.name === e.model);
      return { ...e, auth, model: keep ? e.model : '', program };
    });
  };

  const ability = (value: string, label: string, hint: string | undefined, on: boolean, set: (v: string[]) => void, current: string[]) => (
    <Flexbox align="center" gap={16} horizontal justify="space-between" key={value}>
      <Flexbox gap={2} style={{ minWidth: 0 }}>
        <Text>{label}</Text>
        {hint && <Text type="secondary">{hint}</Text>}
      </Flexbox>
      <Switch aria-label={label} checked={on} disabled={readOnly} onChange={(checked) => toggle(set, current, value, checked)} />
    </Flexbox>
  );

  return (
    <>
      <PageHeader
        action={
          <Flexbox gap={8} horizontal>
            {agent && !fixed && (
              <Action
                confirm={{ content: t('delete.content'), title: t('delete.title', { name: agent.name || t('default.name') }) }}
                creator={agent.created_by}
                danger
                do={async () => {
                  await call(api.DELETE('/v1/agents/items/{id}', { params: { path: { id: agent.id } } }));
                  await revalidate();
                  navigate('/');
                }}
                icon={Trash2}
                label={text('system', 'delete')}
                needs="agents:write"
                success={t('deleted')}
              />
            )}
            {canWrite && !fixed && (
              <Button loading={busy} onClick={() => void save()} type="primary">
                {text('system', 'save')}
              </Button>
            )}
          </Flexbox>
        }
        title={heading}
      />
      <Flexbox gap={20} style={{ marginBlockStart: 16, maxWidth: 720 }}>
        {isDefault && <Alert title={t('default.hint')} type="info" />}
        {isPlugin && <Alert title={t('plugin.note', { name: agent?.plugin ?? '' })} type="info" />}
        {colleague && <Alert title={t('colleague.note')} type="info" />}
        {failed !== undefined && (
          <Alert description={failed instanceof ApiError && failed.code === 'invalid_request' ? failed.detail : undefined} title={failed instanceof ApiError ? failed.message : text('system', 'errors.internal')} type="error" />
        )}

        <Flexbox gap={8}>
          <Text weight={500}>{t('color')}</Text>
          <Flexbox align="center" gap={12} horizontal wrap="wrap">
            <Mark color={color} size={44}>
              {initial}
            </Mark>
            {MARK_COLORS.map((c, i) => (
              <button
                aria-label={t('color.option', { n: i + 1 })}
                aria-pressed={color === c}
                disabled={readOnly}
                key={c}
                onClick={() => setColor(c)}
                style={{ background: c, blockSize: 32, border: `2px solid ${color === c ? 'var(--lobe-color-primary)' : 'transparent'}`, borderRadius: 8, cursor: readOnly ? 'default' : 'pointer', inlineSize: 32, padding: 0 }}
                type="button"
              />
            ))}
          </Flexbox>
        </Flexbox>

        <Flexbox gap={4}>
          <Input
            disabled={readOnly}
            label={t('name')}
            onChange={(e) => {
              setName(e.target.value);
              clear('name');
            }}
            placeholder={t('name.example')}
            value={name}
          />
          {errors.name && <Text type="danger">{errors.name}</Text>}
        </Flexbox>

        <Flexbox gap={4}>
          <Input
            disabled={readOnly}
            label={t('description')}
            onChange={(e) => {
              setDescription(e.target.value);
              clear('description');
            }}
            placeholder={t('description.example')}
            value={description}
          />
          {errors.description && <Text type="danger">{errors.description}</Text>}
        </Flexbox>

        {!fixed && (
          <Flexbox gap={12}>
            <Text weight={500}>{t('external.title')}</Text>
            <RadioGroup
              disabled={readOnly}
              onChange={(value) => setMode(value as 'device' | 'server')}
              options={[
                { label: t('external.mode.server'), value: 'server' },
                ...(canRunOnDevice ? [{ label: t('external.mode.device'), value: 'device' }] : []),
              ]}
              value={mode}
            />
            {mode === 'device' && (
              <Flexbox gap={12}>
                <Select
                  disabled={readOnly}
                  label={t('external.program')}
                  onChange={(value) => onProgram(value as string)}
                  options={programOptions}
                  value={programValue || undefined}
                />
                {unknownProgram && <Text type="danger">{t('external.program.unavailable', { program: programTitle })}</Text>}
                {devices.error ? (
                  <Text type="danger">{t('external.device.failed')}</Text>
                ) : deviceItems.length === 0 ? (
                  <Text type="secondary">
                    {t('external.device.none')} <Link to="/settings/devices">{t('external.device.pair')}</Link>
                  </Text>
                ) : (
                  <Select
                    disabled={readOnly}
                    label={t('external.device')}
                    onChange={(value) => {
                      patchExternal({ device: value as string });
                      clear('externalDevice');
                    }}
                    options={deviceOptions}
                    placeholder={t('external.device.choose')}
                    value={external.device || undefined}
                  />
                )}
                {errors.externalDevice && <Text type="danger">{errors.externalDevice}</Text>}

                <Flexbox gap={4}>
                  <Input
                    disabled={readOnly}
                    label={t('external.dir')}
                    onChange={(e) => {
                      patchExternal({ dir: e.target.value });
                      clear('externalDir');
                    }}
                    placeholder={t('external.dir.example')}
                    value={external.dir}
                  />
                  {errors.externalDir && <Text type="danger">{errors.externalDir}</Text>}
                </Flexbox>

                <RadioGroup
                  disabled={readOnly}
                  label={t('external.account')}
                  onChange={(value) => {
                    patchExternal({ auth: value as string });
                    clear('externalModel');
                  }}
                  options={[
                    { label: t('external.account.subscription'), value: 'subscription' },
                    {
                      description: noApiAuth && !unknownProgram ? t('external.account.subscription_only', { program: programTitle }) : undefined,
                      disabled: noApiAuth,
                      label: t('external.account.api'),
                      value: 'api',
                    },
                  ]}
                  value={external.auth}
                />

                {external.auth === 'api' && (
                  <Flexbox gap={4}>
                    <Select
                      disabled={readOnly}
                      label={t('external.model')}
                      onChange={(value) => {
                        patchExternal({ model: value as string });
                        clear('externalModel');
                      }}
                      options={externalModelChoices}
                      placeholder={t('external.model.choose')}
                      value={external.model || undefined}
                    />
                    {errors.externalModel && <Text type="danger">{errors.externalModel}</Text>}
                  </Flexbox>
                )}

                <Text type="secondary">
                  {t('external.note')}
                  {currentProgram?.asks === false && t('external.note.follows_program', { program: programTitle })}
                </Text>
              </Flexbox>
            )}
          </Flexbox>
        )}

        {mode === 'server' && (
          <Flexbox gap={4}>
            <TextArea
              autoSize={{ maxRows: 12, minRows: 6 }}
              disabled={readOnly}
              label={t('instructions')}
              onChange={(e) => {
                setInstructions(e.target.value);
                clear('instructions');
              }}
              placeholder={t('instructions.example')}
              value={instructions}
            />
            {errors.instructions && <Text type="danger">{errors.instructions}</Text>}
          </Flexbox>
        )}

        {mode === 'server' && (
          <Select
            disabled={readOnly}
            label={t('model')}
            onChange={(v) => setModel(v === '__default__' ? '' : (v as string))}
            options={modelChoices}
            value={model === '' ? '__default__' : model}
          />
        )}

        {mode === 'server' && toolsets.length > 0 && (
          <Flexbox gap={12}>
            <Text weight={500}>{t('abilities')}</Text>
            {toolsets.map((value) => ability(value, toolTitle(value), toolDescription(value), onToolsets.includes(value), setToolsetsOn, onToolsets))}
          </Flexbox>
        )}

        {mode === 'server' && onToolsets.includes('plugins') && (
          <Flexbox gap={12}>
            <Text weight={500}>{t('plugins')}</Text>
            <Flexbox align="center" gap={16} horizontal justify="space-between">
              <Flexbox gap={2} style={{ minWidth: 0 }}>
                <Text>{t('plugins.all')}</Text>
                <Text type="secondary">{allPlugins ? t('plugins.all.hint') : t('plugins.selected.hint')}</Text>
              </Flexbox>
              <Switch aria-label={t('plugins.all')} checked={allPlugins} disabled={readOnly} onChange={(checked) => setAllPlugins(checked)} />
            </Flexbox>
            {!allPlugins && (
              <Select
                disabled={readOnly}
                label={t('plugins.selected')}
                mode="multiple"
                onChange={(value) => setPlugins(Array.isArray(value) ? value.map(String) : [])}
                options={pluginOptions}
                placeholder={t('plugins.choose')}
                value={plugins}
              />
            )}
            {canReadPlugins && pluginList.error ? <Text type="danger">{t('plugins.failed')}</Text> : null}
          </Flexbox>
        )}

        {mode === 'server' && onToolsets.includes('knowledge') && canReadKnowledge && !knowledgeOff && (
          <Flexbox gap={12}>
            <Text weight={500}>{t('collections')}</Text>
            <Flexbox align="center" gap={16} horizontal justify="space-between">
              <Flexbox gap={2} style={{ minWidth: 0 }}>
                <Text>{t('collections.all')}</Text>
                <Text type="secondary">{allCollections ? t('collections.all.hint') : t('collections.selected.hint')}</Text>
              </Flexbox>
              <Switch aria-label={t('collections.all')} checked={allCollections} disabled={readOnly} onChange={(checked) => setAllCollections(checked)} />
            </Flexbox>
            {!allCollections && (
              <Select
                disabled={readOnly}
                label={t('collections.selected')}
                mode="multiple"
                onChange={(value) => setCollections(Array.isArray(value) ? value.map(String) : [])}
                options={collectionOptions}
                placeholder={t('collections.choose')}
                value={collections}
              />
            )}
            {knowledgeList.error ? <Text type="danger">{t('collections.failed')}</Text> : null}
          </Flexbox>
        )}

        {(questions.length > 0 || !readOnly) && (
          <Flexbox gap={8}>
            <Text weight={500}>{t('questions')}</Text>
            {questions.map((q, i) => (
              <Flexbox align="center" gap={8} horizontal key={i}>
                <Flexbox flex={1} style={{ minWidth: 0 }}>
                  <Input
                    aria-label={`${t('questions')} ${i + 1}`}
                    disabled={readOnly}
                    onChange={(e) => {
                      setQuestions((qs) => qs.map((v, j) => (j === i ? e.target.value : v)));
                      clear('questions');
                    }}
                    placeholder={t('questions.example')}
                    value={q}
                  />
                </Flexbox>
                {!readOnly && (
                  <ActionIcon
                    aria-label={t('questions.remove')}
                    icon={X}
                    onClick={() => setQuestions((qs) => qs.filter((_, j) => j !== i))}
                    title={t('questions.remove')}
                  />
                )}
              </Flexbox>
            ))}
            {errors.questions && <Text type="danger">{errors.questions}</Text>}
            {!readOnly && questions.length < 4 && (
              <Flexbox>
                <Button icon={Plus} onClick={() => setQuestions((qs) => [...qs, ''])} type="text">
                  {t('questions.add')}
                </Button>
              </Flexbox>
            )}
          </Flexbox>
        )}
      </Flexbox>
    </>
  );
}

export default function Editor() {
  const { id } = useParams();
  const isNew = !id || id === 'new';
  const agent = useSWR(isNew ? null : `/v1/agents/items/${id}`, () => call(api.GET('/v1/agents/items/{id}', { params: { path: { id: id! } } })));
  if (isNew) return <Form />;
  if (agent.error)
    return (
      <Result extra={<Button onClick={() => void agent.mutate()}>{text('system', 'retry')}</Button>} status="error" title={agent.error instanceof ApiError ? agent.error.message : text('system', 'errors.internal')} />
    );
  if (!agent.data) return <PageLoading />;
  return <Form agent={agent.data} key={agent.data.id} />;
}
