import { Button, Descriptions, Flexbox, Result, toast } from '@lobehub/ui';
import { PageHeader, PageLoading } from '@lobehub/ui/dashboard';
import { api, call, text, useT } from '@nuevos/ui';
import { useState } from 'react';
import useSWR from 'swr';

export default function Account() {
  const t = useT('access');
  const [busy, setBusy] = useState(false);
  const { data, error, mutate } = useSWR('access/me', () => call(api.GET('/v1/access/me')));
  if (error) return <Result extra={<Button onClick={() => void mutate()}>{text('system', 'retry')}</Button>} status="error" title={error.message} />;
  if (!data) return <PageLoading />;
  const leave = async () => {
    setBusy(true);
    const left = await fetch('/v1/access/logout', { method: 'POST' }).then((r) => r.ok, () => false);
    if (left) location.assign('/');
    else toast.error(t('leave.failed'));
    setBusy(false);
  };
  return (
    <>
      <PageHeader action={<Button loading={busy} onClick={() => void leave()}>{t('leave')}</Button>} title={t('title')} />
      <Flexbox style={{ marginBlockStart: 24, maxWidth: 640 }}>
        <Descriptions
          column={1}
          items={[
            { children: data.name, key: 'name', label: t('name') },
            { children: data.email || '--', key: 'email', label: t('email') },
            { children: data.company, key: 'company', label: t('company') },
            { children: data.role === 'owner' ? t('role.owner') : t('role.member'), key: 'role', label: t('role') },
          ]}
        />
      </Flexbox>
    </>
  );
}
