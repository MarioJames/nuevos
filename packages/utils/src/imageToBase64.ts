import { Buffer } from 'buffer.js';

import { resolveMimeTypeFromBytes } from './imageMimeType';
import { readBlobWithLimit } from './readBlobWithLimit';

export { readBlobWithLimit } from './readBlobWithLimit';

export interface ImageUrlToBase64Options {
  /** Abort the download once the response exceeds this many bytes. */
  maxBytes?: number;
}

/**
 * Convert image URL to base64
 * Uses SSRF-safe fetch on server-side to prevent SSRF attacks
 */
export const imageUrlToBase64 = async (
  imageUrl: string,
  options: ImageUrlToBase64Options = {},
): Promise<{ base64: string; mimeType: string }> => {
  try {
    const isServer = typeof window === 'undefined';

    // Use SSRF-safe fetch on server-side to prevent SSRF attacks
    const res = isServer
      ? await import('@nuevos/ssrf-safe-fetch').then((m) => m.ssrfSafeFetch(imageUrl))
      : await fetch(imageUrl);

    const blob = options.maxBytes
      ? await readBlobWithLimit(res, options.maxBytes)
      : await res.blob();
    const arrayBuffer = await blob.arrayBuffer();
    const mimeType = await resolveMimeTypeFromBytes(blob.type, arrayBuffer);

    // Client-side uses btoa, server-side uses Buffer
    const base64 = isServer
      ? Buffer.from(arrayBuffer).toString('base64')
      : btoa(
          new Uint8Array(arrayBuffer).reduce((data, byte) => data + String.fromCharCode(byte), ''),
        );

    return { base64, mimeType };
  } catch (error) {
    console.error('Error converting image to base64:', error);
    throw error;
  }
};
