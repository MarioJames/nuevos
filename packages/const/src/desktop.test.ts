import { describe, expect, it } from 'vitest';

import { isDesktopOidcClient } from './desktop';

describe('isDesktopOidcClient', () => {
  it('recognises both Nuevos Desktop and Lobot', () => {
    expect(isDesktopOidcClient('nuevos-desktop')).toBe(true);
    expect(isDesktopOidcClient('lobot-desktop')).toBe(true);
  });

  it('rejects other clients and missing ids', () => {
    expect(isDesktopOidcClient('nuevos-mobile')).toBe(false);
    expect(isDesktopOidcClient('nuevos-cli')).toBe(false);
    expect(isDesktopOidcClient(undefined)).toBe(false);
    expect(isDesktopOidcClient('')).toBe(false);
  });
});
