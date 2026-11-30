import { NuevosAi21AI } from './providers/ai21';
import { Nuevos302AI } from './providers/ai302';
import { NuevosAi360AI } from './providers/ai360';
import { NuevosAiHubMixAI } from './providers/aihubmix';
import { NuevosAkashChatAI } from './providers/akashchat';
import { NuevosAntGroupAI } from './providers/antgroup';
import { NuevosAnthropicAI } from './providers/anthropic';
import { NuevosAzureAI } from './providers/azureai';
import { NuevosAzureOpenAI } from './providers/azureOpenai';
import { NuevosBaichuanAI } from './providers/baichuan';
import { NuevosBailianCodingPlanAI } from './providers/bailianCodingPlan';
import { NuevosBedrockAI } from './providers/bedrock';
import { NuevosBflAI } from './providers/bfl';
import { NuevosCerebrasAI } from './providers/cerebras';
import { NuevosGPTAI } from './providers/chatGPT';
import { NuevosCloudflareAI } from './providers/cloudflare';
import { NuevosCohereAI } from './providers/cohere';
import { NuevosCometAPIAI } from './providers/cometapi';
import { NuevosComfyUI } from './providers/comfyui';
import { NuevosDeepSeekAI } from './providers/deepseek';
import { NuevosDoubaoSpeechAI } from './providers/doubaospeech';
import { NuevosElevenLabsAI } from './providers/elevenlabs';
import { NuevosFalAI } from './providers/fal';
import { NuevosFireworksAI } from './providers/fireworksai';
import { NuevosFishAudioAI } from './providers/fishaudio';
import { NuevosGiteeAI } from './providers/giteeai';
import { NuevosGithubAI } from './providers/github';
import { NuevosGithubCopilotAI } from './providers/githubCopilot';
import { NuevosGLMCodingPlanAI } from './providers/glmCodingPlan';
import { NuevosGoogleAI } from './providers/google';
import { NuevosGroq } from './providers/groq';
import { NuevosHigressAI } from './providers/higress';
import { NuevosHuggingFaceAI } from './providers/huggingface';
import { NuevosHunyuanAI } from './providers/hunyuan';
import { NuevosInfiniAI } from './providers/infiniai';
import { NuevosInternLMAI } from './providers/internlm';
import { NuevosJinaAI } from './providers/jina';
import { NuevosKimiCodingPlanAI } from './providers/kimiCodingPlan';
import { NuevosLMStudioAI } from './providers/lmstudio';
import { NuevosLongCatAI } from './providers/longcat';
import { NuevosMagpieAI } from './providers/magpie';
import { NuevosMetaAI } from './providers/meta';
import { NuevosMinimaxAI } from './providers/minimax';
import { NuevosMinimaxCodingPlanAI } from './providers/minimaxCodingPlan';
import { NuevosMistralAI } from './providers/mistral';
import { NuevosModelScopeAI } from './providers/modelscope';
import { NuevosMoonshotAI } from './providers/moonshot';
import { NuevosNebiusAI } from './providers/nebius';
import { NuevosNewAPIAI } from './providers/newapi';
import { NuevosNovitaAI } from './providers/novita';
import { NuevosNvidiaAI } from './providers/nvidia';
import { NuevosOllamaAI } from './providers/ollama';
import { NuevosOllamaCloudAI } from './providers/ollamacloud';
import { NuevosOpenAI } from './providers/openai';
import { NuevosOpenCodeCodingPlanAI } from './providers/opencodeCodingPlan';
import { NuevosOpenCodeZenAI } from './providers/opencodeZen';
import { NuevosOpenRouterAI } from './providers/openrouter';
import { NuevosPerplexityAI } from './providers/perplexity';
import { NuevosPPIOAI } from './providers/ppio';
import { NuevosQiniuAI } from './providers/qiniu';
import { NuevosQwenAI } from './providers/qwen';
import { NuevosReplicateAI } from './providers/replicate';
import { NuevosSambaNovaAI } from './providers/sambanova';
import { NuevosSearch1API } from './providers/search1api';
import { NuevosSenseNovaAI } from './providers/sensenova';
import { NuevosSiliconCloudAI } from './providers/siliconcloud';
import { NuevosSparkAI } from './providers/spark';
import { NuevosStepfunAI } from './providers/stepfun';
import { NuevosStraicoAI } from './providers/straico';
import { NuevosStreamLakeAI } from './providers/streamlake';
import { NuevosSuperGrokAI } from './providers/superGrok';
import { NuevosTaichuAI } from './providers/taichu';
import { NuevosTencentCloudAI } from './providers/tencentcloud';
import { NuevosTogetherAI } from './providers/togetherai';
import { NuevosTypeSafeAI } from './providers/typesafe';
import { NuevosUnslothAI } from './providers/unsloth';
import { NuevosUpstageAI } from './providers/upstage';
import { NuevosV0AI } from './providers/v0';
import { NuevosVercelAIGatewayAI } from './providers/vercelaigateway';
import { NuevosVLLMAI } from './providers/vllm';
import { NuevosVolcengineAI } from './providers/volcengine';
import { NuevosVolcengineCodingPlanAI } from './providers/volcengineCodingPlan';
import { NuevosWenxinAI } from './providers/wenxin';
import { NuevosXAI } from './providers/xai';
import { NuevosXiaomiMiMoAI } from './providers/xiaomimimo';
import { NuevosXinferenceAI } from './providers/xinference';
import { NuevosZenMuxAI } from './providers/zenmux';
import { NuevosZeroOneAI } from './providers/zeroone';
import { NuevosZhipuAI } from './providers/zhipu';

export const providerRuntimeMap = {
  ai21: NuevosAi21AI,
  ai302: Nuevos302AI,
  ai360: NuevosAi360AI,
  aihubmix: NuevosAiHubMixAI,
  akashchat: NuevosAkashChatAI,
  antgroup: NuevosAntGroupAI,
  anthropic: NuevosAnthropicAI,
  bailiancodingplan: NuevosBailianCodingPlanAI,
  azure: NuevosAzureOpenAI,
  azureai: NuevosAzureAI,
  baichuan: NuevosBaichuanAI,
  bedrock: NuevosBedrockAI,
  bfl: NuevosBflAI,
  cerebras: NuevosCerebrasAI,
  chatgpt: NuevosGPTAI,
  cloudflare: NuevosCloudflareAI,
  cohere: NuevosCohereAI,
  cometapi: NuevosCometAPIAI,
  comfyui: NuevosComfyUI,
  deepseek: NuevosDeepSeekAI,
  doubaospeech: NuevosDoubaoSpeechAI,
  elevenlabs: NuevosElevenLabsAI,
  fal: NuevosFalAI,
  fireworksai: NuevosFireworksAI,
  fishaudio: NuevosFishAudioAI,
  giteeai: NuevosGiteeAI,
  github: NuevosGithubAI,
  githubcopilot: NuevosGithubCopilotAI,
  google: NuevosGoogleAI,
  glmcodingplan: NuevosGLMCodingPlanAI,
  groq: NuevosGroq,
  higress: NuevosHigressAI,
  huggingface: NuevosHuggingFaceAI,
  hunyuan: NuevosHunyuanAI,
  infiniai: NuevosInfiniAI,
  internlm: NuevosInternLMAI,
  jina: NuevosJinaAI,
  kimicodingplan: NuevosKimiCodingPlanAI,
  lmstudio: NuevosLMStudioAI,
  longcat: NuevosLongCatAI,
  magpie: NuevosMagpieAI,
  meta: NuevosMetaAI,
  minimax: NuevosMinimaxAI,
  minimaxcodingplan: NuevosMinimaxCodingPlanAI,
  mistral: NuevosMistralAI,
  modelscope: NuevosModelScopeAI,
  moonshot: NuevosMoonshotAI,
  nebius: NuevosNebiusAI,
  newapi: NuevosNewAPIAI,
  novita: NuevosNovitaAI,
  nvidia: NuevosNvidiaAI,
  ollama: NuevosOllamaAI,
  ollamacloud: NuevosOllamaCloudAI,
  opencodecodingplan: NuevosOpenCodeCodingPlanAI,
  opencodezen: NuevosOpenCodeZenAI,
  openai: NuevosOpenAI,
  openrouter: NuevosOpenRouterAI,
  perplexity: NuevosPerplexityAI,
  ppio: NuevosPPIOAI,
  qiniu: NuevosQiniuAI,
  qwen: NuevosQwenAI,
  replicate: NuevosReplicateAI,
  router: NuevosNewAPIAI,
  sambanova: NuevosSambaNovaAI,
  search1api: NuevosSearch1API,
  sensenova: NuevosSenseNovaAI,
  siliconcloud: NuevosSiliconCloudAI,
  spark: NuevosSparkAI,
  stepfun: NuevosStepfunAI,
  straico: NuevosStraicoAI,
  streamlake: NuevosStreamLakeAI,
  supergrok: NuevosSuperGrokAI,
  taichu: NuevosTaichuAI,
  tencentcloud: NuevosTencentCloudAI,
  togetherai: NuevosTogetherAI,
  typesafe: NuevosTypeSafeAI,
  unsloth: NuevosUnslothAI,
  upstage: NuevosUpstageAI,
  v0: NuevosV0AI,
  vercelaigateway: NuevosVercelAIGatewayAI,
  vllm: NuevosVLLMAI,
  volcengine: NuevosVolcengineAI,
  volcenginecodingplan: NuevosVolcengineCodingPlanAI,
  wenxin: NuevosWenxinAI,
  xai: NuevosXAI,
  xiaomimimo: NuevosXiaomiMiMoAI,
  xinference: NuevosXinferenceAI,
  zenmux: NuevosZenMuxAI,
  zeroone: NuevosZeroOneAI,
  zhipu: NuevosZhipuAI,
};
