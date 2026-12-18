// What an app uses to talk to nuevos. Load it with <script src="https://your-nuevos/nuevos-app.js">
// or copy it into the app. It has no dependencies.
//
//   const app = await nuevos.connect();
//   app.context                         { app, language, path, permissions, user, workspace }
//   await app.fetch('/v1/knowledge/files')   like fetch, with the rights that the app was given
//   app.navigate('/orders/1')           changes the address, so that it can be shared
//   app.toast('Saved')                  app.toast('Not saved', 'error')
//   app.onChange((context) => {})       the language or the address changed
//   const { token } = await app.token() says who the person is, for the backend of the app: a
//                                       plugin token that lives five minutes (see docs/plugins.md)
globalThis.nuevos = {
  connect() {
    return (this.connected ??= new Promise((resolve, reject) => {
      if (parent === window) return reject(new Error('this page is not open in nuevos'));
      addEventListener('message', function first({ data, ports, source }) {
        if (source !== parent || data !== 'nuevos:connect' || !ports[0]) return;
        removeEventListener('message', first);
        open(ports[0], resolve);
      });
      parent.postMessage('nuevos:hello', '*');
    }));
  },
};

function open(port, ready) {
  const waiting = new Map();
  const listeners = new Set();
  let last = 0;
  const app = {
    context: undefined,
    async fetch(path, { body, headers, method = 'GET', signal } = {}) {
      signal?.throwIfAborted();
      const id = ++last;
      const response = new Promise((resolve, reject) => waiting.set(id, { reject, resolve }));
      const abort = () => {
        port.postMessage({ id, type: 'abort' });
        const w = waiting.get(id);
        waiting.delete(id);
        w?.reject(signal.reason);
        w?.stream?.error(signal.reason);
      };
      signal?.addEventListener('abort', abort, { once: true });
      port.postMessage({ body, contentType: new Headers(headers).get('Content-Type') ?? undefined, id, method: method.toUpperCase(), path, type: 'fetch' });
      return response;
    },
    navigate: (path, { replace = false } = {}) => port.postMessage({ path, replace, type: 'path' }),
    onChange(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    toast: (text, kind = 'success') => port.postMessage({ kind, text: String(text), type: 'toast' }),
    token() {
      const id = ++last;
      const answer = new Promise((resolve, reject) => waiting.set(id, { reject, resolve }));
      port.postMessage({ id, type: 'token' });
      return answer;
    },
  };
  port.onmessage = ({ data: m }) => {
    if (m.type === 'context') {
      const first = !app.context;
      app.context = m.context;
      if (first) ready(app);
      else for (const l of listeners) l(m.context);
      return;
    }
    const w = waiting.get(m.id);
    if (!w) return;
    if (m.type === 'token') {
      waiting.delete(m.id);
      return void w.resolve({ expires_at: m.expires_at, token: m.token });
    }
    if (m.type === 'response') {
      const empty = [204, 205, 304].includes(m.status);
      const body = empty ? null : new ReadableStream({ cancel: () => (waiting.delete(m.id), port.postMessage({ id: m.id, type: 'abort' })), start: (c) => void (w.stream = c) });
      w.resolve(new Response(body, { headers: { 'Content-Type': m.contentType }, status: m.status }));
    } else if (m.type === 'chunk') w.stream?.enqueue(m.chunk);
    else {
      waiting.delete(m.id);
      if (m.type === 'end') return void w.stream?.close();
      const error = new TypeError(m.refused);
      w.reject(error);
      w.stream?.error(error);
    }
  };
}
