// The one way the web interface talks to the server. Types come from openapi.json.
import createClient from 'openapi-fetch';

import type { paths } from './api.gen';
import { find, text } from './i18n';

/** A failed request. `message` can be shown to people. */
export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
    /** What the server said, in English. For people who write what it refused. */
    readonly detail = '',
  ) {
    super(message);
  }
}

export const api = createClient<paths>({
  fetch: (request: Request) =>
    fetch(request).catch(() => {
      throw new ApiError(0, 'network', text('system', 'errors.network'));
    }),
});

/** Returns the answer or throws an `ApiError`. A module can word a code itself as `errors.<code>`. */
export async function call<T>(request: Promise<{ data?: T; error?: unknown; response: Response }>): Promise<T> {
  const { data, error, response } = await request;
  if (response.ok) return data as T;
  const e = (error as { error?: { code: string; message: string } } | undefined)?.error;
  const code = e?.code ?? 'internal';
  const module = new URL(response.url, location.href).pathname.split('/')[2];
  throw new ApiError(response.status, code, find(module, `errors.${code}`) ?? find('system', `errors.${code}`) ?? text('system', 'errors.internal'), e?.message);
}

/** For /v1/runs, the part that runs agents: openapi.json does not describe it. A FormData is sent as it is. */
export const send = async <T>(method: string, path: string, body?: unknown) => {
  const form = body instanceof FormData;
  const response = await fetch(path, { body: form ? body : body === undefined ? undefined : JSON.stringify(body), headers: form || body === undefined ? {} : { 'Content-Type': 'application/json' }, method }).catch(() => {
    throw new ApiError(0, 'network', text('system', 'errors.network'));
  });
  const answer = await response.json().catch(() => undefined);
  return call<T>(Promise.resolve({ data: answer, error: answer, response }));
};
export const get = <T>(path: string) => send<T>('GET', path);
