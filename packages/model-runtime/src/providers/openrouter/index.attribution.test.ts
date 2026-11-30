// @vitest-environment node
import { describe, expect, it, vi } from 'vitest';

import { NuevosOpenRouterAI, params } from './index';

vi.mock('@nuevos/business-model-bank/model-config', () => ({
  loadModels: vi.fn().mockResolvedValue([]),
}));

const ATTRIBUTION_HEADERS = {
  'X-OpenRouter-Categories': 'personal-agent,general-chat',
  'X-OpenRouter-Title': 'Nuevos',
};

describe('NuevosOpenRouterAI app attribution', () => {
  it('declares the attribution headers', () => {
    expect(params.constructorOptions.defaultHeaders).toEqual(ATTRIBUTION_HEADERS);
  });

  it('sends the attribution headers on requests', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ data: [], object: 'list' }), {
        headers: { 'content-type': 'application/json' },
      }),
    );
    const instance = new NuevosOpenRouterAI({ apiKey: 'test', fetch: fetchMock });

    await instance['client'].models.list();

    const headers = new Headers(fetchMock.mock.calls[0][1].headers);
    for (const [name, value] of Object.entries(ATTRIBUTION_HEADERS)) {
      expect(headers.get(name)).toBe(value);
    }
  });
});
