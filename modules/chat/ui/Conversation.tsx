import {
  ActionIcon,
  Alert,
  Button,
  confirmModal,
  createStaticStyles,
  cssVar,
  DropdownMenu,
  Flexbox,
  Icon,
  Input,
  Markdown,
  Skeleton,
  Text,
  toast,
} from '@lobehub/ui';
import { MatchSlot, send, useMatchNames, useSignal, useT } from '@nuevos/ui';
import {
  ArrowDown,
  Check,
  ChevronLeft,
  ChevronRight,
  Circle,
  Copy,
  Download,
  ListChecks,
  LoaderCircle,
  MoreHorizontal,
  Pencil,
  Pin,
  PinOff,
  RefreshCw,
  ShieldAlert,
  Trash2,
  Wrench,
} from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useNavigate, useParams } from 'react-router';
import useSWR from 'swr';

import { agentChanges, agentName, programName, useAgent, createVersion, getConversation, getRun, getRunOptions, postRunInput, refreshChats, setPinned, type FileRef, type ProgramOption, type Conversation as ConversationType } from './api';
import Composer, { FileChip, fileUrl, type SendInfo } from './Composer';
import ActionReceipt from './ActionReceipt';
import { answersOf, append, externalSummary, firstTextArgument, fold, isSettled, lastUserSeq, parseActionReceipt, previousSeq, stripActionProtocol, toolLabel, type PlanStep, type RawEvent, type Step } from './events';
import { conversationMarkdown } from './export';
import { followRun } from './stream';

const styles = createStaticStyles(({ css, cssVar }) => ({
  ask: css`max-width: 100%; box-sizing: border-box; padding: 16px; border-radius: 16px; background: color-mix(in srgb, ${cssVar.colorPrimary} 8%, ${cssVar.colorBgContainer}); white-space: pre-wrap; word-break: break-word;`,
  body: css`box-sizing: border-box; width: 100%; max-width: 808px; margin-inline: auto; padding: 8px 24px 24px;`,
  card: css`box-sizing: border-box; padding: 16px; border: 1px solid ${cssVar.colorBorderSecondary}; border-radius: 16px; background: ${cssVar.colorBgContainer};`,
  code: css`max-height: 240px; overflow: auto; margin: 0; padding: 8px 12px; border-radius: 8px; font-size: 12px; white-space: pre-wrap; word-break: break-word; background: ${cssVar.colorFillTertiary}; color: ${cssVar.colorTextSecondary};`,
  foot: css`position: sticky; inset-block-end: 0; box-sizing: border-box; width: 100%; max-width: 808px; margin-inline: auto; padding: 0 24px 16px; background: color-mix(in srgb, ${cssVar.colorBgLayout} 33%, ${cssVar.colorBgContainer});`,
  head: css`position: sticky; z-index: 2; inset-block-start: 0; box-sizing: border-box; padding: 12px 24px; background: color-mix(in srgb, ${cssVar.colorBgLayout} 33%, ${cssVar.colorBgContainer});`,
  option: css`
    cursor: pointer; height: 34px; padding: 0 14px; border: 1px solid ${cssVar.colorBorderSecondary}; border-radius: 17px;
    font: inherit; font-size: 14px; color: ${cssVar.colorTextSecondary}; background: ${cssVar.colorBgContainer};
    &:hover { color: ${cssVar.colorText}; border-color: ${cssVar.colorBorder}; }
  `,
  optionOn: css`color: ${cssVar.colorText}; border-color: ${cssVar.colorPrimaryBorder}; background: color-mix(in srgb, ${cssVar.colorPrimary} 8%, ${cssVar.colorBgContainer});`,
  step: css`
    display: flex; gap: 8px; align-items: center; width: 100%; min-height: 28px; padding: 0; border: 0;
    font: inherit; font-size: 14px; color: ${cssVar.colorTextSecondary}; text-align: start; background: transparent; cursor: pointer;
    > small { font-size: 12px; color: ${cssVar.colorTextTertiary}; }
    > :last-child { margin-inline-start: auto; transition: rotate .15s; }
  `,
  stepOpen: css`> :last-child { rotate: 90deg; }`,
  user: css`
    > button { opacity: 0; transition: opacity .15s; }
    &:hover > button, > button:focus-visible { opacity: 1; }
    @media (hover: none) { > button { opacity: 1; } }
  `,
  title: css`cursor: pointer; overflow: hidden; max-width: 60vw; padding: 0; border: 0; font: inherit; text-overflow: ellipsis; white-space: nowrap; color: inherit; background: none;`,
  inlineCode: css`
    padding: 1px 6px; border-radius: 4px; font-family: ${cssVar.fontFamilyCode}; font-size: 0.92em;
    background: ${cssVar.colorFillTertiary}; color: ${cssVar.colorText};
  `,
  details: css`
    summary { cursor: pointer; font-size: 13px; color: ${cssVar.colorTextSecondary}; }
    summary:hover { color: ${cssVar.colorText}; }
  `,
}));

type T = ReturnType<typeof useT<'chat'>>;

/** The name of a tool whose module has no view of its own, such as one of an external service. */
const toolName = (t: T, name: string, args: string) => t('step.tool', { name: toolLabel(name, args) });

const pretty = (value: string): string => {
  try {
    return JSON.stringify(JSON.parse(value), null, 2);
  } catch {
    return value;
  }
};

const oneLine = (value: string) => value.replace(/\s+/g, ' ').trim();

/** One sentence that says why an external run failed, in words anyone can read. */
function ExternalFailure({ code, message, t }: { code: string; message?: string; t: T }) {
  const kind = code.slice('external_'.length);
  switch (kind) {
    case 'offline': {
      const text = t('failed.external.offline');
      const command = 'nuevos-device run';
      const at = text.indexOf(command);
      return at < 0 ? (
        <>{text}</>
      ) : (
        <>
          {text.slice(0, at)}
          <code className={styles.inlineCode}>{command}</code>
          {text.slice(at + command.length)}
        </>
      );
    }
    case 'not_installed':
      return (
        <Flexbox gap={4}>
          <span>{t('failed.external.not_installed')}</span>
          {message && <span>{message}</span>}
        </Flexbox>
      );
    case 'not_logged_in':
      return (
        <Flexbox gap={4}>
          <span>{t('failed.external.not_logged_in')}</span>
          {message && <span>{message}</span>}
        </Flexbox>
      );
    case 'bad_dir':
      return <>{t('failed.external.bad_dir')}</>;
    case 'failed':
      return (
        <Flexbox gap={4}>
          <span>{t('failed.external.failed')}</span>
          {message && <span>{message}</span>}
        </Flexbox>
      );
    case 'unavailable':
      return <>{t('failed.external.unavailable')}</>;
    default:
      return <>{`${t('failed.body')}${message ? ` ${message}` : ''}`}</>;
  }
}

/** One line that says what a tool did. Its module may word it. A click shows the details. */
function StepLine({ external, step, t }: { external?: boolean; step: Step; t: T }) {
  const [open, setOpen] = useState(false);
  const summary = external ? externalSummary(step.name, step.arguments) : undefined;
  const arg = step.name === 'plugins__change_with_tool' || step.name === 'plugins__use_tool' ? '' : firstTextArgument(step.arguments);
  const note = step.approval === false ? t('step.refused') : step.state === 'done' ? undefined : t(`step.${step.state}`);
  const title = summary?.text ? `${step.name} · ${oneLine(summary.text)}` : step.name;
  const fallback = (
    <>
      <Icon icon={Wrench} size={16} />
      <Text ellipsis title={external ? title : undefined}>
        {external ? title : (
          <>
            {toolName(t, step.name, step.arguments)}
            {arg ? ` “${arg}”` : ''}
          </>
        )}
      </Text>
    </>
  );
  return (
    <Flexbox gap={4}>
      <button aria-expanded={open} className={`${styles.step} ${open ? styles.stepOpen : ''}`} onClick={() => setOpen(!open)} type="button">
        {external ? (
          fallback
        ) : (
          <MatchSlot
            data={{ arguments: step.arguments, result: step.result ?? '', state: step.state }}
            fallback={fallback}
            match={step.name}
            name="chat.step"
          />
        )}
        {note && <small>{note}</small>}
        <Icon icon={ChevronRight} size={14} />
      </button>
      {open && (
        <Flexbox gap={8} style={{ paddingInlineStart: 24 }}>
          {step.arguments && (
            <>
              <Text type="secondary">{t('step.arguments')}</Text>
              <pre className={styles.code}>{pretty(step.arguments)}</pre>
            </>
          )}
          {step.result !== undefined && (
            <>
              <Text type="secondary">{t('step.result')}</Text>
              <pre className={styles.code}>{pretty(step.result)}</pre>
            </>
          )}
        </Flexbox>
      )}
    </Flexbox>
  );
}

/** All steps while the assistant works. Afterwards the answer matters, so many of them fold into one line. */
function Steps({ busy, external, steps, t }: { busy: boolean; external?: boolean; steps: Step[]; t: T }) {
  const [open, setOpen] = useState(false);
  if (!steps.length) return null;
  const folds = !busy && steps.length > 3;
  return (
    <Flexbox gap={4}>
      {folds && (
        <button aria-expanded={open} className={`${styles.step} ${open ? styles.stepOpen : ''}`} onClick={() => setOpen(!open)} type="button">
          <Icon icon={ListChecks} size={16} />
          <Text type="secondary">{t('steps', { n: steps.length })}</Text>
          <Icon icon={ChevronRight} size={14} />
        </button>
      )}
      {(!folds || open) && steps.map((step) => <StepLine external={external} key={step.callId} step={step} t={t} />)}
    </Flexbox>
  );
}

function PlanList({ steps, t }: { steps: PlanStep[]; t: T }) {
  if (!steps.length) return null;
  return (
    <Flexbox className={styles.card} gap={6} style={{ padding: 12 }}>
      <Text strong type="secondary">
        {t('plan.title')}
      </Text>
      {steps.map((s, i) => (
        <Flexbox align="center" gap={8} horizontal key={`${s.title}-${i}`}>
          {s.state === 'done' ? (
            <span style={{ color: cssVar.colorSuccess, display: 'inline-flex' }}>
              <Icon icon={Check} size={15} />
            </span>
          ) : s.state === 'doing' ? (
            <span style={{ color: cssVar.colorPrimary, display: 'inline-flex' }}>
              <Icon icon={LoaderCircle} size={15} />
            </span>
          ) : (
            <span style={{ color: cssVar.colorTextTertiary, display: 'inline-flex' }}>
              <Icon icon={Circle} size={15} />
            </span>
          )}
          <Text type={s.state === 'done' ? 'secondary' : undefined}>{s.title}</Text>
        </Flexbox>
      ))}
    </Flexbox>
  );
}

function AskCard({ onSubmit, step, t }: { onSubmit: (content: string) => Promise<void>; step: Step; t: T }) {
  const questions = step.ask ?? [];
  const [chosen, setChosen] = useState<Record<number, string>>({});
  const [free, setFree] = useState<Record<number, string>>({});
  const [busy, setBusy] = useState(false);
  const answerOf = (i: number) => free[i]?.trim() || chosen[i] || '';
  const ready = questions.length > 0 && questions.every((_, i) => Boolean(answerOf(i)));
  const submit = async () => {
    setBusy(true);
    try {
      await onSubmit(JSON.stringify(questions.map((q, i) => ({ answer: answerOf(i), question: q.question }))));
    } catch (e) {
      toast.error(e instanceof Error ? e.message : t('load.failed'));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Flexbox className={styles.card} gap={12}>
      <Flexbox align="center" gap={8} horizontal>
        <Icon icon={ListChecks} size={18} />
        <Text strong>{t('ask.title')}</Text>
      </Flexbox>
      {questions.map((q, i) => (
        <Flexbox gap={8} key={i}>
          <Text>{q.question}</Text>
          {q.options.length > 0 && (
            <Flexbox gap={8} horizontal style={{ flexWrap: 'wrap' }}>
              {q.options.map((o) => (
                <button
                  className={`${styles.option} ${chosen[i] === o && !free[i]?.trim() ? styles.optionOn : ''}`}
                  key={o}
                  onClick={() => setChosen((p) => ({ ...p, [i]: o }))}
                  type="button"
                >
                  {o}
                </button>
              ))}
            </Flexbox>
          )}
          <Input
            onChange={(e) => setFree((p) => ({ ...p, [i]: e.target.value }))}
            placeholder={t('ask.placeholder')}
            value={free[i] ?? ''}
          />
        </Flexbox>
      ))}
      <Flexbox horizontal justify="end">
        <Button disabled={!ready} loading={busy} onClick={() => void submit()} type="primary">
          {t('ask.submit')}
        </Button>
      </Flexbox>
    </Flexbox>
  );
}

function AskDone({ step }: { step: Step }) {
  return answersOf(step).map((a) => (
    <Flexbox key={a.question}>
      <Text type="secondary">{a.question}</Text>
      <Text>{a.answer}</Text>
    </Flexbox>
  ));
}

function ApprovalCard({ external, onDecide, program, programs, step, t }: { external?: boolean; onDecide: (approved: boolean) => Promise<void>; program?: string; programs?: ProgramOption[]; step: Step; t: T }) {
  const [busy, setBusy] = useState(false);
  const [sent, setSent] = useState<boolean | undefined>(undefined);
  // Everything it will be called with, so that nobody agrees to something unseen.
  const args = pretty(step.arguments || '{}');
  const summary = external ? externalSummary(step.name, step.arguments) : undefined;
  const who = programName(program, programs);
  const title = !summary
    ? t('approval.title')
    : summary.kind === 'command'
      ? who
        ? t('approval.external.command', { program: who })
        : t('approval.external.command.generic')
      : summary.kind === 'file'
        ? who
          ? t('approval.external.file', { program: who })
          : t('approval.external.file.generic')
        : who
          ? t('approval.external.tool', { name: step.name, program: who })
          : t('approval.external.tool.generic', { name: step.name });
  const decide = async (approved: boolean) => {
    setBusy(true);
    try {
      await onDecide(approved);
      setSent(approved);
    } catch (e) {
      toast.error(e instanceof Error ? e.message : t('load.failed'));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Flexbox className={styles.card} gap={12}>
      <Flexbox align="center" gap={12} horizontal>
        <Icon icon={ShieldAlert} size={20} />
        <Flexbox gap={2} style={{ minWidth: 0 }}>
          <Text strong>{title}</Text>
          {!external && (
            <Text ellipsis type="secondary">
              {toolName(t, step.name, step.arguments)}
            </Text>
          )}
        </Flexbox>
      </Flexbox>
      {external && summary ? (
        <Flexbox gap={8}>
          {summary.text && <pre className={styles.code}>{summary.text}</pre>}
          {args !== '{}' && (
            <details className={styles.details}>
              <summary>{t('approval.details')}</summary>
              <pre className={styles.code} style={{ marginBlockStart: 8 }}>
                {args}
              </pre>
            </details>
          )}
        </Flexbox>
      ) : (
        args !== '{}' && <pre className={styles.code}>{args}</pre>
      )}
      {sent !== undefined ? (
        <Flexbox horizontal justify="flex-end">
          <Text type="secondary">{sent ? t('approval.sent.yes') : t('approval.sent.no')}</Text>
        </Flexbox>
      ) : (
        <Flexbox gap={8} horizontal justify="flex-end">
          <Button disabled={busy} onClick={() => void decide(false)}>
            {t('approval.no')}
          </Button>
          <Button disabled={busy} icon={Check} loading={busy} onClick={() => void decide(true)} type="primary">
            {t('approval.yes')}
          </Button>
        </Flexbox>
      )}
    </Flexbox>
  );
}

export default function Conversation() {
  const t = useT('chat');
  const blockTools = useMatchNames('chat.block');
  const { id } = useParams();
  const navigate = useNavigate();
  const conv = useSWR(id ? ['chat/conversation', id] : null, () => getConversation(id!));
  // The title is generated after the first answer; the header follows it.
  useSignal('chat', () => void conv.mutate());
  const options = useSWR('chat/options', getRunOptions, { shouldRetryOnError: false });
  const runId = conv.data?.run_id;
  const [events, setEvents] = useState<RawEvent[]>([]);
  const [text, setText] = useState('');
  const [editing, setEditing] = useState<{ files: FileRef[]; prev: number }>();
  const [round, setRound] = useState(0);
  // Sent while the run works, and not part of it yet.
  const [queued, setQueued] = useState<{ after: number; content: string; files: FileRef[] }[]>([]);
  const [renaming, setRenaming] = useState(false);
  const [draftTitle, setDraftTitle] = useState('');
  const [stick, setStick] = useState(true);
  // The input covers the end of the list, so the page scrolls and not the list.
  const toEnd = () => {
    const page = endRef.current?.closest('main');
    page?.scrollTo({ top: page.scrollHeight });
  };
  const stickRef = useRef(true);
  const endRef = useRef<HTMLDivElement>(null);
  const last = useRef(0);
  const { agent, gone } = useAgent(conv.data?.agent);
  const external = Boolean(agent?.external);
  const program = agent?.external?.program;
  const run = useSWR(runId ? ['chat/run', runId] : null, () => getRun(runId!));

  useEffect(() => {
    setEvents([]);
    setEditing(undefined);
    setText('');
    setQueued([]);
    last.current = 0;
  }, [runId]);

  // A new round begins when a settled run gets another message.
  useEffect(() => {
    if (!runId) return;
    const controller = new AbortController();
    let fresh: RawEvent[] = [];
    let frame = 0;
    void followRun(
      runId,
      last.current,
      (ev) => {
        if (ev.id !== undefined) last.current = ev.id;
        fresh.push(ev);
        frame ||= requestAnimationFrame(() => {
          const batch = fresh;
          [fresh, frame] = [[], 0];
          setEvents((prev) => append(prev, batch));
        });
      },
      controller.signal,
    );
    return () => {
      controller.abort();
      cancelAnimationFrame(frame);
    };
  }, [runId, round]);

  // Re-open the event stream when an interactive block resumes a settled run.
  useEffect(() => {
    if (!runId) return;
    const onAction = (event: Event) => {
      if ((event as CustomEvent<{ runId?: string }>).detail?.runId === runId) setRound((n) => n + 1);
    };
    window.addEventListener('nuevos:block-action', onAction);
    return () => window.removeEventListener('nuevos:block-action', onAction);
  }, [runId]);

  const folded = useMemo(() => fold(events), [events]);
  const status = folded.status || conv.data?.status || '';
  const settled = isSettled(status);
  const waiting = status === 'waiting';
  const composerBlocked = waiting && (folded.pendingAsk !== undefined || folded.pendingApprovals.length === 0);
  const pending = queued.filter((q) => !folded.items.some((i) => i.kind === 'user' && (i.message.seq ?? 0) > q.after && i.message.content === q.content));
  const failure = (e: unknown) => void toast.error(e instanceof Error ? e.message : t('load.failed'));

  // The sidebar learns the new state a moment after the run.
  useEffect(() => {
    const timer = setTimeout(refreshChats, 1000);
    return () => clearTimeout(timer);
  }, [status]);
  const versions = conv.data?.versions ?? [];
  const versionAt = versions.findIndex((v) => v.run_id === runId);
  const lastAnswerAt = useMemo(() => {
    for (let i = folded.items.length - 1; i >= 0; i--) if (folded.items[i].kind === 'answer') return i;
    return -1;
  }, [folded]);
  const latestPlanCall = useMemo(() => {
    let callId = '';
    for (const item of folded.items)
      if (item.kind === 'answer') for (const s of item.answer.steps) if (s.name === 'runs__plan' && s.plan?.length) callId = s.callId;
    return callId;
  }, [folded]);

  useEffect(() => {
    const el = endRef.current?.closest('main');
    if (!el) return;
    const onScroll = () => {
      const near = el.scrollHeight - el.scrollTop - el.clientHeight < 120;
      stickRef.current = near;
      setStick(near);
    };
    el.addEventListener('scroll', onScroll, { passive: true });
    return () => el.removeEventListener('scroll', onScroll);
  }, [!conv.data]);

  useEffect(() => {
    if (stickRef.current) toEnd();
  }, [folded, queued]);

  const goDown = () => {
    stickRef.current = true;
    setStick(true);
    toEnd();
  };

  const applyConversation = (next: ConversationType) => {
    void conv.mutate(next, false);
    refreshChats();
  };

  const regenerate = async (after: number) => {
    if (!id || !after) return;
    applyConversation(await createVersion(id, { after, approve: run.data?.approve, model: run.data?.model }));
  };

  const switchVersion = async (at: number) => {
    if (!id || at < 0 || at >= versions.length) return;
    applyConversation(await send<ConversationType>('PUT', `/v1/chat/conversations/${id}/version`, { run_id: versions[at].run_id }));
  };

  const onSend = async (info: SendInfo) => {
    if (!id || !runId) return;
    const files = info.files.map((f) => f.id);
    const content = info.message.trim();
    const changed = run.data && ((!external && run.data.model !== info.model) || (run.data.approve ?? '') !== (info.approve ?? ''));
    // A run keeps its model, so another one needs a new version.
    if (editing || (changed && settled)) {
      applyConversation(await createVersion(id, {
        after: editing ? editing.prev : folded.lastSeq,
        approve: info.approve,
        effort: external ? undefined : info.effort,
        files,
        message: content,
        model: external ? undefined : info.model || undefined,
      }));
      setEditing(undefined);
      return;
    }
    await postRunInput(runId, { files, message: content });
    if (settled) setRound((r) => r + 1);
    else setQueued((q) => [...q, { after: folded.lastSeq, content, files: info.files }]);
    stickRef.current = true;
  };

  const saveTitle = async () => {
    const title = draftTitle.trim();
    setRenaming(false);
    if (!id || !title || title === conv.data?.title) return;
    applyConversation(await send<ConversationType>('PATCH', `/v1/chat/conversations/${id}`, { title }));
  };

  const assistantName = agent
    ? agentName(agent, t('agent.default'))
    : gone
      ? t('agent.gone')
      : conv.data?.agent === 'default' || !conv.data
        ? t('agent.default')
        : conv.data.agent;

  /** The title of a step as the page shows it, for the Markdown export. */
  const stepTitle = (step: Step) => {
    if (external) {
      const summary = externalSummary(step.name, step.arguments);
      return summary.text ? `${step.name} · ${oneLine(summary.text)}` : step.name;
    }
    const arg = step.name === 'plugins__change_with_tool' || step.name === 'plugins__use_tool' ? '' : firstTextArgument(step.arguments);
    return toolName(t, step.name, step.arguments) + (arg ? ` “${arg}”` : '');
  };

  const togglePin = async () => {
    if (!id || !conv.data) return;
    applyConversation(await setPinned(id, !conv.data.pinned));
  };

  const exportMarkdown = () => {
    const current = conv.data?.title.trim() || t('export.untitled');
    // A step that failed or was refused says so, as on the page.
    const exportLabel = (step: Step) => {
      const note = step.approval === false ? t('step.refused') : step.state === 'failed' ? t('step.failed') : undefined;
      return note ? `${stepTitle(step)} — ${note}` : stepTitle(step);
    };
    const markdown = conversationMarkdown(conv.data?.title ?? '', t('export.you'), assistantName, folded.items, exportLabel);
    const url = URL.createObjectURL(new Blob([markdown], { type: 'text/markdown;charset=utf-8' }));
    const link = document.createElement('a');
    link.href = url;
    link.download = `${current.replace(/[\\/:*?"<>|]/g, '-')}.md`;
    link.click();
    URL.revokeObjectURL(url);
  };

  const remove = () => {
    if (!id) return;
    void confirmModal({
      cancelText: t('cancel'),
      content: t('delete.content'),
      okButtonProps: { danger: true },
      okText: t('delete'),
      onOk: async () => {
        await send<unknown>('DELETE', `/v1/chat/conversations/${id}`);
        refreshChats();
        toast.success(t('deleted'));
        navigate('/');
      },
      title: t('delete.title', { name: conv.data?.title ?? '' }),
    });
  };

  if (conv.error)
    return (
      <Flexbox gap={16} style={{ padding: 24 }}>
        <Alert description={conv.error instanceof Error ? conv.error.message : t('load.failed')} title={t('load.failed')} type="error" />
        <span>
          <Button onClick={() => void conv.mutate()}>{t('retry')}</Button>
        </span>
      </Flexbox>
    );
  if (!conv.data)
    return (
      <Flexbox style={{ padding: 24 }}>
        <Skeleton />
      </Flexbox>
    );

  const title = conv.data.title;

  return (
    <Flexbox style={{ minHeight: '100%' }}>
      <Flexbox align="center" className={styles.head} horizontal justify="space-between">
        {renaming ? (
          <Input
            autoFocus
            onBlur={() => void saveTitle()}
            onChange={(e) => setDraftTitle(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') void saveTitle();
              if (e.key === 'Escape') setRenaming(false);
            }}
            placeholder={t('title.label')}
            value={draftTitle}
          />
        ) : (
          <button
            className={styles.title}
            onClick={() => {
              setDraftTitle(title);
              setRenaming(true);
            }}
            title={t('rename')}
            type="button"
          >
            <Text strong>{title}</Text>
          </button>
        )}
        <Flexbox align="center" gap={12} horizontal style={{ flex: 'none' }}>
          {versions.length > 1 && versionAt >= 0 && (
            <Flexbox align="center" gap={4} horizontal style={{ flex: 'none' }}>
              <ActionIcon disabled={versionAt === 0} icon={ChevronLeft} onClick={() => void switchVersion(versionAt - 1).catch(failure)} size="small" title={t('version.prev')} />
              <Text type="secondary">{t('version.of', { current: versionAt + 1, total: versions.length })}</Text>
              <ActionIcon
                disabled={versionAt === versions.length - 1}
                icon={ChevronRight}
                onClick={() => void switchVersion(versionAt + 1).catch(failure)}
                size="small"
                title={t('version.next')}
              />
            </Flexbox>
          )}
          <DropdownMenu
            items={[
              {
                icon: conv.data.pinned ? PinOff : Pin,
                key: 'pin',
                label: conv.data.pinned ? t('unpin') : t('pin'),
                onClick: () => void togglePin().catch(failure),
              },
              { icon: Download, key: 'export', label: t('export'), onClick: exportMarkdown },
              {
                key: 'rename',
                label: t('rename'),
                onClick: () => {
                  setDraftTitle(title);
                  setRenaming(true);
                },
              },
              { danger: true, icon: Trash2, key: 'delete', label: t('delete'), onClick: remove },
            ]}
          >
            <ActionIcon icon={MoreHorizontal} title={t('more.actions')} />
          </DropdownMenu>
        </Flexbox>
      </Flexbox>

      <Flexbox className={styles.body} flex={1} gap={20}>
        {folded.items.map((item, i) => {
          if (item.kind === 'user') {
            const { message } = item;
            const receipt = message.content ? parseActionReceipt(message.content) : null;
            return (
              <Flexbox align="flex-end" className={styles.user} gap={4} horizontal justify="flex-end" key={`u-${message.seq ?? i}`}>
                {message.seq !== undefined && settled && !gone && (
                  <ActionIcon
                    icon={Pencil}
                    onClick={() => {
                      setEditing({ files: message.files, prev: previousSeq(events, message.seq!) });
                      setText(stripActionProtocol(message.content));
                    }}
                    size="small"
                    title={t('edit')}
                  />
                )}
                <Flexbox align="flex-end" gap={8} style={{ maxWidth: '80%' }}>
                {receipt ? (
                  <ActionReceipt receipt={receipt} />
                ) : message.content ? (
                  <div className={styles.ask}>{message.content}</div>
                ) : null}
                {message.files.length > 0 && (
                  <Flexbox gap={8} horizontal justify="end" style={{ flexWrap: 'wrap' }}>
                    {message.files.map((f) =>
                      f.type.startsWith('image/') ? (
                        <a download={f.name} href={fileUrl(f.id)} key={f.id}>
                          <img alt={f.name} src={fileUrl(f.id)} style={{ borderRadius: 12, maxHeight: 180, maxWidth: 320, objectFit: 'cover' }} />
                        </a>
                      ) : (
                        <FileChip file={f} key={f.id} />
                      ),
                    )}
                  </Flexbox>
                )}
                </Flexbox>
              </Flexbox>
            );
          }
          if (item.kind === 'compact')
            return (
              <Flexbox align="center" horizontal justify="center" key={`c-${item.seq ?? i}`}>
                <Text type="secondary">{t('compact.note')}</Text>
              </Flexbox>
            );
          const { answer } = item;
          const fullText = `${answer.text}${answer.streaming}`;
          return (
            <Flexbox gap={12} key={`a-${answer.seq ?? i}`}>
              <Steps busy={i === lastAnswerAt && !settled} external={external} steps={answer.steps.filter((s) => s.name !== 'runs__plan' && s.name !== 'runs__ask' && !blockTools.has(s.name))} t={t} />
              {answer.steps.map((step) =>
                blockTools.has(step.name) ? (
                  <MatchSlot
                    data={{ arguments: step.arguments, callId: step.callId, result: step.result ?? '', runId: runId ?? '', state: step.state }}
                    fallback={null}
                    key={step.callId}
                    match={step.name}
                    name="chat.block"
                  />
                ) : step.name === 'runs__plan' && step.callId === latestPlanCall && step.plan ? (
                  <PlanList key={step.callId} steps={step.plan} t={t} />
                ) : step.name !== 'runs__ask' || !step.ask?.length ? null : step.result !== undefined ? (
                  <AskDone key={step.callId} step={step} />
                ) : (
                  <AskCard
                    key={step.callId}
                    onSubmit={(content) => postRunInput(runId!, { tool_results: [{ call_id: step.callId, content }] }).then(() => undefined)}
                    step={step}
                    t={t}
                  />
                ),
              )}
              {fullText ? <Markdown variant="chat">{fullText}</Markdown> : null}
              {answer.files.length > 0 && (
                <Flexbox gap={8} horizontal style={{ flexWrap: 'wrap' }}>
                  {answer.files.map((f) => (
                    <FileChip file={f} key={f.id} />
                  ))}
                </Flexbox>
              )}
              {folded.pendingApprovals
                .filter((s) => answer.steps.some((x) => x.callId === s.callId))
                .map((s) => (
                  <ApprovalCard
                    external={external}
                    key={s.callId}
                    onDecide={(approved) => postRunInput(runId!, { approvals: [{ call_id: s.callId, approved }] }).then(() => undefined)}
                    program={program}
                    programs={options.data?.programs}
                    step={s}
                    t={t}
                  />
                ))}
              {i === lastAnswerAt && settled && answer.text && (
                <Flexbox gap={4} horizontal>
                  <ActionIcon
                    icon={Copy}
                    onClick={() => {
                      void navigator.clipboard
                        ?.writeText(answer.text)
                        .then(() => toast.success(t('copied')))
                        .catch(() => {});
                    }}
                    size="small"
                    title={t('copy')}
                  />
                  {status !== 'cancelled' && !gone && (
                    <ActionIcon
                      icon={RefreshCw}
                      onClick={() => void regenerate(lastUserSeq(folded)).catch(failure)}
                      size="small"
                      title={t('regenerate')}
                    />
                  )}
                </Flexbox>
              )}
            </Flexbox>
          );
        })}

        {pending.map((q, i) => (
          <Flexbox gap={4} key={i} style={{ alignItems: 'flex-end', opacity: 0.6 }}>
            {q.content && <div className={styles.ask}>{q.content}</div>}
            <Text style={{ fontSize: 12 }} type="secondary">
              {[...q.files.map((f) => f.name), t('queued')].join(' · ')}
            </Text>
          </Flexbox>
        ))}
        {status === 'cancelled' && (
          <Flexbox align="center" gap={12} horizontal>
            <Text type="secondary">{t('stopped')}</Text>
            {!gone && (
              <Button icon={RefreshCw} onClick={() => void regenerate(lastUserSeq(folded)).catch(failure)} size="small">
                {t('regenerate')}
              </Button>
            )}
          </Flexbox>
        )}
        {status === 'failed' && (
          <Flexbox gap={12}>
            <Alert
              description={
                folded.errorCode?.startsWith('external_') ? (
                  <ExternalFailure code={folded.errorCode} message={folded.error} t={t} />
                ) : (
                  `${t('failed.body')}${folded.error ? ` ${folded.error}` : ''}`
                )
              }
              title={t('failed.title')}
              type="error"
            />
            <span>
              {!gone && (
                <Button icon={RefreshCw} onClick={() => void regenerate(lastUserSeq(folded)).catch(failure)}>
                  {t('regenerate')}
                </Button>
              )}
            </span>
          </Flexbox>
        )}
        <div ref={endRef} />
      </Flexbox>

      {!stick && (
        <Flexbox horizontal justify="center" style={{ paddingBottom: 8 }}>
          <Button icon={ArrowDown} onClick={goDown} size="small">
            {t('scroll.down')}
          </Button>
        </Flexbox>
      )}
      <div className={styles.foot}>
        {editing && (
          <Flexbox align="center" gap={8} horizontal justify="space-between" style={{ padding: '4px 12px' }}>
            <Text type="secondary">{t('editing')}</Text>
            <Button
              onClick={() => {
                setEditing(undefined);
                setText('');
              }}
              size="small"
              type="text"
            >
              {t('cancel')}
            </Button>
          </Flexbox>
        )}
        {gone && settled ? (
          <Text type="secondary">{t('agent.gone.note')}</Text>
        ) : (
          <Composer
            blocked={composerBlocked}
            changes={agentChanges(agent, options.data?.toolsets)}
            external={external}
            files={editing?.files}
            onSend={onSend}
            onStop={async () => {
              if (runId) await send<unknown>('POST', `/v1/runs/${runId}/cancel`);
            }}
            onText={setText}
            placeholder={t(waiting ? (composerBlocked ? 'waiting.placeholder' : 'approval.placeholder') : 'continue.placeholder')}
            rows={1}
            running={status === 'running' || waiting}
            settings={run.data && { approve: run.data.approve ?? '', model: external ? '' : run.data.model }}
            text={text}
          />
        )}
      </div>
    </Flexbox>
  );
}
