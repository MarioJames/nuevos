import { NuevosAnthropicAI } from '../../providers/anthropic';
import { NuevosAzureAI } from '../../providers/azureai';
import { NuevosAzureOpenAI } from '../../providers/azureOpenai';
import { NuevosBedrockAI } from '../../providers/bedrock';
import { NuevosCloudflareAI } from '../../providers/cloudflare';
import { NuevosDeepSeekAI } from '../../providers/deepseek';
import { NuevosDoubaoSpeechAI } from '../../providers/doubaospeech';
import { NuevosElevenLabsAI } from '../../providers/elevenlabs';
import { NuevosFalAI } from '../../providers/fal';
import { NuevosFishAudioAI } from '../../providers/fishaudio';
import { NuevosGoogleAI } from '../../providers/google';
import { NuevosMetaAI } from '../../providers/meta';
import { NuevosMinimaxAI } from '../../providers/minimax';
import { NuevosMoonshotAI } from '../../providers/moonshot';
import { NuevosOpenAI } from '../../providers/openai';
import { NuevosQwenAI } from '../../providers/qwen';
import { NuevosTypeSafeAI } from '../../providers/typesafe';
import { NuevosVertexAI } from '../../providers/vertexai';
import { NuevosVolcengineAI } from '../../providers/volcengine';
import { NuevosXAI } from '../../providers/xai';
import { NuevosXiaomiMiMoAI } from '../../providers/xiaomimimo';
import { NuevosZhipuAI } from '../../providers/zhipu';
import type { ApiType, RuntimeClass } from './apiTypes';

export const baseRuntimeMap = {
  anthropic: NuevosAnthropicAI,
  azure: NuevosAzureAI,
  azureopenai: NuevosAzureOpenAI,
  bedrock: NuevosBedrockAI,
  cloudflare: NuevosCloudflareAI,
  deepseek: NuevosDeepSeekAI,
  doubaospeech: NuevosDoubaoSpeechAI,
  elevenlabs: NuevosElevenLabsAI,
  fal: NuevosFalAI,
  fishaudio: NuevosFishAudioAI,
  google: NuevosGoogleAI,
  meta: NuevosMetaAI,
  minimax: NuevosMinimaxAI,
  moonshot: NuevosMoonshotAI,
  openai: NuevosOpenAI,
  qwen: NuevosQwenAI,
  typesafe: NuevosTypeSafeAI,
  vertexai: NuevosVertexAI,
  volcengine: NuevosVolcengineAI,
  xai: NuevosXAI,
  xiaomimimo: NuevosXiaomiMiMoAI,
  zhipu: NuevosZhipuAI,
} satisfies Record<ApiType, RuntimeClass>;
