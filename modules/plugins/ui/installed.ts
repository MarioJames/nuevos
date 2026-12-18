import { api, call, type Schemas } from '@nuevos/ui';
import {
  AppWindow, Banknote, BarChart3, BookOpen, Bot, Briefcase, Calendar, ClipboardList, Cloud, Database, FileText, Folder, Globe, Headphones, Image, Inbox,
  type LucideIcon, Mail, Map, MessageSquare, Package, Phone, ShoppingCart, Table, Truck, Users, Wrench,
} from 'lucide-react';

// `builtin` is optional until the generated schemas include it.
export type Plugin = Schemas['InstalledPlugin'] & { builtin?: boolean };
export type Detail = Schemas['InstalledDetail'];
export type Pack = Schemas['PackPlugin'];
export type Connection = Schemas['ConnectConnection'];
export type App = Schemas['InstalledApp'];
export type Imported = Schemas['InstalledImported'];

// An app names its icon at run time. To pack all icons for that would take megabytes.
const icons: Record<string, LucideIcon> = {
  AppWindow, Banknote, BarChart3, BookOpen, Bot, Briefcase, Calendar, ClipboardList, Cloud, Database, FileText, Folder, Globe, Headphones, Image, Inbox,
  Mail, Map, MessageSquare, Package, Phone, ShoppingCart, Table, Truck, Users, Wrench,
};
export const iconOf = (a: Pick<App, 'icon'>) => (Object.hasOwn(icons, a.icon) ? icons[a.icon] : AppWindow);

export const address = (a: Pick<App, 'area' | 'plugin'>) => `${a.area === 'settings' ? '/settings' : ''}/plugins/${a.plugin}/app`;

export const listApps = () => call(api.GET('/v1/plugins/apps'));
export const listPlugins = () => call(api.GET('/v1/plugins/items'));
export const listConnections = () => call(api.GET('/v1/plugins/connections'));
