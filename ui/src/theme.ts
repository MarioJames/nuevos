// The appearance choice of the person: follow the system, light, or dark.
// Stored in this browser; `auto` follows the system at once.

export type Theme = 'auto' | 'light' | 'dark';

export const THEME_KEY = 'nuevos.theme';

export const themeOf = (): Theme => {
  try {
    const value = localStorage.getItem(THEME_KEY);
    return value === 'light' || value === 'dark' ? value : 'auto';
  } catch {
    return 'auto';
  }
};

/** Paints the chosen appearance, following the system only for `auto`. */
export const applyTheme = () => {
  const choice = themeOf();
  const dark = choice === 'dark' || (choice === 'auto' && matchMedia('(prefers-color-scheme: dark)').matches);
  document.documentElement.dataset.theme = dark ? 'dark' : 'light';
};

/** Stores the choice and paints it at once, without a reload. */
export const setTheme = (theme: Theme) => {
  try {
    localStorage.setItem(THEME_KEY, theme);
  } catch {}
  applyTheme();
};
