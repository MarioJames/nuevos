import { type NewChunkItem, type NewUnstructuredChunkItem } from '@/database/schemas';
import { knowledgeEnv } from '@/envs/knowledge';
import { ChunkingLoader } from '@/libs/document-loaders/loaders';

import { type ChunkingService, ChunkingRuleParser } from './rules';

export interface ChunkContentParams {
  content: Uint8Array;
  fileType: string;
  filename: string;
  mode?: 'fast' | 'hi-res';
}

export interface ChunkResult {
  chunks: NewChunkItem[];
  unstructuredChunks?: NewUnstructuredChunkItem[];
}

export class ContentChunk {
  private chunkingRules: Record<string, ChunkingService[]>;
  private loader: ChunkingLoader;

  constructor() {
    this.chunkingRules = ChunkingRuleParser.parse(knowledgeEnv.FILE_TYPE_CHUNKING_RULES || '');
    this.loader = new ChunkingLoader();
  }

  private getChunkingServices(fileType: string): ChunkingService[] {
    const ext = fileType.split('/').pop()?.toLowerCase() || '';
    return this.chunkingRules[ext] || ['default'];
  }

  async chunkContent(params: ChunkContentParams): Promise<ChunkResult> {
    const services = this.getChunkingServices(params.fileType);

    for (const service of services) {
      try {
        switch (service) {
          case 'doc2x': {
            break;
          }

          default: {
            return await this.chunkByDefault(params.filename, params.content);
          }
        }
      } catch (error) {
        if (service === services.at(-1)) throw error;
        console.error(`Chunking failed with service ${service}:`, error);
      }
    }

    return await this.chunkByDefault(params.filename, params.content);
  }

  private async chunkByDefault(filename: string, content: Uint8Array): Promise<ChunkResult> {
    const rawChunks = await this.loader.partitionContent(filename, content);
    const chunks: NewChunkItem[] = rawChunks.map((item, index) => ({
      index,
      metadata: item.metadata ?? null,
      text: item.pageContent,
      type: 'text',
    }));

    return { chunks };
  }
}
