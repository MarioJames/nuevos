import { ApiError, get, send } from '@nuevos/ui';
import useSWR, { mutate } from 'swr';

export interface Agent {
  color: string;
  description: string;
  id: string;
  instructions?: string;
  model?: string;
  name: string;
  plugin?: string;
  questions?: string[];
  toolsets?: string[];
  external?: {
    auth: string;
    device: string;
    dir: string;
    model?: string;
    program: string;
  };
}

export interface FileRef {
  id: string;
  name: string;
  size: number;
  type: string;
}

export interface Version {
  created_at: string;
  run_id: string;
}

export interface Conversation {
  active_at: string;
  agent: string;
  created_at: string;
  id: string;
  pinned: boolean;
  run_id: string;
  status: string;
  title: string;
  versions?: Version[];
}

export interface List<T> {
  items: T[];
  total: number;
}

export interface ModelOption {
  images: boolean;
  name: string;
  protocol?: string;
}

export interface ProgramOption {
  asks?: boolean;
  auth?: string[];
  name: string;
  protocols?: string[];
  title: string;
}

export interface RunOptions {
  models: ModelOption[];
  programs?: ProgramOption[];
  toolsets: string[];
}

export const conversationsPath = (query: { agent?: string; page?: number; search?: string; size?: number }) => {
  const p = new URLSearchParams();
  if (query.agent) p.set('agent', query.agent);
  if (query.search) p.set('search', query.search);
  p.set('page', String(query.page ?? 1));
  p.set('size', String(query.size ?? 20));
  return `/v1/chat/conversations?${p.toString()}`;
};

export const listConversations = (query: { agent?: string; page?: number; search?: string; size?: number }) =>
  get<List<Conversation>>(conversationsPath(query));

export const listAgents = () => get<List<Agent>>('/v1/agents/items?size=200');

export const getConversation = (id: string) => get<Conversation>(`/v1/chat/conversations/${id}`);

/** How the shown version was started. */
export interface RunView {
  approve?: string;
  model: string;
  status: string;
}

export const getRun = (id: string) => get<RunView>(`/v1/runs/${id}`);

export const getRunOptions = () => get<RunOptions>('/v1/runs/options');

/** One agent. Its conversations outlive it, `gone` says that it was deleted. */
export const useAgent = (id?: string) => {
  const { data, error } = useSWR(id ? ['chat/agent', id] : null, () => get<Agent>(`/v1/agents/items/${id}`), { shouldRetryOnError: false });
  return { agent: data, gone: error instanceof ApiError && error.status === 404 };
};

/** The built-in agent has no name of its own; the caller passes its text. */
export const agentName = (agent: Agent, fallback: string) => (agent.id === 'default' ? fallback : agent.name || fallback);

/** The name of a coding program as people know it, from the run options. Falls back to the raw name. */
export const programName = (program?: string, programs?: ProgramOption[]) =>
  programs?.find((p) => p.name === program)?.title ?? program ?? '';

/** Whether "ask before changes" applies: the assistant can use plugins or runs a program on a computer. */
export const agentChanges = (agent: Agent | undefined, toolsets: string[] | undefined) =>
  !!agent &&
  (Boolean(agent.external) ||
    Boolean(agent.toolsets?.includes('plugins')) ||
    ((agent.id === 'default' || Boolean(agent.plugin) || agent.id.includes(':')) && Boolean(toolsets?.includes('plugins'))));

export const agentLetter = (agent: Agent, fallback: string) => agentName(agent, fallback).slice(0, 1) || fallback.slice(0, 1);

/** After a change the sidebars and lists show the new state. */
export const refreshChats = () =>
  void mutate((key) => Array.isArray(key) && typeof key[0] === 'string' && key[0].startsWith('chat/'));

export const postRunInput = (runId: string, body: unknown) => send<unknown>('POST', `/v1/runs/${runId}/input`, body);

export interface NewVersion {
  after: number;
  approve?: string;
  effort?: string;
  files?: string[];
  message?: string;
  model?: string;
}

/** Pins a conversation to the top of the lists, or unpins it. */
export const setPinned = (id: string, pinned: boolean) => send<Conversation>('PATCH', `/v1/chat/conversations/${id}`, { pinned });

export const createVersion = (id: string, body: NewVersion) => send<Conversation>('POST', `/v1/chat/conversations/${id}/versions`, body);
