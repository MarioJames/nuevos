// The frame around every page. Left: one sidebar in the LobeHub layout, directly
// on the page background. Right: the page on a rounded card.
import { ActionIcon, createStaticStyles, cx, Flexbox, Icon, type IconProps, Text } from '@lobehub/ui';
import { ChevronDown, ChevronLeft, PanelLeftClose, PanelLeftOpen } from 'lucide-react';
import { createContext, type ReactNode, useContext, useState } from 'react';
import { Link } from 'react-router';

import { useT } from './i18n';
import { Slot } from './slots';

const styles = createStaticStyles(({ css, cssVar }) => ({
  card: css`
    overflow: auto;
    flex: 1;
    min-width: 0;
    border: 1px solid ${cssVar.colorBorderSecondary};
    border-radius: 16px;
    background: color-mix(in srgb, ${cssVar.colorBgLayout} 33%, ${cssVar.colorBgContainer});
  `,
  foot: css`padding: 4px 8px 0;`,
  frame: css`
    box-sizing: border-box;
    height: 100dvh;
    padding: 8px 8px 8px 0;
    color: ${cssVar.colorText};
    background: ${cssVar.colorBgLayout};
  `,
  group: css`
    cursor: pointer;
    display: flex; flex: 1; gap: 4px; align-items: center;
    height: 32px; padding: 0 8px; border: 0;
    font: inherit; font-size: 12px; font-weight: 500; color: ${cssVar.colorTextSecondary}; background: transparent;
    > svg { color: ${cssVar.colorTextTertiary}; transition: rotate .15s; }
    &[aria-expanded='false'] > svg { rotate: -90deg; }
  `,
  head: css`min-height: 40px; padding: 0 4px 4px 8px;`,
  list: css`overflow: hidden auto; flex: 1; min-height: 0; padding-inline: 4px;`,
  row: css`
    display: flex; flex: none; gap: 8px; align-items: center;
    box-sizing: border-box; width: 100%; height: 36px; padding-inline: 4px 8px; border: 0; border-radius: ${cssVar.borderRadius};
    font: inherit; font-size: 14px; color: ${cssVar.colorTextSecondary}; text-align: start; background: transparent;
    cursor: pointer;
    &:hover { color: ${cssVar.colorTextSecondary}; background: ${cssVar.colorFillQuaternary}; }
    &:focus-visible { outline: 2px solid ${cssVar.colorPrimary}; outline-offset: -2px; }
  `,
  rowActive: css`
    color: ${cssVar.colorText}; background: ${cssVar.colorFillTertiary};
    &:hover { color: ${cssVar.colorText}; background: ${cssVar.colorFillTertiary}; }
  `,
  rowIcon: css`
    display: inline-flex; flex: none; align-items: center; justify-content: center;
    width: 28px; height: 28px; color: ${cssVar.colorTextDescription};
  `,
  rowText: css`overflow: hidden; flex: 1; text-overflow: ellipsis; white-space: nowrap;`,
  strip: css`flex: none; width: 40px; padding-block-start: 8px;`,
  side: css`box-sizing: border-box; flex: none; width: 272px; height: 100%; padding-inline-start: 4px;`,
}));

export interface Item { href: string; icon?: IconProps['icon']; label: string }

export const Row = ({ active, href, icon, label, lead, trail }: Item & { active?: boolean; lead?: ReactNode; trail?: ReactNode }) => (
  <Link aria-current={active ? 'page' : undefined} className={cx(styles.row, active && styles.rowActive)} title={label} to={href}>
    <span className={styles.rowIcon}>{lead ?? (icon && <Icon icon={icon} size={18} />)}</span>
    <span className={styles.rowText}>{label}</span>
    {trail}
  </Link>
);

/** A part of the sidebar that folds. */
export const Group = ({ action, children, title }: { action?: ReactNode; children: ReactNode; title: string }) => {
  const [open, setOpen] = useState(true);
  return (
    <section aria-label={title} style={{ marginBlockEnd: open ? 12 : 0 }}>
      <Flexbox align="center" horizontal>
        <button aria-expanded={open} className={styles.group} onClick={() => setOpen(!open)} type="button">
          {title}<Icon icon={ChevronDown} size={12} />
        </button>
        {action}
      </Flexbox>
      {open && <Flexbox gap={1}>{children}</Flexbox>}
    </section>
  );
};

interface SideProps {
  /** Where the arrow before the title leads. The home sidebar has none. */
  back?: string;
  children: ReactNode;
  extra?: ReactNode;
  foot?: ReactNode;
  lead?: ReactNode;
  title: string;
}
const Toggle = createContext(() => {});

/** What is in the sidebar. A page with `side` in ui.json replaces the usual one with its own. */
export const Side = ({ back, children, extra, foot, lead, title }: SideProps) => {
  const t = useT('system');
  return (
    <>
      <Flexbox align="center" className={styles.head} gap={4} horizontal>
        {back && <Link aria-label={t('back')} to={back}><ActionIcon icon={ChevronLeft} size="small" title={t('back')} /></Link>}
        <Flexbox align="center" flex={1} gap={8} horizontal style={{ minWidth: 0 }}>
          {lead}
          <Text ellipsis weight={500}>{title}</Text>
        </Flexbox>
        <Slot data={{}} name="system.head" />
        <ActionIcon icon={PanelLeftClose} onClick={useContext(Toggle)} size="small" title={t('nav.collapse')} />
        {extra}
      </Flexbox>
      <Flexbox className={styles.list} gap={1}>{children}</Flexbox>
      {foot && <Flexbox align="center" className={styles.foot} gap={4} horizontal>{foot}</Flexbox>}
    </>
  );
};

export const Frame = ({ children, side }: { children: ReactNode; side: ReactNode }) => {
  const t = useT('system');
  const [open, setOpen] = useState(() => localStorage.getItem('nuevos-nav') !== 'closed');
  const toggle = () => {
    localStorage.setItem('nuevos-nav', open ? 'closed' : 'open');
    setOpen(!open);
  };
  return (
    <Flexbox className={styles.frame} horizontal>
      {open ? (
        <Flexbox aria-label={t('nav.label')} as="nav" className={styles.side}><Toggle value={toggle}>{side}</Toggle></Flexbox>
      ) : (
        <Flexbox align="center" className={styles.strip}><ActionIcon icon={PanelLeftOpen} onClick={toggle} size="small" title={t('nav.expand')} /></Flexbox>
      )}
      <main className={styles.card}>{children}</main>
    </Flexbox>
  );
};

/** A letter on a colour, for things without a picture. The colours work with white in light and dark. */
export const MARK_COLORS = ['#2b63e0', '#12a36b', '#c2650a', '#7a4ff0', '#c93a9a', '#0b87a8', '#d0392b', '#5f6b85'];
export const Mark = ({ children, color = 'var(--lobe-color-text)', size }: { children: string; color?: string; size: number }) => (
  <span aria-hidden style={{ alignItems: 'center', background: color, blockSize: size, borderRadius: size / 4, color: color.startsWith('#') ? '#fff' : 'var(--lobe-color-bg-container)', display: 'inline-flex', flex: 'none', fontSize: size * 0.5, inlineSize: size, justifyContent: 'center' }}>{children}</span>
);
