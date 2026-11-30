import { describe, expect, it, vi } from 'vitest';

import { NuevosTypeSafeAI } from './providers/typesafe';
import { providerRuntimeMap } from './runtimeMap';

vi.mock('./providers/nuevos', () => ({
  NuevosAI: class NuevosAI {},
}));

describe('providerRuntimeMap', () => {
  it('routes the TypeSafe provider through its decision runtime', () => {
    expect(providerRuntimeMap.typesafe).toBe(NuevosTypeSafeAI);
  });
});
