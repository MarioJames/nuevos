import { describe, expect, test } from 'bun:test';

import { modelsForProgram } from './external';

const models = [
  { name: 'claude', protocol: 'anthropic' },
  { name: 'gpt', protocol: 'responses' },
  { name: 'chat', protocol: 'openai-chat' },
  { name: 'quiet' },
];

const names = (program: string) => modelsForProgram(models, program).map((m) => m.name);

describe('modelsForProgram', () => {
  test('each program gets the models it can speak to', () => {
    expect(names('claude-code')).toEqual(['claude', 'quiet']);
    expect(names('codex')).toEqual(['gpt', 'quiet']);
    expect(names('opencode')).toEqual(['claude', 'gpt', 'chat', 'quiet']);
    expect(names('antigravity')).toEqual(['claude', 'gpt', 'chat', 'quiet']);
  });

  test('a model without a protocol stays, since the server may be older', () => {
    expect(names('codex')).toContain('quiet');
  });

  test('both ways of naming a protocol count', () => {
    expect(modelsForProgram([{ name: 'a', protocol: 'openai-responses' }], 'codex')).toHaveLength(1);
    expect(modelsForProgram([{ name: 'a', protocol: 'openai-chat' }], 'claude-code')).toHaveLength(0);
  });
});
