import { Button, Flexbox, Result, Text } from '@lobehub/ui';
import { PageLoading } from '@lobehub/ui/dashboard';
import { api, ApiError, call, text, useT } from '@nuevos/ui';
import { useEffect, useRef, useState } from 'react';
import { Link, useNavigate, useSearchParams } from 'react-router';

export default function Callback() {
  const t = useT('plugins');
  const navigate = useNavigate();
  const [params] = useSearchParams();
  const attempted = useRef(false);
  const [failed, setFailed] = useState<{ body: string; detail?: string }>();

  const errorParam = params.get('error');
  const code = params.get('code');
  const state = params.get('state');
  const iss = params.get('iss') ?? undefined;

  useEffect(() => {
    if (attempted.current) return;
    if (errorParam) {
      attempted.current = true;
      setFailed({ body: t('callback.failed.body'), detail: errorParam });
      return;
    }
    if (!code || !state) {
      attempted.current = true;
      setFailed({ body: t('callback.missing.body') });
      return;
    }
    // Sent once, also when React runs this effect twice in strict mode.
    attempted.current = true;
    void call(api.POST('/v1/plugins/logins', { body: { code, iss, state } }))
      .then((connection) => navigate(`/plugins/${connection.plugin}`, { replace: true }))
      .catch((e: unknown) =>
        setFailed({
          body: t('callback.failed.body'),
          detail: e instanceof ApiError ? e.message : text('system', 'errors.internal'),
        }),
      );
    // Runs once for this visit; the parameters never change underneath it.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  if (!failed)
    return (
      <Flexbox align="center" gap={16} style={{ paddingBlock: 48 }}>
        <PageLoading />
        <Text type="secondary">{t('callback.title')}</Text>
      </Flexbox>
    );
  return (
    <Result
      extra={
        <Link to="/plugins">
          <Button type="primary">{t('callback.back')}</Button>
        </Link>
      }
      status="error"
      subTitle={failed.detail ?? failed.body}
      title={t('callback.failed.title')}
    />
  );
}
