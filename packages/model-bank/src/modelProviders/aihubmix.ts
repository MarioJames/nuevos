import type { ModelProviderCard } from '../types';

const AiHubMix: ModelProviderCard = {
  chatModels: [],
  checkModel: 'gpt-6-luna',
  description: 'AIHubMix provides access to multiple AI models through a unified API.',
  id: 'aihubmix',
  modelsUrl: 'https://docs.aihubmix.com/cn/api/Model-List',
  name: 'AIHubMix',
  settings: {
    proxyUrl: {
      placeholder: 'https://aihubmix.com',
    },
    sdkType: 'router',
    showModelFetcher: true,
    supportResponsesApi: true,
  },
  url: 'https://aihubmix.com',
};

export default AiHubMix;
