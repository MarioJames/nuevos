import { describe, expect, it } from 'vitest';

import { NuevosDoubaoSpeechAI } from '../../providers/doubaospeech';
import { NuevosElevenLabsAI } from '../../providers/elevenlabs';
import { NuevosFishAudioAI } from '../../providers/fishaudio';
import { NuevosTypeSafeAI } from '../../providers/typesafe';
import { baseRuntimeMap } from './baseRuntimeMap';

describe('baseRuntimeMap', () => {
  it('routes the typesafe api type through the TypeSafe runtime', () => {
    expect(baseRuntimeMap.typesafe).toBe(NuevosTypeSafeAI);
  });

  it('routes the elevenlabs api type through the ElevenLabs speech runtime', () => {
    expect(baseRuntimeMap.elevenlabs).toBe(NuevosElevenLabsAI);
  });

  it('routes the fishaudio api type through the Fish Audio speech runtime', () => {
    expect(baseRuntimeMap.fishaudio).toBe(NuevosFishAudioAI);
  });

  it('routes the doubaospeech api type through the Doubao Speech runtime', () => {
    expect(baseRuntimeMap.doubaospeech).toBe(NuevosDoubaoSpeechAI);
  });
});
