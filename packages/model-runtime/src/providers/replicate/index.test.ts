// @vitest-environment node
import { describe, expect, it, vi } from 'vitest';

import { NuevosReplicateAI } from './index';

const { mockSsrfSafeFetch } = vi.hoisted(() => ({ mockSsrfSafeFetch: vi.fn() }));
vi.mock('@nuevos/ssrf-safe-fetch', () => ({ ssrfSafeFetch: mockSsrfSafeFetch }));

describe('NuevosReplicateAI createImage', () => {
  it('releases the unread body when a local reference image fails to download', async () => {
    const cancel = vi.fn();
    mockSsrfSafeFetch.mockResolvedValue(
      new Response(new ReadableStream({ cancel, pull: () => new Promise(() => {}) }), {
        status: 502,
      }),
    );
    const runtime = new NuevosReplicateAI({ apiKey: 'test-key' });

    await expect(
      runtime.createImage({
        model: 'black-forest-labs/flux-kontext-pro',
        params: { imageUrl: 'http://127.0.0.1:3010/f/image.png', prompt: 'a cat' },
      } as any),
    ).rejects.toThrow();

    expect(mockSsrfSafeFetch).toHaveBeenCalledWith('http://127.0.0.1:3010/f/image.png');
    expect(cancel).toHaveBeenCalled();
  });
});
