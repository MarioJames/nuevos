declare module 'virtual:modules' {
  const modules: import('./sdk').UiModule[];
  export const areas: Record<string, { groups: string[]; path: string }>;
  export default modules;
}
declare module 'virtual:theme.css';
declare module 'virtual:locales' {
  const locales: Record<string, () => Promise<{ default: Record<string, Record<string, string>> }>>;
  export default locales;
}
