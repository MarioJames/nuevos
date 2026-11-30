// @vitest-environment node
import { afterEach, describe, expect, it, vi } from 'vitest';

import { NuevosTypeSafeAI } from './index';

vi.mock('@nuevos/business-model-bank/model-config', () => ({
  loadModels: vi.fn().mockResolvedValue([]),
}));

describe('NuevosTypeSafeAI', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('calls the official System One endpoint with Jev 1.14', async () => {
    const runtime = new NuevosTypeSafeAI({ apiKey: 'test-key' });
    const post = vi.spyOn(runtime['runtime']['client'], 'post').mockResolvedValue({
      answers: { approve_refund: { noul: 0.97, type: 'noul' } },
      model: 'jev-1.14.0',
      usage: { input_tokens: 335, output_tokens: 21 },
    } as never);

    const result = await runtime.decide!(
      {
        model: 'jev-1.14.0',
        questions: {
          approve_refund: {
            instructions: 'Should this refund be approved?',
            type: 'boolean',
          },
        },
        state: { amount: 125, reason: 'duplicate charge' },
      },
      { user: 'internal-probe' },
    );

    expect(runtime.baseURL).toBe('https://api.typesafe.ai/v1');
    expect(post).toHaveBeenCalledWith(
      '/systemone',
      expect.objectContaining({
        body: {
          model: 'jev-1.14.0',
          questions: {
            approve_refund: {
              instructions: 'Should this refund be approved?',
              type: 'noul',
            },
          },
          state: { amount: 125, reason: 'duplicate charge' },
        },
        maxRetries: 0,
      }),
    );
    expect(result).toMatchObject({
      answers: { approve_refund: { probability: 0.97, type: 'boolean' } },
      model: 'jev-1.14.0',
      usage: {
        inputTextTokens: 335,
        outputTextTokens: 21,
        totalTokens: 356,
      },
    });
  });

  it('does not expose unsupported OpenAI-compatible capabilities', () => {
    const runtime = new NuevosTypeSafeAI({ apiKey: 'test-key' });

    expect(runtime).not.toHaveProperty('chat');
    expect(runtime).not.toHaveProperty('embeddings');
    expect(runtime).not.toHaveProperty('generateObject');
    expect(runtime).not.toHaveProperty('models');
  });
});
