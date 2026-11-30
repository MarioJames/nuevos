import type { ModelUsage } from '@nuevos/types';
import type { Pricing } from '@nuevos/model-bank';

import type { ComputeChatCostOptions } from './computeChatCost';
import { computeChatCost } from './computeChatCost';

export const withUsageCost = (
  usage: ModelUsage,
  pricing?: Pricing,
  options?: ComputeChatCostOptions,
): ModelUsage => {
  if (!pricing) return usage;

  const pricingResult = computeChatCost(pricing, usage, options);
  if (!pricingResult) return usage;

  return { ...usage, cost: pricingResult.totalCost };
};
