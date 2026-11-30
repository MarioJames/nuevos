import { type GlobalInterventionAuditConfig } from '@nuevos/types';

import { createSecurityBlacklistGlobalAudit } from './createSecurityBlacklistAudit';

export const createDefaultGlobalAudits = (): GlobalInterventionAuditConfig[] => [
  createSecurityBlacklistGlobalAudit(),
  createSecurityBlacklistGlobalAudit('required'),
];
