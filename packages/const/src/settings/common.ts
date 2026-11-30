import type { UserGeneralConfig } from '@nuevos/types';

export const DEFAULT_COST_ESTIMATE_WARNING_THRESHOLD = 0.5;

export const DEFAULT_COMMON_SETTINGS: UserGeneralConfig = {
  animationMode: 'agile',
  costEstimateWarningThreshold: DEFAULT_COST_ESTIMATE_WARNING_THRESHOLD,
  fontSize: 14,
  highlighterTheme: 'nuevos-theme',
  interfaceDensity: 'loose',
  isLiteMode: false,
  mermaidTheme: 'nuevos-theme',
  telemetry: true,
  transitionMode: 'fadeIn',
};
