import { Button, Flexbox, Result, toast } from '@lobehub/ui';
import { PageHeader, PageLoading } from '@lobehub/ui/dashboard';
import { Me, text, useLanguage, useT } from '@nuevos/ui';
import { useContext, useEffect, useRef, useState } from 'react';
import { useLocation, useNavigate, useParams } from 'react-router';
import useSWR from 'swr';

import { Bridge, type Context } from './bridge';
import { address, type App as Installed, listApps } from './installed';

const PATIENCE = 15_000;

function Frame({ app }: { app: Installed }) {
  const t = useT('plugins');
  const language = useLanguage();
  const { permissions, subject, tenant } = useContext(Me);
  const navigate = useNavigate();
  const { pathname, search } = useLocation();
  const base = address(app);
  const name = app.title;
  const frame = useRef<HTMLIFrameElement>(null);
  const bridge = useRef<Bridge>(undefined);
  const [state, setState] = useState<'late' | 'open' | 'waiting'>('waiting');
  const [attempt, setAttempt] = useState(0);

  const context: Context = {
    app: app.plugin,
    language,
    path: (pathname.slice(base.length) || '/') + search,
    // For the app to know. The server checks every call again.
    permissions: Object.fromEntries(Object.entries(app.permissions).flatMap(([p, r]) => (permissions[p] ? [[p, r === 'own' ? 'own' : permissions[p]]] : []))),
    user: subject,
    workspace: tenant,
  };
  const now = { base, context, name, navigate };
  const latest = useRef(now);
  useEffect(() => {
    latest.current = now;
    bridge.current?.update(context);
  });

  useEffect(() => {
    const onMessage = (e: MessageEvent) => {
      // The frame has no origin, so the window is what identifies it.
      if (!frame.current || e.source !== frame.current.contentWindow || e.data !== 'nuevos:hello') return;
      bridge.current?.close();
      const { port1, port2 } = new MessageChannel();
      frame.current.contentWindow!.postMessage('nuevos:connect', '*', [port2]);
      bridge.current = new Bridge(port1, latest.current.context, {
        onPath: (path, replace) => void latest.current.navigate(latest.current.base + (path === '/' ? '' : path), { replace }),
        // Always under the name of the app, so that it cannot speak for nuevos.
        onToast: (kind, description) => toast[kind]({ description, title: latest.current.name }),
        origin: location.origin,
      });
      setState('open');
    };
    addEventListener('message', onMessage);
    const late = setTimeout(() => setState((s) => (s === 'waiting' ? 'late' : s)), PATIENCE);
    return () => {
      clearTimeout(late);
      removeEventListener('message', onMessage);
      bridge.current?.close();
      bridge.current = undefined;
    };
  }, [attempt]);

  return (
    <Flexbox gap={16} style={{ minBlockSize: 'calc(100dvh - 122px)' }}>
      <PageHeader description={new URL(app.url).host} title={name} />
      {state === 'waiting' && <PageLoading />}
      {state === 'late' ? (
        <Result extra={<Button onClick={() => { setState('waiting'); setAttempt(attempt + 1); }}>{text('system', 'retry')}</Button>} status="warning" title={t('late', { name })} />
      ) : (
        <iframe
          allow=""
          key={attempt}
          ref={frame}
          referrerPolicy="no-referrer"
          // Never add allow-same-origin: it would give the app the rights of this page.
          sandbox="allow-scripts allow-forms"
          src={app.url}
          style={{ border: 0, flex: 1, inlineSize: '100%', visibility: state === 'open' ? 'visible' : 'hidden' }}
          title={name}
        />
      )}
    </Flexbox>
  );
}

export default function App() {
  const t = useT('plugins');
  const { name } = useParams();
  const { data, error, mutate } = useSWR('plugins/apps', listApps);
  if (error) return <Result extra={<Button onClick={() => void mutate()}>{text('system', 'retry')}</Button>} status="error" title={error.message} />;
  if (!data) return <PageLoading />;
  const app = data.items.find((a) => a.plugin === name);
  return app ? <Frame app={app} key={app.plugin + app.url} /> : <Result status="info" title={t('gone')} />;
}
