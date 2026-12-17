// Reads the event stream of a run with fetch. EventSource cannot send the
// Last-Event-ID header and retries on its own schedule, so this does both:
// reconnect with the last stored id and wait up to 10 s between tries.

import type { RawEvent } from './events';

const SETTLED = new Set(['cancelled', 'completed', 'failed']);
const MAX_PAUSE = 10_000;

const parseBlock = (block: string): { data: string; event: string; id?: number } | undefined => {
  let event = '';
  let id: number | undefined;
  const data: string[] = [];
  for (const line of block.split('\n')) {
    if (!line || line.startsWith(':')) continue;
    const colon = line.indexOf(':');
    const field = colon < 0 ? line : line.slice(0, colon);
    const value = colon < 0 ? '' : line.slice(colon + 1).replace(/^ /, '');
    if (field === 'event') event = value;
    else if (field === 'id') id = Number(value);
    else if (field === 'data') data.push(value);
  }
  if (!event && !data.length) return undefined;
  return { data: data.join('\n'), event, id: Number.isFinite(id) ? id : undefined };
};

/** Follows a run from the event after `after` until it is settled and the server ends the stream. */
export async function followRun(runId: string, after: number, onEvent: (event: RawEvent) => void, signal: AbortSignal): Promise<void> {
  let lastId = after;
  let pause = 500;
  // The log of a long conversation holds many settled states. Only the last one counts.
  let settled = false;
  while (!signal.aborted) {
    try {
      const response = await fetch(`/v1/runs/${runId}/events`, { headers: lastId ? { 'Last-Event-ID': String(lastId) } : {}, signal });
      if (!response.ok || !response.body) throw new Error(String(response.status));
      pause = 500;
      const reader = response.body.pipeThrough(new TextDecoderStream()).getReader();
      let buffer = '';
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        buffer += value;
        for (let at = buffer.indexOf('\n\n'); at >= 0; at = buffer.indexOf('\n\n')) {
          const parsed = parseBlock(buffer.slice(0, at));
          buffer = buffer.slice(at + 2);
          if (!parsed || (parsed.id !== undefined && parsed.id <= lastId)) continue;
          const data = JSON.parse(parsed.data || '{}') as Record<string, unknown>;
          if (parsed.id !== undefined) lastId = parsed.id;
          if (parsed.event === 'status') settled = SETTLED.has(String(data.status));
          onEvent({ data, id: parsed.id, type: parsed.event });
        }
      }
      if (settled) return;
      // Nothing came: either the run was settled before, or the server is restarting.
      const view = (await (await fetch(`/v1/runs/${runId}`, { signal })).json()) as { status?: string };
      if (view.status && SETTLED.has(view.status)) return;
    } catch {
      if (signal.aborted) return;
    }
    await new Promise((r) => setTimeout(r, pause));
    pause = Math.min(pause * 2, MAX_PAUSE);
  }
}
