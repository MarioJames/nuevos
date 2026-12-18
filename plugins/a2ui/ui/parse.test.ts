import { describe, expect, test } from 'bun:test';

import type { A2uiActionPayload } from '@lobehub/a2ui';
import { actionToMessage } from '@lobehub/a2ui/action';

import { extractInitialDataModel, mergeDataModelPatch, parseSurfaceRecord, toBlockActionInput } from './parse';

const surface = (overrides: Record<string, unknown> = {}) => ({
  catalogId: 'https://lobehub.com/a2ui/catalog/v1',
  fallback: 'Weekly active users',
  operations: [{ beginRendering: { surfaceId: 'card-1' } }],
  surfaceId: 'card-1',
  title: 'Weekly trend',
  version: '1.0',
  ...overrides,
});

const result = (value: unknown) => JSON.stringify({ surface: value });

describe('parseSurfaceRecord', () => {
  test('reads the surface of a successful tool result', () => {
    const record = parseSurfaceRecord(result(surface({ presentation: 'inline' })));
    expect(record?.surfaceId).toBe('card-1');
    expect(record?.catalogId).toBe('https://lobehub.com/a2ui/catalog/v1');
    expect(record?.version).toBe('1.0');
    expect(record?.title).toBe('Weekly trend');
    expect(record?.presentation).toBe('inline');
    expect(record?.operations).toHaveLength(1);
  });

  test('a failed tool result has no surface', () => {
    expect(parseSurfaceRecord('Error: the card could not be drawn')).toBeUndefined();
  });

  test('malformed JSON has no surface', () => {
    expect(parseSurfaceRecord('{"surface":')).toBeUndefined();
    expect(parseSurfaceRecord('not json at all')).toBeUndefined();
  });

  test('a surface without operations has no surface', () => {
    expect(parseSurfaceRecord(result(surface({ operations: undefined })))).toBeUndefined();
    expect(parseSurfaceRecord(result(surface({ operations: [] })))).toBeUndefined();
  });

  test('a result without a surface object has no surface', () => {
    expect(parseSurfaceRecord('null')).toBeUndefined();
    expect(parseSurfaceRecord(JSON.stringify({}))).toBeUndefined();
    expect(parseSurfaceRecord(JSON.stringify({ surface: 'Weekly trend' }))).toBeUndefined();
  });

  test('a surface with wrongly typed fields has no surface', () => {
    expect(parseSurfaceRecord(result(surface({ surfaceId: 1 })))).toBeUndefined();
    expect(parseSurfaceRecord(result(surface({ catalogId: null })))).toBeUndefined();
    expect(parseSurfaceRecord(result(surface({ version: {} })))).toBeUndefined();
    expect(parseSurfaceRecord(result(surface({ fallback: false })))).toBeUndefined();
  });
});

describe('toBlockActionInput', () => {
  const record = parseSurfaceRecord(result(surface()))!;
  const action: A2uiActionPayload = {
    context: { choice: 'second' },
    name: 'choose',
    sourceComponentId: 'root.choice',
    surfaceId: 'card-1',
    timestamp: '2026-01-02T03:04:05.000Z',
    userMessage: 'I chose the second one',
  };

  test('wraps the action as the input of useBlockAction', () => {
    expect(toBlockActionInput(action, record, 'run-1', 'call-1')).toEqual({
      action: 'choose',
      callId: 'call-1',
      message: actionToMessage(action, record),
      payload: {
        context: { choice: 'second' },
        sourceComponentId: 'root.choice',
        surfaceId: 'card-1',
      },
      runId: 'run-1',
    });
  });

  test('the message names the card and what the person chose', () => {
    const { message } = toBlockActionInput(action, record, 'run-1', 'call-1');
    expect(message).toContain('「Weekly trend」');
    expect(message).toContain('I chose the second one');
    expect(message).toContain('<a2ui_action>');
  });
});

const recordWithOps = (operations: unknown[]) => parseSurfaceRecord(result(surface({ operations })))!;

const updateDataModel = (payload: Record<string, unknown>) => ({
  updateDataModel: { surfaceId: 'card-1', ...payload },
  version: '1.0',
});

describe('extractInitialDataModel', () => {
  test('a card without updateDataModel starts empty', () => {
    expect(extractInitialDataModel(recordWithOps([{ version: '1.0', createSurface: { surfaceId: 'card-1' } }]))).toEqual({});
  });

  test('a root value without a path is the initial model', () => {
    const record = recordWithOps([updateDataModel({ value: { a: 1, b: { c: 2 } } })]);
    expect(extractInitialDataModel(record)).toEqual({ a: 1, b: { c: 2 } });
  });

  test('an explicit root path behaves like a missing path', () => {
    const record = recordWithOps([updateDataModel({ path: '/', value: { a: 1 } })]);
    expect(extractInitialDataModel(record)).toEqual({ a: 1 });
  });

  test('a /key path sets that key without wiping sibling keys', () => {
    const record = recordWithOps([
      updateDataModel({ value: { a: 1, b: 2 } }),
      updateDataModel({ path: '/b', value: 3 }),
      updateDataModel({ path: '/c', value: 'new' }),
    ]);
    expect(extractInitialDataModel(record)).toEqual({ a: 1, b: 3, c: 'new' });
  });

  test('a /key object value sets that subtree', () => {
    const record = recordWithOps([
      updateDataModel({ value: { a: { x: 1 }, keep: true } }),
      updateDataModel({ path: '/a', value: { y: 2 } }),
    ]);
    expect(extractInitialDataModel(record)).toEqual({ a: { y: 2 }, keep: true });
  });

  test('a later root replaces the earlier model', () => {
    const record = recordWithOps([
      updateDataModel({ value: { a: 1, stale: true } }),
      updateDataModel({ path: '/', value: { b: 2 } }),
    ]);
    expect(extractInitialDataModel(record)).toEqual({ b: 2 });
  });

  test('nested paths create intermediate objects', () => {
    const record = recordWithOps([
      updateDataModel({ value: { user: { name: 'Ada' } } }),
      updateDataModel({ path: '/user/role', value: 'admin' }),
      updateDataModel({ path: '/settings/theme', value: 'dark' }),
    ]);
    expect(extractInitialDataModel(record)).toEqual({
      settings: { theme: 'dark' },
      user: { name: 'Ada', role: 'admin' },
    });
  });

  test('other operations and malformed updates are ignored', () => {
    const record = recordWithOps([
      { version: '1.0', createSurface: { surfaceId: 'card-1' } },
      { updateDataModel: 'not-an-object', version: '1.0' },
      updateDataModel({ path: 'relative', value: { skipped: true } }),
      updateDataModel({ path: '/', value: 'not-an-object' }),
      updateDataModel({ value: { a: 1 } }),
    ]);
    expect(extractInitialDataModel(record)).toEqual({ a: 1 });
  });

  test('the extracted model is a copy, not the operation value', () => {
    const value = { nested: { x: 1 } };
    const record = recordWithOps([updateDataModel({ value })]);
    const model = extractInitialDataModel(record);
    (model.nested as Record<string, unknown>).x = 99;
    expect(value.nested.x).toBe(1);
  });
});

describe('mergeDataModelPatch', () => {
  test('merges plain objects recursively and keeps unpatched keys', () => {
    const base = { a: 1, nested: { x: 1, y: 2 }, list: [1, 2] };
    const patch = { b: 2, nested: { y: 20, z: 30 } };
    expect(mergeDataModelPatch(base, patch)).toEqual({
      a: 1,
      b: 2,
      list: [1, 2],
      nested: { x: 1, y: 20, z: 30 },
    });
  });

  test('patch scalars, arrays, and null replace the base value', () => {
    expect(
      mergeDataModelPatch({ a: { x: 1 }, b: [1], c: 'keep-type' }, { a: 'flat', b: [2, 3], c: null }),
    ).toEqual({ a: 'flat', b: [2, 3], c: null });
  });

  test('an object patch replaces a scalar base and vice versa', () => {
    expect(mergeDataModelPatch({ a: 1 }, { a: { x: 1 } })).toEqual({ a: { x: 1 } });
    expect(mergeDataModelPatch({ a: { x: 1 } }, { a: 1 })).toEqual({ a: 1 });
  });

  test('neither input is mutated and nested values are copied', () => {
    const base = { nested: { x: 1 }, list: [{ id: 1 }] };
    const patch = { nested: { y: 2 } };
    const merged = mergeDataModelPatch(base, patch);
    expect(base).toEqual({ nested: { x: 1 }, list: [{ id: 1 }] });
    expect(patch).toEqual({ nested: { y: 2 } });
    (merged.nested as Record<string, unknown>).x = 99;
    (merged.list as { id: number }[])[0].id = 99;
    expect(base.nested.x).toBe(1);
    expect(base.list[0].id).toBe(1);
  });

  test('an empty patch returns an equal copy', () => {
    const base = { a: { x: 1 } };
    const merged = mergeDataModelPatch(base, {});
    expect(merged).toEqual(base);
    expect(merged).not.toBe(base);
    expect(merged.a).not.toBe(base.a);
  });
});
