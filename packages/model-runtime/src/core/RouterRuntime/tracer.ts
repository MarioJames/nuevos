import { createTimingHelpers } from '../../utils/timing';

const { logger: timing } = createTimingHelpers('nuevos-server:chat:nuevos:timing');

export type RouterTracer = (formatter: string, ...args: unknown[]) => void;

/** Only the hosted `nuevos` router emits request timing; other routers stay silent. */
export const createRouterTracer = (providerId: string): RouterTracer =>
  providerId === 'nuevos' ? (formatter, ...args) => timing(formatter, ...args) : () => {};
