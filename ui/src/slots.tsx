// The places that modules open for each other. Who may fill them, and with
// which data, is declared in ui.json.
import { Flexbox, Icon, Tabs } from '@lobehub/ui';
import { Surface } from '@lobehub/ui/dashboard';
import { type ReactNode, Suspense, createContext, useContext, useMemo, useState } from 'react';
import { ErrorBoundary } from 'react-error-boundary';

import { send } from './api';
import { Group } from './frame';
import { find } from './i18n';
import { Me, Modules, type UiPiece } from './sdk';
import type { Slots } from './types.gen';

type Named<S extends string> = { [K in keyof Slots]: Slots[K] extends { shape: S } ? K : never }[keyof Slots];
/** The data a slot passes: `SlotProps<'chat.message.actions'>`. */
export type SlotProps<K extends keyof Slots> = Slots[K]['props'];

/** What is packaged, switched on and allowed for this slot, in order. */
function usePieces(name: keyof Slots) {
  const { permissions } = useContext(Me);
  return useContext(Modules)
    .flatMap((m) => m.slots)
    .filter((p) => p.into === name && (!p.needs || permissions[p.needs]))
    .sort((a, b) => a.order - b.order || a.module.localeCompare(b.module));
}

const BlockPluginContext = createContext<string | undefined>(undefined);

/** A piece that crashes is replaced by `fallback` and takes nothing else with it. */
const Guarded = ({ data, fallback = null, piece }: { data: object; fallback?: ReactNode; piece: UiPiece }) => (
  <ErrorBoundary fallback={fallback} onError={(e) => console.error(`${piece.module} in slot ${piece.into}`, e)}>
    <Suspense>
      <BlockPluginContext.Provider value={piece.module}>
        <piece.view {...data} />
      </BlockPluginContext.Provider>
    </Suspense>
  </ErrorBoundary>
);
const title = (p: UiPiece) => (p.title && find(p.module, p.title)) ?? p.module;

/** The names of pieces that claim to match something in `name`. */
export function useMatchNames<K extends Named<'match'>>(name: K): Set<string> {
  return new Set(usePieces(name).flatMap((p) => (p.match ? [p.match] : [])));
}

/** Shows every piece: buttons in a row, or sections with their titles. */
export function Slot<K extends Named<'actions'> | Named<'sections'>>({ data, name }: { data: SlotProps<K>; name: K }) {
  const pieces = usePieces(name);
  if (!pieces.length) return null;
  if (!pieces[0].title) return <Flexbox gap={8} horizontal wrap="wrap">{pieces.map((p, i) => <Guarded data={data} key={i} piece={p} />)}</Flexbox>;
  return pieces.map((p, i) => <Surface key={i} title={title(p)}><Guarded data={data} piece={p} /></Surface>);
}

/** Shows one panel at a time. The others are not even loaded. */
export function PanelSlot<K extends Named<'panels'>>({ data, name }: { data: SlotProps<K>; name: K }) {
  const pieces = usePieces(name);
  const [at, setAt] = useState('0');
  const open = pieces[Number(at)] ?? pieces[0];
  if (!open) return null;
  return (
    <Flexbox gap={12}>
      <Tabs activeKey={String(pieces.indexOf(open))} items={pieces.map((p, i) => ({ icon: <Icon icon={p.icon} />, key: String(i), label: title(p) }))} onChange={(k) => setAt(String(k))} />
      <Guarded data={data} key={at} piece={open} />
    </Flexbox>
  );
}

/** Shows the piece made for `match`, or `fallback`. */
export function MatchSlot<K extends Named<'match'>>({ data, fallback, match, name }: { data: SlotProps<K>; fallback: ReactNode; match: string; name: K }) {
  const piece = usePieces(name).find((p) => p.match === match);
  return piece ? <Guarded data={data} fallback={fallback} piece={piece} /> : fallback;
}

export interface BlockActionInput {
  action: string;
  callId: string;
  message?: string;
  payload?: Record<string, unknown>;
  runId: string;
}

export interface BlockActionResponse<T = Record<string, unknown>> {
  data?: T;
  error?: string;
  notice?: string;
  prompted: boolean;
  success: boolean;
}

/** Sends an interactive block action through the server's plugin proxy for the slot's plugin. */
export function useBlockAction() {
  const plugin = useContext(BlockPluginContext);
  return useMemo(
    () =>
      async (input: BlockActionInput): Promise<BlockActionResponse> => {
        if (!plugin) throw new Error('useBlockAction must be called inside a slot');
        const res = await send<BlockActionResponse>('POST', `/v1/plugins/items/${encodeURIComponent(plugin)}/block-action`, {
          action: input.action,
          call_id: input.callId,
          ...(input.message ? { message: input.message } : {}),
          payload: input.payload,
          run_id: input.runId,
        });
        if (typeof window !== 'undefined' && res?.prompted === true) {
          window.dispatchEvent(new CustomEvent('nuevos:block-action', { detail: { runId: input.runId } }));
        }
        return res;
      },
    [plugin],
  );
}

/** The folding parts below the menu of the sidebar. */
export const SidebarSlot = () => usePieces('system.sidebar').map((p, i) => <Group key={i} title={title(p)}><Guarded data={{}} piece={p} /></Group>);
