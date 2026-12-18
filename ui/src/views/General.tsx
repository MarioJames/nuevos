import { PageHeader } from '@lobehub/ui/dashboard';
import { Select } from '@lobehub/ui';
import { useState } from 'react';

import { languages, setLanguage, useLanguage, useT } from '../i18n';
import { setTheme, themeOf, type Theme } from '../theme';

const own = (l: string) => new Intl.DisplayNames([l], { type: 'language' }).of(l) ?? l;

export default function General() {
  const t = useT('system');
  const [theme, chooseTheme] = useState<Theme>(themeOf);
  return (
    <>
      <PageHeader title={t('general')} />
      <Select
        label={t('language')}
        onChange={(l) => void setLanguage(l as string)}
        options={languages.map((l) => ({ label: own(l), value: l }))}
        style={{ maxWidth: 320 }}
        value={useLanguage()}
      />
      <Select
        label={t('appearance')}
        onChange={(value) => {
          const next = value as Theme;
          chooseTheme(next);
          setTheme(next);
        }}
        options={[
          { label: t('appearance.auto'), value: 'auto' },
          { label: t('appearance.light'), value: 'light' },
          { label: t('appearance.dark'), value: 'dark' },
        ]}
        style={{ maxWidth: 320 }}
        value={theme}
      />
    </>
  );
}
