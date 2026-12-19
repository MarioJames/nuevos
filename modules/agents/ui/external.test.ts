import { describe, expect, test } from 'bun:test';

import { modelsForProgram } from './external';

const models = [
  { name: 'claude', protocol: 'anthropic' },
  { name: 'gpt', protocol: 'responses' },
  { name: 'chat', protocol: 'openai-chat' },
  { name: 'quiet' },
];

const names = (protocols?: string[]) => modelsForProgram(models, protocols).map((m) => m.name);

describe('modelsForProgram', () => {
  test('a program gets the models it can speak to', () => {
    expect(names(['anthropic'])).toEqual(['claude', 'quiet']);
    expect(names(['responses'])).toEqual(['gpt', 'quiet']);
    expect(names(['anthropic', 'chat', 'responses'])).toEqual(['claude', 'gpt', 'chat', 'quiet']);
  });

  test('a program entry works too', () => {
    expect(modelsForProgram(models, { protocols: ['anthropic'] }).map((m) => m.name)).toEqual(['claude', 'quiet']);
  });

  test('a program without protocols gets no models', () => {
    expect(names([])).toEqual([]);
    expect(modelsForProgram(models, { protocols: [] })).toEqual([]);
  });

  test('without protocols from the server every model stays', () => {
    expect(names()).toEqual(['claude', 'gpt', 'chat', 'quiet']);
    expect(modelsForProgram(models, {})).toHaveLength(4);
    expect(modelsForProgram(models, undefined)).toHaveLength(4);
  });

  test('a model without a protocol stays, since the server may be older', () => {
    expect(names(['responses'])).toContain('quiet');
  });

  test('both ways of naming a protocol count', () => {
    expect(modelsForProgram([{ name: 'a', protocol: 'openai-responses' }], ['responses'])).toHaveLength(1);
    expect(modelsForProgram([{ name: 'a', protocol: 'openai-chat' }], ['anthropic'])).toHaveLength(0);
  });
});
