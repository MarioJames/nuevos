export type TTSServer = 'openai';

export interface NuevosAgentTTSConfig {
  showAllLocaleVoice?: boolean;
  ttsService: TTSServer;
  voice: {
    openai: string;
  };
}
