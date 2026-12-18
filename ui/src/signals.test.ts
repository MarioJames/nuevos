import { afterEach, beforeEach, describe, expect, jest, test } from 'bun:test';

import { subscribe } from './signals';

type Handler = (event: { data: string }) => void;

class FakeEventSource {
  static readonly CLOSED = 2;
  static readonly CONNECTING = 0;
  static readonly OPEN = 1;
  static instances: FakeEventSource[] = [];

  readyState = FakeEventSource.CONNECTING;
  onerror: (() => void) | null = null;
  closed = false;
  private handlers = new Map<string, Handler[]>();

  constructor(readonly url: string) {
    FakeEventSource.instances.push(this);
  }

  addEventListener(type: string, handler: Handler) {
    const list = this.handlers.get(type) ?? [];
    list.push(handler);
    this.handlers.set(type, list);
  }

  close() {
    this.closed = true;
    this.readyState = FakeEventSource.CLOSED;
  }

  emit(type: string, data = '{}') {
    for (const handler of this.handlers.get(type) ?? []) handler({ data });
  }

  fail() {
    this.readyState = FakeEventSource.CLOSED;
    this.onerror?.();
  }
}

const latest = () => {
  const source = FakeEventSource.instances.at(-1);
  if (!source) throw new Error('no EventSource was opened');
  return source;
};

let original: unknown;
let unsubs: Array<() => void> = [];

const listen = (module: string, fn: () => void) => {
  const unsubscribe = subscribe(module, fn);
  unsubs.push(unsubscribe);
  return unsubscribe;
};

beforeEach(() => {
  FakeEventSource.instances = [];
  unsubs = [];
  original = (globalThis as { EventSource?: unknown }).EventSource;
  (globalThis as { EventSource?: unknown }).EventSource = FakeEventSource;
});

afterEach(() => {
  for (const unsubscribe of unsubs) unsubscribe();
  unsubs = [];
  jest.useRealTimers();
  const global = globalThis as { EventSource?: unknown };
  if (original === undefined) delete global.EventSource;
  else global.EventSource = original;
});

describe('signals', () => {
  test('shares one connection between subscribers', () => {
    listen('notices', () => undefined);
    listen('chat', () => undefined);
    expect(FakeEventSource.instances).toHaveLength(1);
    expect(latest().url).toBe('/v1/system/events');
  });

  test('a changed signal reaches only the matching module', () => {
    let notices = 0;
    let chat = 0;
    listen('notices', () => notices++);
    listen('chat', () => chat++);
    latest().emit('changed', JSON.stringify({ module: 'notices' }));
    expect(notices).toBe(1);
    expect(chat).toBe(0);
    latest().emit('changed', JSON.stringify({ module: 'chat' }));
    expect(notices).toBe(1);
    expect(chat).toBe(1);
  });

  test('the first ready calls nobody and a later ready calls all', () => {
    let notices = 0;
    let chat = 0;
    listen('notices', () => notices++);
    listen('chat', () => chat++);
    latest().emit('ready');
    expect(notices).toBe(0);
    expect(chat).toBe(0);
    latest().emit('ready');
    expect(notices).toBe(1);
    expect(chat).toBe(1);
  });

  test('closes when the last subscriber leaves and reopens for the next', () => {
    const leaveNotices = listen('notices', () => undefined);
    const leaveChat = listen('chat', () => undefined);
    leaveNotices();
    expect(latest().closed).toBe(false);
    leaveChat();
    expect(latest().closed).toBe(true);
    listen('notices', () => undefined);
    expect(FakeEventSource.instances).toHaveLength(2);
    expect(latest().closed).toBe(false);
  });

  test('retries after the connection is closed by the browser', () => {
    jest.useFakeTimers();
    let calls = 0;
    listen('notices', () => calls++);
    latest().emit('ready');
    latest().fail();
    expect(latest().closed).toBe(true);
    expect(FakeEventSource.instances).toHaveLength(1);
    jest.advanceTimersByTime(9_999);
    expect(FakeEventSource.instances).toHaveLength(1);
    jest.advanceTimersByTime(1);
    expect(FakeEventSource.instances).toHaveLength(2);
    latest().emit('ready');
    expect(calls).toBe(1);
    jest.useRealTimers();
  });

  test('does not retry once the last subscriber has left', () => {
    jest.useFakeTimers();
    const leave = listen('notices', () => undefined);
    latest().fail();
    leave();
    jest.advanceTimersByTime(10_000);
    expect(FakeEventSource.instances).toHaveLength(1);
    jest.useRealTimers();
  });

  test('does not open a stream without EventSource', () => {
    delete (globalThis as { EventSource?: unknown }).EventSource;
    listen('notices', () => undefined);
    expect(FakeEventSource.instances).toHaveLength(0);
  });
});
