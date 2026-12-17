// Texts are declared in ui/locales/<language>.json of each module. The module
// name is the namespace. Only the language in use is loaded.
import i18next from 'i18next';
import { initReactI18next, useTranslation } from 'react-i18next';
import locales from 'virtual:locales';

import type { Texts } from './types.gen';

const FALLBACK = 'zh-CN';
const STORED = 'nuevos-language';
export const languages = Object.keys(locales);

const load = async (language: string) => {
  for (const [module, texts] of Object.entries((await locales[language]()).default)) i18next.addResourceBundle(language, module, texts);
};

/** What was chosen, else the first language of the browser that is there. */
const wanted = () => {
  const all = [localStorage.getItem(STORED) ?? '', ...navigator.languages];
  return all.flatMap((w) => [languages.find((l) => l === w), languages.find((l) => w && l.split('-')[0] === w.split('-')[0])]).find(Boolean) ?? FALLBACK;
};

export async function startI18n() {
  await i18next.use(initReactI18next).init({ fallbackLng: FALLBACK, interpolation: { escapeValue: false }, keySeparator: false, nsSeparator: false, resources: {} });
  await Promise.all([load(FALLBACK), show(wanted())]);
}

async function show(language: string) {
  if (language !== FALLBACK) await load(language);
  await i18next.changeLanguage(language);
  document.documentElement.lang = language;
}

export async function setLanguage(language: string) {
  await show(language);
  localStorage.setItem(STORED, language);
}

type Vars = Record<string, number | string>;

/** The texts of a module: `const t = useT('knowledge')`, then `t('title')`. */
export function useT<M extends keyof Texts>(module: M) {
  const { t } = useTranslation(module);
  return (key: Texts[M], vars?: Vars): string => t(key as string, vars ?? {}) as string;
}

/** The same outside of components. */
export const text = <M extends keyof Texts>(module: M, key: Texts[M], vars?: Vars): string => i18next.t(key as string, { ns: module, ...vars }) as string;

/** For keys that are only known at run time. */
export const find = (module: string, key: string) => (i18next.exists(key, { ns: module }) ? (i18next.t(key, { ns: module }) as string) : undefined);

export const useLanguage = () => useTranslation().i18n.language;
