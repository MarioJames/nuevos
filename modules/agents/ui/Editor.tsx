import { ActionIcon, Alert, Button, Flexbox, Input, Result, Select, Switch, Text, TextArea, toast } from '@lobehub/ui';
import { PageHeader, PageLoading } from '@lobehub/ui/dashboard';
import { Action, ApiError, api, call, find, get, MARK_COLORS, Mark, text, useCan, useT, type Schemas } from '@nuevos/ui';
import { Plus, Trash2, X } from 'lucide-react';
import { useState } from 'react';
import { useNavigate, useParams } from 'react-router';
import useSWR, { mutate } from 'swr';

type Agent = Schemas['AgentsAgent'];

interface Options {
  models: { images: boolean; name: string }[];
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

        <Select
          disabled={readOnly}
          label={t('model')}
          onChange={(v) => setModel(v === '__default__' ? '' : (v as string))}
          options={modelChoices}
          value={model === '' ? '__default__' : model}
        />

        {toolsets.length > 0 && (
          <Flexbox gap={12}>
            <Text weight={500}>{t('abilities')}</Text>
            {toolsets.map((value) => ability(value, toolTitle(value), toolDescription(value), onToolsets.includes(value), setToolsetsOn, onToolsets))}
          </Flexbox>
        )}

        {onToolsets.includes('plugins') && (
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

        {onToolsets.includes('knowledge') && canReadKnowledge && !knowledgeOff && (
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
