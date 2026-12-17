import { Alert, Empty, Flexbox, Input, Markdown, Modal, Select, Skeleton, Tag, Text, TextArea, ActionIcon } from '@lobehub/ui';
import { Action, api, call, DialogAction, get, ListPage, type Schemas, text, useLanguage, useT } from '@nuevos/ui';
import { History, Pause, Pencil, Play, Trash2, Zap } from 'lucide-react';
import { useState } from 'react';
import useSWR from 'swr';

import { format, type Kind, kinds, parse, type Plan } from './cron';

type Task = Schemas['TasksTask'];
interface Request {
  messages?: { content: string; role: string }[];
  model?: string;
}
interface Draft extends Plan {
  message: string;
  model: string;
  name: string;
  timezone: string;
}

const here = () => Intl.DateTimeFormat().resolvedOptions().timeZone;
const request = (t: Task) => (t.request ?? {}) as Request;
const save = (id: string, t: Pick<Task, 'active' | 'cron' | 'name' | 'request' | 'timezone'>) =>
  call(api.PUT('/v1/schedules/tasks/{id}', { body: { active: t.active, cron: t.cron, name: t.name, request: t.request, timezone: t.timezone }, params: { path: { id } } }));
const at = (time: string, language: string, timeZone?: string) => new Intl.DateTimeFormat(language, { dateStyle: 'medium', timeStyle: 'short', timeZone }).format(new Date(time));

/** "Every day at 09:00", or the cron expression when it is not one of ours. */
function useWhen() {
  const t = useT('schedules');
  const language = useLanguage();
  const day = (d: number) => new Intl.DateTimeFormat(language, { timeZone: 'UTC', weekday: 'long' }).format(new Date(Date.UTC(2024, 0, 7 + d)));
  return { day, say: (cron: string) => { const p = parse(cron); return p.kind === 'custom' ? cron : t(`when.${p.kind}`, { day: day(p.day), minute: Number(p.time.slice(3)), time: p.time }); } };
}

function Edit({ onDone, task }: { onDone: () => void; task?: Task }) {
  const t = useT('schedules');
  const { day } = useWhen();
  const models = useSWR('/v1/runs/options', () => get<{ models: { name: string }[] }>('/v1/runs/options'));
  const start = (): Draft => ({
    ...parse(task?.cron ?? '0 9 * * *'),
    message: (task && request(task).messages?.at(-1)?.content) ?? '',
    model: (task && request(task).model) ?? models.data?.models[0]?.name ?? '',
    name: task?.name ?? '',
    timezone: task?.timezone ?? here(),
  });
  const [draft, setDraft] = useState(start);
  const set = (change: Partial<Draft>) => setDraft((d) => ({ ...d, ...change }));
  const send = async () => {
    const before = task ? request(task) : {};
    await save(task?.id ?? crypto.randomUUID(), {
      active: task?.active ?? true,
      cron: format(draft),
      name: draft.name.trim(),
      // Keeps what this form does not show, such as tools.
      request: { ...before, messages: [...(before.messages ?? []).slice(0, -1), { content: draft.message, role: 'user' }], model: draft.model },
      timezone: draft.timezone,
    });
    onDone();
  };
  return (
    <DialogAction
      do={send}
      icon={task && Pencil}
      label={t(task ? 'edit' : 'create')}
      needs="schedules:write"
      onOpen={() => setDraft(start())}
      ready={Boolean(draft.name.trim() && draft.message.trim() && draft.model && (draft.kind === 'custom' ? draft.cron.trim() : draft.time))}
      submit={text('system', 'save')}
      success={t('saved')}
      title={t(task ? 'edit' : 'create')}
    >
      <Input label={t('name')} maxLength={200} onChange={(e) => set({ name: e.target.value })} placeholder={t('name.example')} value={draft.name} />
      <TextArea autoSize={{ maxRows: 10, minRows: 4 }} label={t('message')} onChange={(e) => set({ message: e.target.value })} placeholder={t('message.example')} value={draft.message} />
      <Select label={t('model')} onChange={(v) => set({ model: v as string })} options={[...new Set([...(models.data?.models ?? []).map((m) => m.name), draft.model].filter(Boolean))].map((m) => ({ label: m, value: m }))} value={draft.model || undefined} />
      <Flexbox gap={12} horizontal>
        <Flexbox flex={1}>
          <Select label={t('when')} onChange={(v) => set({ kind: v as Kind })} options={kinds.map((k) => ({ label: t(`kind.${k}`), value: k }))} value={draft.kind} />
        </Flexbox>
        {draft.kind === 'weekly' && (
          <Flexbox flex={1}>
            <Select label={t('day')} onChange={(v) => set({ day: Number(v) })} options={[1, 2, 3, 4, 5, 6, 0].map((d) => ({ label: day(d), value: String(d) }))} value={String(draft.day)} />
          </Flexbox>
        )}
        <Flexbox flex={1}>
          {draft.kind === 'custom' ? (
            <Input label={t('cron')} onChange={(e) => set({ cron: e.target.value })} placeholder="0 9 1 * *" value={draft.cron} />
          ) : draft.kind === 'hourly' ? (
            <Input label={t('minute')} max={59} min={0} onChange={(e) => set({ time: `00:${String(Math.min(59, Math.max(0, Number(e.target.value) || 0))).padStart(2, '0')}` })} type="number" value={String(Number(draft.time.slice(3)))} />
          ) : (
            <Input label={t('time')} onChange={(e) => set({ time: e.target.value })} type="time" value={draft.time} />
          )}
        </Flexbox>
      </Flexbox>
      <Text type="secondary">{t('timezone', { zone: draft.timezone })}</Text>
    </DialogAction>
  );
}

interface Run {
  error?: { message: string };
  output: string;
  status: string;
}

/** The answers of the last starts, one at a time. */
function Results({ task }: { task: Task }) {
  const t = useT('schedules');
  const language = useLanguage();
  const [open, setOpen] = useState(false);
  const [picked, setPicked] = useState<string>();
  const starts = useSWR(open && ['schedules/starts', task.id], () => call(api.GET('/v1/schedules/tasks/{id}/starts', { params: { path: { id: task.id }, query: { size: 50 } } })));
  const start = starts.data?.items.find((s) => s.at === picked) ?? starts.data?.items[0];
  const run = useSWR(open && start?.run_id && ['runs', start.run_id], () => get<Run>(`/v1/runs/${start!.run_id}`), { refreshInterval: (r) => (r?.status === 'running' ? 2000 : 0) });
  const failed = starts.error ?? run.error;
  return (
    <>
      <ActionIcon aria-label={t('results')} icon={History} onClick={() => setOpen(true)} title={t('results')} />
      <Modal footer={null} onCancel={() => setOpen(false)} open={open} title={t('results.of', { name: task.name })} width={720}>
        <Flexbox gap={16} style={{ minHeight: 160 }}>
          {failed ? (
            <Alert title={failed.message} type="error" />
          ) : !starts.data ? (
            <Skeleton />
          ) : !start ? (
            <Empty description={t('results.none')} />
          ) : (
            <>
              <Select label={t('started')} onChange={(v) => setPicked(v as string)} options={starts.data.items.map((s) => ({ label: at(s.at, language, task.timezone), value: s.at }))} value={start.at} />
              {start.error ? (
                <Alert description={start.error} title={t('not.started')} type="error" />
              ) : !run.data ? (
                <Skeleton />
              ) : run.data.status === 'running' ? (
                <Text type="secondary">{t('working')}</Text>
              ) : run.data.error ? (
                <Alert description={run.data.error.message} title={t('failed')} type="error" />
              ) : run.data.status === 'waiting' ? (
                <Alert title={t('waiting')} type="warning" />
              ) : (
                <Markdown variant="chat">{run.data.output}</Markdown>
              )}
            </>
          )}
        </Flexbox>
      </Modal>
    </>
  );
}

export default function Schedules() {
  const t = useT('schedules');
  const language = useLanguage();
  const { say } = useWhen();
  return (
    <ListPage<Task>
      actions={(reload) => <Edit onDone={reload} />}
      columns={[
        { dataIndex: 'name', ellipsis: true, title: t('name') },
        { dataIndex: 'cron', render: (_, s) => <Flexbox><Text>{say(s.cron)}</Text>{s.timezone !== here() && <Text type="secondary">{s.timezone}</Text>}</Flexbox>, title: t('when'), width: 200 },
        {
          dataIndex: 'next_at',
          render: (_, s) =>
            s.next_at ? at(s.next_at, language, s.timezone) : (
              <Flexbox gap={4}>
                <span><Tag color={s.paused_reason ? 'error' : undefined}>{t(s.paused_reason ? 'stopped' : 'paused')}</Tag></span>
                {s.paused_reason && <Text type="secondary">{s.paused_reason}</Text>}
              </Flexbox>
            ),
          title: t('next'),
          width: 220,
        },
        { dataIndex: 'last_start', render: (_, s) => (s.last_start ? at(s.last_start.at, language, s.timezone) : '--'), title: t('last'), width: 200 },
      ]}
      description={t('description')}
      load={({ page, size }) => call(api.GET('/v1/schedules/tasks', { params: { query: { page, size } } }))}
      rowActions={(s, reload) => (
        <Flexbox gap={4} horizontal>
          <Results task={s} />
          <Action
            do={() => call(api.POST('/v1/schedules/tasks/{id}/start', { params: { path: { id: s.id } } })).then(() => void setTimeout(reload, 1500))}
            icon={Zap}
            label={t('start')}
            needs="schedules:write"
            success={t('start.done')}
          />
          <Action do={() => save(s.id, { ...s, active: !s.active }).then(reload)} icon={s.active ? Pause : Play} label={t(s.active ? 'pause' : 'resume')} needs="schedules:write" success={t(s.active ? 'pause.done' : 'resume.done')} />
          <Edit key={s.cron + s.name} onDone={reload} task={s} />
          <Action
            confirm={{ content: t('delete.content'), title: t('delete.title', { name: s.name }) }}
            danger
            do={() => call(api.DELETE('/v1/schedules/tasks/{id}', { params: { path: { id: s.id } } })).then(reload)}
            icon={Trash2}
            label={text('system', 'delete')}
            needs="schedules:write"
            success={t('deleted')}
          />
        </Flexbox>
      )}
      rowActionsWidth={200}
      rowKey="id"
      title={t('title')}
    />
  );
}
