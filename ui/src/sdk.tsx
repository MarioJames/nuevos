// Everything a module may use from the shell: import it from '@nuevos/ui'.
// Pages, menu entries, slots and texts are declared in ui.json and locales/.
import type { IconProps } from '@lobehub/ui';
import { type ComponentType, createContext } from 'react';
import { mutate } from 'swr';

import type { components } from './api.gen';
import type { Permission, Slots } from './types.gen';

export interface UiPiece {
  icon?: IconProps['icon'];
  into: keyof Slots;
  match?: string;
  module: string;
  needs?: Permission;
  order: number;
  title?: string;
  view: ComponentType<any>;
}
/** A menu entry that is only known at run time, such as an installed app. */
export interface Entry {
  area: string;
  group?: string;
  href: string;
  icon?: IconProps['icon'];
  label: string;
}
/** What ui.json becomes. */
export interface UiModule {
  entries?: { load: () => Promise<{ default: (language: string) => Promise<Entry[]> }>; needs?: Permission };
  firstPartyPlugin?: boolean;
  name: string;
  pages: {
    area: string;
    href: string;
    menu?: { group?: string; icon?: IconProps['icon']; order: number; title: string };
    needs?: Permission;
    side?: ComponentType;
    view: ComponentType;
    whole?: boolean;
  }[];
  slots: UiPiece[];
}

export const Modules = createContext<UiModule[]>([]);
export const Me = createContext<{ modules: string[]; name: string; permissions: Record<string, string>; subject: string; tenant: string }>({ modules: [], name: '', permissions: {}, subject: '', tenant: '' });

export const ENTRIES = 'entries';
/** Call it after a change to what a module adds to the menu. */
export const refreshMenu = () => void mutate((key) => Array.isArray(key) && key[0] === ENTRIES);

export { api, ApiError, call, get, send } from './api';
export type Schemas = components['schemas'];
export { Group, Mark, MARK_COLORS, Row, Side } from './frame';
export { find, languages, setLanguage, text, useLanguage, useT } from './i18n';
export { Action, DialogAction, ListPage, UploadAction, useCan } from './kit';
export { useSignal } from './signals';
export { type BlockActionInput, type BlockActionResponse, MatchSlot, PanelSlot, Slot, type SlotProps, useBlockAction, useMatchNames } from './slots';
