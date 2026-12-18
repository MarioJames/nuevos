// Folding the stored and live events of a run into messages for the page.
// Pure: the same events always give the same messages, nothing is fetched.

import type { FileRef } from './api';

export interface RawEvent {
  /** The sequence number of a stored event. Live events have none. */
  id?: number;
  type: string;
  data: Record<string, unknown>;
}

export type StepState = 'done' | 'failed' | 'waiting' | 'working';

export interface PlanStep {
  state: string;
  title: string;
}

export interface AskQuestion {
  options: string[];
  question: string;
}

/** What the person answered to runs__ask, as it is sent to the assistant. */
export interface AskAnswer {
  answer: string;
  question: string;
}

export interface Step {
  approval?: boolean;
  arguments: string;
  ask?: AskQuestion[];
  callId: string;
  deferred?: boolean;
  files: FileRef[];
  later?: boolean;
  name: string;
  plan?: PlanStep[];
  result?: string;
  seq?: number;
  state: StepState;
}

export interface Answer {
  files: FileRef[];
  seq?: number;
  steps: Step[];
  /** Live text after the last stored event, shown until the stored text replaces it. */
  streaming: string;
  text: string;
}

export interface UserMessage {
  content: string;
  files: FileRef[];
  seq?: number;
}

export type ActionReceiptStyle = 'stamp' | 'callout' | 'ticket' | 'command' | 'compact';
export type ActionReceiptTone = 'neutral' | 'info' | 'success' | 'warning' | 'danger';

export interface ActionMetaField {
  label: string;
  value: string;
}

export interface ParsedActionReceipt {
  badge?: string;
  meta: ActionMetaField[];
  promptText: string;
  style: ActionReceiptStyle;
  subtitle?: string;
  title: string;
  tone: ActionReceiptTone;
}

export type Item =
  | { answer: Answer; kind: 'answer' }
  | { kind: 'compact'; messages: number; seq?: number; summary: string }
  | { kind: 'user'; message: UserMessage };

export interface Folded {
  /** The error text of a failed run, when the run said why. */
  error?: string;
  /** The error code of a failed run, such as external_offline. */
  errorCode?: string;
  items: Item[];
  /** The sequence number of the last stored event seen. */
  lastSeq: number;
  /** The latest plan, set again in full by every runs__plan call. */
  plan: PlanStep[];
  /** Steps still waiting for an approval: unresolved, not later, not the ask tool. */
  pendingApprovals: Step[];
  /** The step of runs__ask that waits for answers, when there is one. */
  pendingAsk?: Step;
  status: string;
}

const SETTLED = new Set(['cancelled', 'completed', 'failed']);

const text = (v: unknown): string => (typeof v === 'string' ? v : v == null ? '' : String(v));

const filesOf = (v: unknown): FileRef[] => {
  if (!Array.isArray(v)) return [];
  return v.flatMap((f) => {
    if (!f || typeof f !== 'object') return [];
    const o = f as Record<string, unknown>;
    if (typeof o.id !== 'string' || !o.id) return [];
    return [{ id: o.id, name: text(o.name) || o.id, size: Number(o.size) || 0, type: text(o.type) }];
  });
};

/** A tool result may carry files as JSON: {"files":[{id,name,type,size}], ...}. */
export const filesInResult = (result: string): FileRef[] => {
  try {
    const parsed = JSON.parse(result) as unknown;
    if (parsed && typeof parsed === 'object') return filesOf((parsed as Record<string, unknown>).files);
  } catch {}
  return [];
};

const planOf = (step: Step): PlanStep[] => {
  try {
    const parsed = JSON.parse(step.arguments) as { steps?: unknown };
    if (!Array.isArray(parsed.steps)) return [];
    return parsed.steps.flatMap((s) => {
      if (!s || typeof s !== 'object') return [];
      const o = s as Record<string, unknown>;
      return [{ state: text(o.state) || 'todo', title: text(o.title) }];
    });
  } catch {
    return [];
  }
};

const askOf = (step: Step): AskQuestion[] => {
  try {
    const parsed = JSON.parse(step.arguments) as { questions?: unknown };
    if (!Array.isArray(parsed.questions)) return [];
    return parsed.questions.flatMap((q) => {
      if (!q || typeof q !== 'object') return [];
      const o = q as Record<string, unknown>;
      return [{ options: Array.isArray(o.options) ? o.options.map(text).filter(Boolean) : [], question: text(o.question) }];
    });
  } catch {
    return [];
  }
};

export function fold(events: RawEvent[]): Folded {
  const items: Item[] = [];
  const byCall = new Map<string, Step>();
  let answer: Answer | undefined;
  let live = '';
  let plan: PlanStep[] = [];
  let status = '';
  let error: string | undefined;
  let errorCode: string | undefined;
  let lastSeq = 0;

  const ensureAnswer = (seq?: number): Answer => {
    if (!answer) {
      answer = { files: [], seq, steps: [], streaming: '', text: '' };
      items.push({ answer, kind: 'answer' });
    } else if (answer.seq === undefined) answer.seq = seq;
    return answer;
  };
  const findStep = (callId: string): Step | undefined => byCall.get(callId);
  const eachStep = (fn: (s: Step) => void) => {
    for (const item of items) if (item.kind === 'answer') item.answer.steps.forEach(fn);
  };

  for (const ev of events) {
    const data = ev.data ?? {};
    if (ev.id !== undefined) {
      if (ev.id <= lastSeq) continue; // a reconnect may repeat the last stored event
      lastSeq = ev.id;
      live = ''; // stored text replaces the live text streamed for it
    }
    switch (ev.type) {
      case 'user': {
        items.push({ kind: 'user', message: { content: text(data.content), files: filesOf(data.files), seq: ev.id } });
        answer = undefined;
        break;
      }
      case 'assistant': {
        const a = ensureAnswer(ev.id);
        const content = text(data.content);
        if (content) a.text = a.text ? `${a.text}${a.text.endsWith('\n') || content.startsWith('\n') ? '' : '\n\n'}${content}` : content;
        const calls = Array.isArray(data.tool_calls) ? data.tool_calls : [];
        for (const c of calls) {
          if (!c || typeof c !== 'object') continue;
          const o = c as Record<string, unknown>;
          const step: Step = {
            arguments: text(o.arguments),
            callId: text(o.id),
            files: [],
            name: text(o.name),
            seq: ev.id,
            state: 'working',
          };
          if (step.name === 'runs__plan') {
            step.plan = planOf(step);
            plan = step.plan;
          } else if (step.name === 'runs__ask') step.ask = askOf(step);
          a.steps.push(step);
          if (step.callId) byCall.set(step.callId, step);
        }
        break;
      }
      case 'tool': {
        const callId = text(data.tool_call_id);
        const result = typeof data.content === 'string' ? data.content : data.content == null ? '' : JSON.stringify(data.content);
        let step = findStep(callId);
        if (!step) {
          step = { arguments: '', callId, files: [], name: '', seq: ev.id, state: 'working' };
          ensureAnswer(ev.id).steps.push(step);
          if (callId) byCall.set(callId, step);
        }
        step.result = result;
        step.state = result.startsWith('Error: ') ? 'failed' : 'done';
        step.files = filesInResult(result);
        const a = ensureAnswer();
        for (const f of step.files) if (!a.files.some((x) => x.id === f.id)) a.files.push(f);
        if (step.name === 'runs__plan') plan = planOf(step);
        break;
      }
      case 'deferred': {
        const callId = text(data.call_id);
        let step = findStep(callId);
        if (!step) {
          step = { arguments: text(data.arguments), callId, deferred: true, files: [], name: text(data.name), seq: ev.id, state: 'waiting' };
          ensureAnswer(ev.id).steps.push(step);
          if (callId) byCall.set(callId, step);
        } else {
          if (!step.name && text(data.name)) step.name = text(data.name);
          if (!step.arguments && text(data.arguments)) step.arguments = text(data.arguments);
          step.deferred = true;
          step.state = 'waiting';
        }
        break;
      }
      case 'approval': {
        const step = findStep(text(data.call_id));
        if (step) {
          step.approval = data.approved === true;
          if (step.deferred && step.approval) step.state = 'working';
        }
        break;
      }
      case 'notice': {
        const callId = text(data.call_id);
        let step = findStep(callId);
        if (!step) {
          step = { arguments: text(data.arguments), callId, files: [], name: text(data.name), seq: ev.id, state: 'working' };
          ensureAnswer(ev.id).steps.push(step);
          if (callId) byCall.set(callId, step);
        }
        const outcome = text(data.outcome);
        if (outcome === 'approved') {
          const content = text(data.content);
          step.result = content;
          step.state = content.startsWith('Error: ') ? 'failed' : 'done';
          step.files = filesInResult(content);
          const a = ensureAnswer();
          for (const f of step.files) if (!a.files.some((x) => x.id === f.id)) a.files.push(f);
        } else if (outcome === 'declined') {
          step.approval = false;
          step.state = 'failed';
          step.result = 'Error: the user declined this call, so it did not run.';
          step.files = [];
        } else if (outcome === 'stopped') {
          step.state = 'failed';
          step.result = 'Error: the run stopped before a decision, so it did not run.';
          step.files = [];
        }
        break;
      }
      case 'later': {
        const step = findStep(text(data.call_id));
        if (step) {
          step.later = true;
          step.state = 'waiting';
        }
        break;
      }
      case 'compact': {
        items.push({ kind: 'compact', messages: Number(data.messages) || 0, seq: ev.id, summary: text(data.summary) });
        answer = undefined;
        break;
      }
      case 'status': {
        status = text(data.status);
        const e = data.error as { code?: unknown; message?: unknown } | undefined;
        error = e?.message ? text(e.message) : undefined;
        errorCode = e?.code ? text(e.code) : undefined;
        if (status === 'waiting') eachStep((s) => { if (s.state === 'working') s.state = 'waiting'; });
        if (status === 'running')
          eachStep((s) => {
            if (s.state === 'waiting' && !s.later && s.name !== 'runs__ask' && !(s.deferred && s.approval === undefined)) s.state = 'working';
          });
        if (status === 'failed')
          eachStep((s) => {
            if (s.state === 'working' || s.state === 'waiting') s.state = 'failed';
          });
        break;
      }
      case 'delta': {
        live += text(data.text);
        ensureAnswer().streaming = live;
        break;
      }
      case 'retry': {
        live = '';
        if (answer) answer.streaming = '';
        break;
      }
      case 'goal_check':
        // An internal engine continuation event, not shown as a user message.
        break;
      default:
        break;
    }
    // Live text of an answer that a stored event has just replaced is gone.
    if (answer && ev.id !== undefined) answer.streaming = '';
  }

  const unresolved = (item: Item): Step[] =>
    item.kind === 'answer' ? item.answer.steps.filter((s) => s.result === undefined && s.state === 'waiting') : [];
  const pendingApprovals = items.flatMap(unresolved).filter((s) => !s.later && s.name !== 'runs__ask' && s.approval === undefined && (status === 'waiting' || s.deferred));
  const pendingAsk = items.flatMap(unresolved).find((s) => s.name === 'runs__ask');

  return { error, errorCode, items, lastSeq, pendingApprovals, pendingAsk, plan, status };
}

/** The sequence number of the stored event before `seq`, or 0 when there is none. */
export function previousSeq(events: RawEvent[], seq: number): number {
  let before = 0;
  for (const ev of events) if (ev.id !== undefined && ev.id < seq && ev.id > before) before = ev.id;
  return before;
}

/** The sequence number of the last user message, the point a regeneration starts from. */
export function lastUserSeq(folded: Folded): number {
  let seq = 0;
  for (const item of folded.items) if (item.kind === 'user' && item.message.seq) seq = item.message.seq;
  return seq;
}

export const answersOf = (step: Step): AskAnswer[] => {
  try {
    const parsed = JSON.parse(step.result ?? '') as unknown;
    return Array.isArray(parsed) ? parsed.filter((a): a is AskAnswer => typeof a?.question === 'string' && typeof a?.answer === 'string') : [];
  } catch {
    return [];
  }
};

/** Adds new events. Streamed text goes as soon as the stored event with all of it is there. */
export function append(events: RawEvent[], fresh: RawEvent[]): RawEvent[] {
  let stored = -1;
  fresh.forEach((e, i) => { if (e.id !== undefined) stored = i; });
  if (stored < 0) return [...events, ...fresh];
  return [...events.filter((e) => e.id !== undefined), ...fresh.filter((e, i) => e.id !== undefined || i > stored)];
}

export const isSettled = (status: string) => SETTLED.has(status);

const readable = (value: string) => value.replace(/[_-]+/g, ' ').trim();

const pairLabel = (name: string) => {
  const [service, ...tool] = name.split('__');
  const rest = tool.join('__');
  return rest ? `${readable(service)} · ${readable(rest)}` : readable(service);
};

/** The readable name of a tool, without the module prefix or the raw plugin service name. */
export function toolLabel(name: string, argumentsText = ''): string {
  const [from, ...tool] = name.split('__');
  if (from === 'plugins') {
    if (tool.length === 1 && (tool[0] === 'change_with_tool' || tool[0] === 'use_tool')) {
      try {
        const parsed = JSON.parse(argumentsText) as { name?: unknown };
        if (typeof parsed?.name === 'string' && parsed.name) {
          const value = parsed.name.startsWith('plugins__') ? parsed.name.slice('plugins__'.length) : parsed.name;
          return pairLabel(value);
        }
      } catch {}
      return tool[0];
    }
    if (tool.length > 1) return pairLabel(tool.join('__'));
  }
  return tool.join('__') || from;
}

/** The first text value of a tool's JSON arguments, for a one-line summary of a step. */
export function firstTextArgument(argumentsText: string): string {
  try {
    const parsed = JSON.parse(argumentsText) as Record<string, unknown>;
    if (!parsed || typeof parsed !== 'object') return '';
    const preferred = ['query', 'text', 'content', 'title', 'path', 'command', 'url', 'name', 'question', 'pattern'];
    for (const k of preferred) if (typeof parsed[k] === 'string' && parsed[k]) return parsed[k] as string;
    for (const v of Object.values(parsed)) if (typeof v === 'string' && v) return v;
  } catch {}
  return '';
}

const RECEIPT_STYLES = new Set<ActionReceiptStyle>(['stamp', 'callout', 'ticket', 'command', 'compact']);
const RECEIPT_TONES = new Set<ActionReceiptTone>(['neutral', 'info', 'success', 'warning', 'danger']);

const isRecord = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v);

const trimmedString = (v: unknown): string | undefined => (typeof v === 'string' && v.trim() ? v.trim() : undefined);

const firstLine = (value: string): string =>
  value
    .split('\n')
    .map((line) => line.trim())
    .find(Boolean) ?? '';

const parseJsonObject = (value: string): Record<string, unknown> => {
  try {
    const parsed = JSON.parse(value) as unknown;
    return isRecord(parsed) ? parsed : {};
  } catch {
    return {};
  }
};

const receiptMeta = (v: unknown): ActionMetaField[] => {
  if (!Array.isArray(v)) return [];
  const meta: ActionMetaField[] = [];
  for (const item of v) {
    if (!isRecord(item)) continue;
    const label = text(item.label).trim();
    if (!label) continue;
    meta.push({ label, value: text(item.value) });
    if (meta.length >= 8) break;
  }
  return meta;
};

/** The message as the person wrote it, without any structured action protocol blocks. */
export function stripActionProtocol(content: string): string {
  return content
    .replace(/<action_receipt>[\s\S]*?<\/action_receipt>/g, '')
    .replace(/<([a-z0-9_]+_action)>[\s\S]*?<\/\1>/g, '')
    .trim();
}

/** A structured action receipt carried by a user message, or null for ordinary text. */
export function parseActionReceipt(content: string): ParsedActionReceipt | null {
  const promptText = stripActionProtocol(content);

  const receiptMatch = /<action_receipt>([\s\S]*?)<\/action_receipt>/.exec(content);
  if (receiptMatch) {
    const parsed = parseJsonObject(receiptMatch[1]);
    const source = isRecord(parsed.receipt) ? parsed.receipt : parsed;
    const style = typeof source.style === 'string' && RECEIPT_STYLES.has(source.style as ActionReceiptStyle) ? (source.style as ActionReceiptStyle) : 'compact';
    const tone = typeof source.tone === 'string' && RECEIPT_TONES.has(source.tone as ActionReceiptTone) ? (source.tone as ActionReceiptTone) : 'neutral';
    return {
      badge: trimmedString(source.badge),
      meta: receiptMeta(source.meta),
      promptText,
      style,
      subtitle: trimmedString(source.subtitle),
      title: trimmedString(source.title) ?? firstLine(promptText),
      tone,
    };
  }

  const legacyMatch = /<([a-z0-9_]+_action)>([\s\S]*?)<\/\1>/.exec(content);
  if (!legacyMatch) return null;

  const headlineText = content.slice(0, legacyMatch.index);
  const headline = firstLine(headlineText);
  const parsed = parseJsonObject(legacyMatch[2]);
  const action = isRecord(parsed.action) ? parsed.action : isRecord(parsed) && ('name' in parsed || 'context' in parsed) ? parsed : {};
  const rawName = typeof action.name === 'string' ? action.name : '';
  const readableName = rawName ? readable(rawName) : '';
  const meta: ActionMetaField[] = [];
  if (isRecord(action.context)) {
    for (const [label, value] of Object.entries(action.context)) {
      if (typeof value !== 'string' && typeof value !== 'number' && typeof value !== 'boolean') continue;
      meta.push({ label, value: String(value) });
      if (meta.length >= 4) break;
    }
  }
  return {
    badge: readableName && !headline.includes(readableName) ? readableName : undefined,
    meta,
    promptText,
    style: 'compact',
    title: headline || readableName,
    tone: 'neutral',
  };
}

export type ExternalToolKind = 'command' | 'file' | 'other';

export interface ExternalToolSummary {
  kind: ExternalToolKind;
  /** The command, the file paths, or the compact arguments. */
  text: string;
}

const oneLine = (value: string) => value.replace(/\s+/g, ' ').trim();

const compactValue = (value: unknown): string => {
  if (typeof value === 'string') return oneLine(value);
  if (Array.isArray(value) || (value && typeof value === 'object')) {
    try {
      return JSON.stringify(value);
    } catch {
      return '';
    }
  }
  return String(value);
};

const compactArguments = (parsed: unknown, raw: string): string => {
  if (parsed === undefined) return oneLine(raw);
  if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
    return Object.entries(parsed as Record<string, unknown>)
      .map(([key, value]) => `${key}=${compactValue(value)}`)
      .join(', ');
  }
  return compactValue(parsed);
};

const pathKeys = ['file_path', 'filePath', 'path', 'notebook_path', 'notebookPath', 'target_file', 'targetFile'];

const addPath = (paths: string[], value: unknown) => {
  if (typeof value !== 'string') return;
  const path = value.trim();
  if (path && !paths.includes(path)) paths.push(path);
};

const pathOf = (value: unknown): string => {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return '';
  const o = value as Record<string, unknown>;
  for (const key of pathKeys) if (typeof o[key] === 'string' && o[key]) return o[key] as string;
  return '';
};

/** Reads file paths out of the patch text some programs put in tool arguments. */
const addPatchPaths = (paths: string[], patch: string) => {
  let found = false;
  for (const match of patch.matchAll(/^\*\*\* (?:Add|Update|Delete) File: (.+)$/gm)) {
    addPath(paths, match[1]);
    found = true;
  }
  if (!found) {
    for (const match of patch.matchAll(/^\+\+\+ (?:b\/)?(.+)$/gm)) {
      if (match[1].trim() !== '/dev/null') {
        addPath(paths, match[1]);
        found = true;
      }
    }
  }
  return found;
};

const filePaths = (parsed: unknown): string[] => {
  const paths: string[] = [];
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return paths;
  const o = parsed as Record<string, unknown>;
  addPath(paths, pathOf(o));
  for (const key of ['edits', 'changes', 'files']) {
    const value = o[key];
    const items = Array.isArray(value) ? value : value && typeof value === 'object' ? [value] : [];
    for (const item of items) {
      if (typeof item === 'string') {
        if (/\n|\*\*\* |^diff --git /m.test(item)) addPatchPaths(paths, item);
        else addPath(paths, item);
      } else {
        const path = pathOf(item);
        if (path) addPath(paths, path);
      }
    }
    if (typeof value === 'string' && !addPatchPaths(paths, value)) addPath(paths, value);
  }
  for (const key of ['patch', 'input', 'diff']) {
    if (typeof o[key] === 'string') addPatchPaths(paths, o[key] as string);
  }
  return paths;
};

const commandOf = (parsed: unknown): string => {
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return '';
  const o = parsed as Record<string, unknown>;
  const value = o.command ?? o.cmd ?? o.argv;
  if (typeof value === 'string') return value.trim();
  if (Array.isArray(value) && value.every((v) => typeof v === 'string')) return value.join(' ');
  return '';
};

/**
 * A short readable summary of a tool call of an external coding program:
 * commands from Bash/shell, paths from file editors, and compact arguments for
 * everything else. The full arguments stay in the step's expanded view.
 */
export function externalSummary(name: string, argumentsText: string): ExternalToolSummary {
  const trimmed = argumentsText.trim();
  let parsed: unknown = {};
  let valid = true;
  if (!trimmed) {
    parsed = {};
  } else {
    try {
      parsed = JSON.parse(trimmed) as unknown;
    } catch {
      valid = false;
      parsed = undefined;
    }
  }
  const key = name.toLowerCase().replace(/[^a-z0-9]/g, '');
  if (key === 'bash' || key === 'shell' || key === 'runcommand' || key === 'execute') {
    const command = commandOf(parsed);
    if (command) return { kind: 'command', text: command };
    if (!valid && trimmed) return { kind: 'command', text: trimmed };
    return { kind: 'command', text: compactArguments(parsed, argumentsText) };
  }
  if (key === 'write' || key === 'writefile' || key === 'edit' || key === 'editfile' || key === 'multiedit' || key === 'applypatch' || key === 'createfile' || key === 'notebookedit') {
    const paths = filePaths(parsed);
    if (paths.length) return { kind: 'file', text: paths.join(', ') };
    return { kind: 'file', text: compactArguments(parsed, argumentsText) };
  }
  return { kind: 'other', text: compactArguments(parsed, argumentsText) };
}
