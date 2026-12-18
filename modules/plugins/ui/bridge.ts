// The only connection between an app and the interface. The app runs in a frame
// without an origin: it has no cookies, no storage of ours and no way to our API.
// It asks through a MessagePort, and nothing that arrives there is trusted. What
// the app may do is decided at the server, by the header set below.

export interface Context {
  app: string;
  language: string;
  /** Where in the app the person is, such as "/orders/1?tab=notes". */
  path: string;
  permissions: Record<string, string>;
  user: string;
  workspace: string;
}

interface Options {
  fetch?: typeof fetch;
  onPath: (path: string, replace: boolean) => void;
  onToast: (kind: 'error' | 'success', text: string) => void;
  origin: string;
}

const METHODS = ['GET', 'POST', 'PUT', 'PATCH', 'DELETE'];

/** The address of an API call, or nothing when it is not one. */
export function target(path: unknown, origin: string) {
  if (typeof path !== 'string' || !path.startsWith('/') || !URL.canParse(path, origin)) return;
  const url = new URL(path, origin); // resolves "..", "//other.example" and "/\other.example"
  return url.origin === origin && url.pathname.startsWith('/v1/') ? url.href : undefined;
}

/** A path inside the app. It cannot lead out of it. */
export function inside(path: unknown) {
  if (typeof path !== 'string' || path.length > 2000) return;
  const url = `https://app.invalid/${path.replace(/^\/+/, '')}`;
  if (!URL.canParse(url)) return;
  const { pathname, search } = new URL(url);
  return pathname + search;
}

export class Bridge {
  private readonly running = new Map<unknown, AbortController>();

  constructor(
    private readonly port: MessagePort,
    private context: Context,
    private readonly options: Options,
  ) {
    port.onmessage = (e: MessageEvent) => void this.take(e.data);
    port.postMessage({ context, type: 'context' });
  }

  update(context: Context) {
    if (JSON.stringify(context) === JSON.stringify(this.context)) return;
    this.context = context;
    this.port.postMessage({ context, type: 'context' });
  }

  close() {
    this.port.onmessage = null;
    this.port.close();
    for (const r of this.running.values()) r.abort();
    this.running.clear();
  }

  private async take(m: any) {
    switch (m?.type) {
      case 'abort': {
        this.running.get(m.id)?.abort();
        return;
      }
      case 'path': {
        const path = inside(m.path);
        if (path) this.options.onPath(path, m.replace === true);
        return;
      }
      case 'toast': {
        if (typeof m.text === 'string' && m.text) this.options.onToast(m.kind === 'error' ? 'error' : 'success', m.text.slice(0, 200));
        return;
      }
      case 'token': {
        if (typeof m.id === 'number') await this.token(m.id);
        return;
      }
      case 'fetch': {
        if (typeof m.id === 'number' && !this.running.has(m.id)) await this.send(m);
      }
    }
  }

  /** The app asks who the person is, to tell its own backend. */
  private async token(id: number) {
    const say = (what: object) => this.port.postMessage({ id, ...what });
    try {
      // As the person and not as the app: an app may not call /v1/plugins itself.
      const response = await (this.options.fetch ?? fetch)(`${this.options.origin}/v1/plugins/tokens`, {
        body: JSON.stringify({ plugin: this.context.app }),
        headers: { 'Content-Type': 'application/json' },
        method: 'POST',
      });
      const answer = await response.json();
      if (response.ok) say({ expires_at: answer.expires_at, token: answer.token, type: 'token' });
      else say({ refused: typeof answer?.error?.message === 'string' ? answer.error.message : 'no token', type: 'failed' });
    } catch {
      say({ refused: 'the service cannot be reached', type: 'failed' });
    }
  }

  private async send({ body, contentType, id, method = 'GET', path }: any) {
    const say = (what: object) => this.port.postMessage({ id, ...what });
    const url = target(path, this.options.origin);
    if (!url || !METHODS.includes(method)) return say({ refused: 'an app can only call paths below /v1/', type: 'failed' });
    const stop = new AbortController();
    this.running.set(id, stop);
    try {
      const response = await (this.options.fetch ?? fetch)(url, {
        body: typeof body === 'string' || body instanceof ArrayBuffer || body instanceof Blob ? body : undefined,
        headers: { 'X-Nuevos-App': this.context.app, ...(typeof contentType === 'string' && { 'Content-Type': contentType }) },
        method,
        redirect: 'error',
        signal: stop.signal,
      });
      say({ contentType: response.headers.get('Content-Type') ?? '', status: response.status, type: 'response' });
      // Piece by piece, so that an app can show an answer while it is written.
      for (const reader = response.body?.getReader(); reader;) {
        const { done, value } = await reader.read();
        if (done) break;
        say({ chunk: value, type: 'chunk' });
      }
      say({ type: 'end' });
    } catch {
      if (!stop.signal.aborted) say({ refused: 'the service cannot be reached', type: 'failed' });
    } finally {
      this.running.delete(id);
    }
  }
}
