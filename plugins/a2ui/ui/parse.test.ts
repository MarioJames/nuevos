import { describe, expect, test } from 'bun:test';

import type { A2uiActionPayload } from '@lobehub/a2ui';
import { actionToMessage } from '@lobehub/a2ui/action';

import { parseSurfaceRecord, toBlockActionInput } from './parse';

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
