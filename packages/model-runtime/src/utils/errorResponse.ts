import type { ErrorResponse, ErrorType } from '@nuevos/types';

import { getErrorCodeSpec } from '../errors';
import type { AgentRuntimeErrorCode } from '../types';

const getStatus = (errorType: AgentRuntimeErrorCode | ErrorType) => {
  // 1. Authoritative source: the unified spec table.
  const spec = getErrorCodeSpec(errorType as AgentRuntimeErrorCode);
  if (spec) return spec.httpStatus;

  // 2. Fallback: legacy `Invalid*APIKey` shorthand codes (InvalidAccessCode,
  //    InvalidAzureAPIKey, InvalidOpenAIAPIKey, …) that are still in use.
  if (/^(Invalid|No.*APIKey)/.test(String(errorType))) return 401;

  // 3. Bare numeric ChatErrorType values (BadRequest=400, Unauthorized=401, …).
  return errorType as number;
};

export const createErrorResponse = (errorType: AgentRuntimeErrorCode, body?: any) => {
  const statusCode = getStatus(errorType);

  const data: ErrorResponse = { body, errorType };

  if (typeof statusCode !== 'number' || statusCode < 200 || statusCode > 599) {
    console.error(
      `current StatusCode: \`${statusCode}\` .`,
      'Please define the statusCode in ./utils/errorResponse.ts.',
    );
    return Response.json(data, { status: 500 });
  }

  return new Response(JSON.stringify(data), { status: statusCode });
};
