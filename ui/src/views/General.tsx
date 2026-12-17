import { PageHeader } from '@lobehub/ui/dashboard';
import { Select } from '@lobehub/ui';

import { languages, setLanguage, useLanguage, useT } from '../i18n';

const own = (l: string) => new Intl.DisplayNames([l], { type: 'language' }).of(l) ?? l;

export default function General() {
  const t = useT('system');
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
    </>
  );
}
