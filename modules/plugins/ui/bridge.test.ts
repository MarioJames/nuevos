import { expect, test } from 'bun:test';

import { Bridge, type Context } from './bridge';

const context: Context = { app: 'expense', language: 'zh-CN', path: '/', permissions: {}, user: 'u_1', workspace: 'w_1' };

/** What the app receives after it sent one message. The first message is always the context. */
function ask(message: object, answer: (url: string, init: RequestInit) => Response | Promise<Response>) {
  const { port1, port2 } = new MessageChannel();
  const calls: { init: RequestInit; url: string }[] = [];
  const bridge = new Bridge(port1, context, {
    fetch: (async (url: string, init: RequestInit) => (calls.push({ init, url }), answer(url, init))) as unknown as typeof fetch,
    onPath: () => {},
    onToast: () => {},
    origin: 'https://nuevos.example.com',
  });
  return new Promise<{ calls: typeof calls; got: any }>((resolve) => {
    port2.onmessage = ({ data }) => {
      if (data.type === 'context') return void port2.postMessage(message);
      bridge.close();
      port2.close();
      resolve({ calls, got: data });
    };
  });
}

test('an app gets the plugin token of the person, asked for as the person', async () => {
  const { calls, got } = await ask({ id: 7, type: 'token' }, () => Response.json({ expires_at: '2026-12-18T00:05:00Z', token: 'a.b.c' }));
  expect(got).toEqual({ expires_at: '2026-12-18T00:05:00Z', id: 7, token: 'a.b.c', type: 'token' });
  expect(calls).toHaveLength(1);
  expect(calls[0].url).toBe('https://nuevos.example.com/v1/plugins/tokens');
  expect(calls[0].init.method).toBe('POST');
  expect(JSON.parse(calls[0].init.body as string)).toEqual({ plugin: 'expense' });
  // With this header the request would count as one of the app, which may not use /v1/plugins.
  expect(new Headers(calls[0].init.headers).has('X-Nuevos-App')).toBe(false);
});

test('an app learns why it gets no token', async () => {
  const refused = await ask({ id: 1, type: 'token' }, () => Response.json({ error: { code: 'tokens_off', message: 'plugin tokens are off: set platform.url' } }, { status: 409 }));
  expect(refused.got).toEqual({ id: 1, refused: 'plugin tokens are off: set platform.url', type: 'failed' });
  const down = await ask({ id: 2, type: 'token' }, () => Promise.reject(new Error('offline')));
  expect(down.got).toEqual({ id: 2, refused: 'the service cannot be reached', type: 'failed' });
});
