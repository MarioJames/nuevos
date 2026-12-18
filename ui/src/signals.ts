// The page's one stream of change signals (see GET /v1/system/events). A signal
// carries only the module it is about; subscribers re-read that module's data.
import { useEffect, useRef } from 'react';

const RETRY = 10_000;

type Listener = () => void;

const entries = new Set<{ fn: Listener; module: string }>();
let source: EventSource | null = null;
let retry: ReturnType<typeof setTimeout> | null = null;
let readySeen = false;

const callAll = () => {
  for (const entry of [...entries]) entry.fn();
};

const callModule = (module: string) => {
  for (const entry of [...entries]) if (entry.module === module) entry.fn();
};

const open = () => {
  if (source || retry || typeof EventSource === 'undefined') return;
  const stream = new EventSource('/v1/system/events');
  source = stream;
  stream.addEventListener('ready', () => {
    if (source !== stream) return;
    if (!readySeen) {
      readySeen = true;
      return;
    }
    callAll();
  });
  stream.addEventListener('changed', (event) => {
    if (source !== stream) return;
    let module = '';
    try {
      module = String((JSON.parse((event as MessageEvent).data) as { module?: unknown }).module ?? '');
    } catch {
      return;
    }
    if (module) callModule(module);
  });
  stream.onerror = () => {
    // A dropped stream reconnects by itself; a closed one (e.g. after a 401,
    // 403 or 5xx answer) is closed here and tried again after a pause.
    if (source !== stream || stream.readyState !== EventSource.CLOSED) return;
    source = null;
    stream.close();
    if (!entries.size) return;
    retry = setTimeout(() => {
      retry = null;
      open();
    }, RETRY);
  };
};

const stop = () => {
  if (retry) {
    clearTimeout(retry);
    retry = null;
  }
  source?.close();
  source = null;
  readySeen = false;
};

/** Listen for changes of one module. The returned function unsubscribes. */
export function subscribe(module: string, fn: Listener): () => void {
  const entry = { fn, module };
  entries.add(entry);
  open();
  return () => {
    entries.delete(entry);
    if (!entries.size) stop();
  };
}

/** Run `fn` whenever the server signals a change of `module`, also after a reconnect. */
export function useSignal(module: string, fn: Listener): void {
  const latest = useRef(fn);
  useEffect(() => {
    latest.current = fn;
  });
  useEffect(() => subscribe(module, () => latest.current()), [module]);
}
