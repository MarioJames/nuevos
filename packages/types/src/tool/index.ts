import type { ToolManifest, ToolManifestType } from './manifest';
import type { CustomPluginParams } from './plugin';
import type { NuevosToolType } from './tool';

export interface NuevosTool {
  customParams?: CustomPluginParams | null;
  identifier: string;
  manifest?: ToolManifest | null;
  /**
   * use for runtime
   */
  runtimeType?: ToolManifestType;
  settings?: any;
  // TODO: remove type and then make it required
  source?: NuevosToolType;
  /**
   * need to be replaced with source
   * @deprecated
   */
  type: NuevosToolType;
}

export type NuevosToolRenderType = ToolManifestType;

export * from './builtin';
export * from './crawler';
export * from './error';
export * from './intervention';
export * from './manifest';
export * from './plugin';
export * from './search';
export * from './tool';
