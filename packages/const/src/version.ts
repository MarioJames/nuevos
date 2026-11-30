import { BRANDING_NAME, NUEVOS_CHAT_CLOUD, ORG_NAME } from './defaults';

import pkg from '../../../package.json';
// type-only: loads ./global.d.ts so `__ELECTRON__` exists even when this
// package is compiled from a workspace without the app's ambient declarations
import type {} from './global';

export const CURRENT_VERSION = pkg.version;

export const isDesktop = typeof __ELECTRON__ !== 'undefined' && !!__ELECTRON__;

// @ts-ignore
export const isCustomBranding = BRANDING_NAME !== 'Nuevos';
// @ts-ignore
export const isCustomORG = ORG_NAME !== 'Nuevos';

// Re-exported so packages that deliberately do not depend on the business-const
// slot — @nuevos/locales, which only needs the names to rewrite brand strings
// baked into translations — can resolve them through the same adaptation layer
// this package already provides for BRANDING_INBOX_TITLE (see ./meta).
export { BRANDING_NAME, NUEVOS_CHAT_CLOUD };
