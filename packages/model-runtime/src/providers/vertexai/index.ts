import type { GoogleGenAIOptions } from '@google/genai';
import { GoogleGenAI } from '@google/genai';

import { AgentRuntimeErrorType } from '../../types/error';
import { AgentRuntimeError } from '../../utils/createError';
import type { ModelIdMappingOptions } from '../../utils/modelIdMapping';
import { NuevosGoogleAI } from '../google';

const DEFAULT_VERTEXAI_LOCATION = 'global';
type VertexAIInitOptions = GoogleGenAIOptions &
  ModelIdMappingOptions & {
    /** Provider id the runtime reports and prices with; defaults to `vertexai`. */
    id?: string;
  };

export class NuevosVertexAI extends NuevosGoogleAI {
  static initFromVertexAI(params?: VertexAIInitOptions) {
    try {
      const { id, modelIdMapping, ...googleOptions } = params ?? {};
      const client = new GoogleGenAI({
        ...googleOptions,
        location: googleOptions.location ?? DEFAULT_VERTEXAI_LOCATION, // @google/genai throws an error if location is not provided
        vertexai: true,
      });

      return new NuevosGoogleAI({
        apiKey: 'avoid-error',
        client,
        id,
        isVertexAi: true,
        modelIdMapping,
      });
    } catch (e) {
      const err = e as Error;

      if (err.name === 'IllegalArgumentError') {
        throw AgentRuntimeError.createError(AgentRuntimeErrorType.InvalidVertexCredentials, {
          message: err.message,
        });
      }

      throw e;
    }
  }
}
