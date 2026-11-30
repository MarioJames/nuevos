import { recordUpstashWorkflowEvent } from '@nuevos/observability-otel/modules/upstash-workflow';
import { errorNameFrom } from '@nuevos/utils';
import { Client, type PublishRequest, type PublishResponse, Receiver } from '@upstash/qstash';
import debug from 'debug';

import { verifyInternalCallback } from './internalSignature';

const log = debug('nuevos-server:qstash');

export { toQStashDeduplicationId } from './deduplicationId';

const normalizeLabel = (label?: string | string[]): string | undefined =>
  Array.isArray(label) ? label.join(',') : label;

/**
 * QStash client that records OTEL metrics for outbound JSON publishes.
 *
 * Use when:
 * - Publishing QStash JSON messages from server code
 * - Passing a QStash client into Upstash Workflow `serve()` options
 *
 * Expects:
 * - The base `Client` handles authentication and request serialization
 *
 * Returns:
 * - The same publish response as `@upstash/qstash` `Client.publishJSON`
 */
export class OtelQstashClient extends Client {
  override async publishJSON<
    TBody = unknown,
    TRequest extends PublishRequest<TBody> = PublishRequest<TBody>,
  >(request: TRequest): Promise<PublishResponse<TRequest>> {
    try {
      const response = await super.publishJSON(request);
      recordUpstashWorkflowEvent({
        interface: 'qstash',
        label: normalizeLabel(request.label),
        operation: 'trigger',
        retries: request.retries,
        retryDelay: request.retryDelay,
        status: 'success',
        url: request.url,
      });

      return response;
    } catch (error) {
      recordUpstashWorkflowEvent({
        errorType: errorNameFrom(error) ?? typeof error,
        interface: 'qstash',
        label: normalizeLabel(request.label),
        operation: 'trigger',
        retries: request.retries,
        retryDelay: request.retryDelay,
        status: 'error',
        url: request.url,
      });

      throw error;
    }
  }
}

/**
 * Verify QStash signature using Receiver.
 * Without QStash keys, require a signed internal callback.
 * With complete QStash keys, either a valid QStash signature or a valid internal callback
 * signature is accepted, so the direct HTTP fallback after a publish failure still works.
 */
export async function verifyQStashSignature(request: Request, rawBody: string): Promise<boolean> {
  const currentSigningKey = process.env.QSTASH_CURRENT_SIGNING_KEY;
  const nextSigningKey = process.env.QSTASH_NEXT_SIGNING_KEY;

  if (!currentSigningKey || !nextSigningKey) {
    // A partial QStash configuration must not enable a local authentication fallback.
    if (currentSigningKey || nextSigningKey) return false;
    return verifyInternalCallback(request, rawBody);
  }

  const signature = request.headers.get('Upstash-Signature');
  if (signature) {
    const receiver = new Receiver({ currentSigningKey, nextSigningKey });

    try {
      if (await receiver.verify({ body: rawBody, signature })) return true;
    } catch (error) {
      log('QStash signature verification failed: %O', error);
    }
  } else {
    log('Missing Upstash-Signature header');
  }

  // QStash publish failures fall back to a direct HTTP callback, which is signed
  // with the internal scheme. Either authentication method is sufficient.
  return verifyInternalCallback(request, rawBody);
}
