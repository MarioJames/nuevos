import '@lobehub/ui/theme.css';
import '@lobehub/ui/style.css';

import 'virtual:theme.css';

import { ActionIcon, Button, ConfigProvider, ModalHost, Result, ToastHost } from '@lobehub/ui';
import { AuthLayout, ConsoleShell, PageLoading } from '@lobehub/ui/dashboard';
import { en, zhCn } from '@lobehub/ui/i18n/resources/index';
import { Blocks, Settings } from 'lucide-react';
import { motion } from 'motion/react';
import { createContext, type ReactNode, Suspense, useContext } from 'react';
import { createRoot } from 'react-dom/client';
import { ErrorBoundary } from 'react-error-boundary';
import { createBrowserRouter, Link, Navigate, Outlet, RouterProvider, useLocation, useMatches } from 'react-router';
import useSWR from 'swr';
import packaged, { areas } from 'virtual:modules';

import { api, ApiError, call } from './api';
import { Frame as FrameLayout, Group, Mark, Row, Side } from './frame';
import { find, startI18n, useLanguage, useT } from './i18n';
import { applyTheme, THEME_KEY } from './theme';
import { ENTRIES, type Entry, Me, Modules, type UiModule } from './sdk';
import { SidebarSlot } from './slots';

/** The pages of the interface itself. They are always on. */
const SHELL = 'system';
type Page = UiModule['pages'][number];

const Found = createContext<Entry[]>([]);

const Retry = ({ onClick, title }: { onClick: () => void; title: string }) => {
  const t = useT('system');
  return <Result extra={<Button onClick={onClick}>{t('retry')}</Button>} status="error" title={title} />;
};

/** The menu of an area: packaged, switched on at the server and allowed. Empty groups are gone. */
function useMenu(area: string) {
  const at = useAt();
  const { permissions } = useContext(Me);
  const found = useContext(Found).filter((e) => e.area === area).map((e, i) => ({ ...e, order: 1000 + i }));
  const declared = useContext(Modules).flatMap((m) => m.pages.flatMap((p) => (p.menu && p.area === area && (!p.needs || permissions[p.needs]) ? [{ ...p.menu, href: p.href, label: find(m.name, p.menu.title) ?? m.name }] : [])));
  const entries = [...declared, ...found].sort((a, b) => a.order - b.order || a.href.localeCompare(b.href));
  const items = (group?: string) => entries.filter((e) => e.group === group).map(({ href, icon, label }) => ({ href, icon, label }));
  const groups = (areas[area]?.groups ?? []).map((key) => ({ items: items(key), key, label: find(SHELL, `groups.${key}`) ?? key })).filter((g) => g.items.length);
  // The page of a plugin's app is also below the page of plugins: the closest entry counts.
  const active = entries.map((e) => e.href).filter(at).sort((a, b) => b.length - a.length)[0];
  return { active, first: entries.find((e) => !e.group)?.href ?? groups[0]?.items[0].href, groups, items: items() };
}

/** The usual sidebar: the menu, then what modules put below it. */
const Home = () => {
  const t = useT('system');
  const { name } = useContext(Me);
  const { active, groups, items } = useMenu('app');
  const { first } = useMenu('settings');
  return (
    <Side
      foot={first && <Link aria-label={t('settings')} to={first}><ActionIcon icon={Settings} size="small" title={t('settings')} /></Link>}
      lead={<Mark size={28}>{name.slice(0, 1) || 'n'}</Mark>}
      title={name || 'nuevos'}
    >
      {[...items, ...groups.flatMap((g) => g.items)].map((e) => <Row {...e} active={e.href === active} key={e.href} />)}
      <div style={{ blockSize: 8 }} />
      <SidebarSlot />
    </Side>
  );
};
const SettingsSide = () => {
  const t = useT('system');
  const { active, groups, items } = useMenu('settings');
  const rows = (all: typeof items) => all.map((e) => <Row {...e} active={e.href === active} key={e.href} />);
  return (
    <Side back="/" title={t('settings')}>
      {rows(items)}
      {groups.map((g) => <Group key={g.key} title={g.label}>{rows(g.items)}</Group>)}
    </Side>
  );
};
const useAt = () => {
  const { pathname } = useLocation();
  return (href: string) => pathname === href || pathname.startsWith(`${href}/`);
};

const Frame = () => {
  const t = useT('system');
  const { pathname } = useLocation();
  const page = (useMatches().at(-1)?.handle ?? {}) as Partial<Page>;
  const at = useAt();
  return (
    <FrameLayout side={<Suspense>{page.side ? <page.side /> : at('/settings') ? <SettingsSide /> : <Home />}</Suspense>}>
      <ErrorBoundary fallbackRender={({ resetErrorBoundary }) => <Retry onClick={resetErrorBoundary} title={t('page.broken')} />} key={pathname.split('/').slice(0, 4).join('/')}>
        <Suspense fallback={<PageLoading />}>
          {page.whole ? <Outlet /> : <div style={{ padding: 24 }}><Outlet /></div>}
        </Suspense>
      </ErrorBoundary>
    </FrameLayout>
  );
};

/** What modules add to the menu at run time. One that fails leaves the others alone. */
const Entries = ({ children }: { children: ReactNode }) => {
  const { permissions } = useContext(Me);
  const language = useLanguage();
  const from = useContext(Modules).flatMap((m) => (m.entries && (!m.entries.needs || permissions[m.entries.needs]) ? [m.entries] : []));
  const { data } = useSWR([ENTRIES, language], async () => (await Promise.all(from.map((e) => e.load().then((x) => x.default(language)).catch(() => [])))).flat(), { keepPreviousData: true });
  return <Found value={data ?? []}>{children}</Found>;
};

const SignIn = () => {
  const t = useT('system');
  const { hash, pathname, search } = location;
  const to = `/v1/access/login?to=${encodeURIComponent(pathname + search + hash)}`;
  return (
    <AuthLayout description={t('signin.ended')} logo={<Blocks size={32} />} title={t('signin.title')}>
      <Button block href={to} size="large" type="primary">
        {t('signin')}
      </Button>
    </AuthLayout>
  );
};

const Shell = () => {
  const { data: me, error, mutate } = useSWR('me', () => call(api.GET('/v1/system/me')), { revalidateOnFocus: false, shouldRetryOnError: false });
  if (error instanceof ApiError && error.status === 401) return <SignIn />;
  if (error) return <Retry onClick={() => void mutate()} title={error.message} />;
  if (!me) return <ConsoleShell loading />;
  return (
    <Me value={me}>
      {/* Packaged here and switched on at the server. */}
      <Modules value={packaged.filter((m) => m.name === SHELL || me.modules.includes(m.name) || (m.firstPartyPlugin && me.modules.includes('plugins')))}>
        <Entries>
          <Frame />
        </Entries>
      </Modules>
    </Me>
  );
};

/** An address must not open a page that is off or not allowed. */
const Open = ({ name, page }: { name: string; page: Page }) => {
  const { permissions } = useContext(Me);
  const on = useContext(Modules).some((m) => m.name === name) && (!page.needs || permissions[page.needs]);
  return on ? <page.view /> : <Missing />;
};
const Missing = () => <Result status="info" title={useT('system')('missing')} />;
/** The first entry of the menu is the start page. */
const Start = () => {
  const app = useMenu('app').first;
  const settings = useMenu('settings').first;
  const to = app ?? settings;
  return to ? <Navigate replace to={to} /> : <Missing />;
};
const router = createBrowserRouter([
  {
    children: [
      { element: <Start />, path: '/' },
      ...packaged.flatMap((m) => m.pages.map((p) => ({ element: <Open name={m.name} page={p} />, handle: p, path: p.href }))),
      { element: <Missing />, path: '*' },
    ],
    element: <Shell />,
  },
]);

const Root = () => {
  const language = useLanguage();
  return (
    <ConfigProvider enableCustomFonts={false} locale={language} motion={motion} resources={language.startsWith('zh') ? zhCn : en}>
      <RouterProvider router={router} />
      <ToastHost />
      <ModalHost />
    </ConfigProvider>
  );
};
await startI18n();
// Light or dark, as chosen here or, for `auto`, as the system is set.
const dark = matchMedia('(prefers-color-scheme: dark)');
applyTheme();
dark.addEventListener('change', applyTheme);
addEventListener('storage', (event: StorageEvent) => {
  if (event.key === THEME_KEY) applyTheme();
});

createRoot(document.getElementById('root')!).render(<Root />);
