import { createStaticStyles, DropdownMenu, Icon, toast, type IconProps } from '@lobehub/ui';
import { useT } from '@nuevos/ui';
import { Hash, MoreHorizontal, Pin, PinOff } from 'lucide-react';
import type { ReactNode } from 'react';
import { Link } from 'react-router';

import { refreshChats, setPinned, type Conversation } from './api';

const styles = createStaticStyles(({ css, cssVar }) => ({
  dot: css`flex: none; width: 7px; height: 7px; border-radius: 50%; background: ${cssVar.colorWarning};`,
  menu: css`
    display: inline-flex; flex: none; align-items: center; justify-content: center;
    width: 28px; height: 28px; padding: 0; border: 0; border-radius: ${cssVar.borderRadius};
    color: ${cssVar.colorTextTertiary}; background: transparent; cursor: pointer; opacity: .45;
    &:hover { color: ${cssVar.colorText}; background: ${cssVar.colorFillTertiary}; opacity: 1; }
    &:focus-visible { outline: 2px solid ${cssVar.colorPrimary}; outline-offset: -2px; opacity: 1; }
  `,
  pin: css`display: inline-flex; flex: none; align-items: center; color: ${cssVar.colorTextTertiary};`,
  row: css`
    display: flex; gap: 8px; align-items: center;
    box-sizing: border-box; width: 100%; height: 36px; padding-inline: 4px 8px; border: 0; border-radius: ${cssVar.borderRadius};
    font: inherit; font-size: 14px; color: ${cssVar.colorTextSecondary}; text-align: start; background: transparent;
    cursor: pointer;
    &:hover { color: ${cssVar.colorTextSecondary}; background: ${cssVar.colorFillQuaternary}; }
    &:focus-visible { outline: 2px solid ${cssVar.colorPrimary}; outline-offset: -2px; }
  `,
  rowIcon: css`display: inline-flex; flex: none; align-items: center; justify-content: center; width: 28px; height: 28px; color: ${cssVar.colorTextDescription};`,
  rowText: css`overflow: hidden; flex: 1; text-overflow: ellipsis; white-space: nowrap;`,
  wrap: css`
    display: flex; align-items: center;
    &:hover button, &:focus-within button { opacity: 1; }
    @media (hover: none) { & button { opacity: 1; } }
  `,
}));

/** The warning dot of a conversation that waits for the person, with an accessible name. */
export const WaitDot = ({ label }: { label: string }) => (
  <span aria-label={label} className={styles.dot} role="img" title={label} />
);

/** A sidebar row that acts instead of linking, styled like the frame's Row. */
export const PlainRow = ({ active, icon, label, onClick, trail }: { active?: boolean; icon: IconProps['icon']; label: string; onClick: () => void; trail?: ReactNode }) => (
  <button
    aria-current={active ? 'page' : undefined}
    className={styles.row}
    onClick={onClick}
    style={active ? { background: 'var(--lobe-color-fill-tertiary)', color: 'var(--lobe-color-text)' } : undefined}
    type="button"
  >
    <span className={styles.rowIcon}>
      <Icon icon={icon} size={18} />
    </span>
    <span className={styles.rowText}>{label}</span>
    {trail}
  </button>
);

/** One conversation in a sidebar list, with its pin mark and pin menu. */
export const ConversationRow = ({ active, c }: { active?: boolean; c: Conversation }) => {
  const t = useT('chat');
  const toggle = async () => {
    try {
      await setPinned(c.id, !c.pinned);
      refreshChats();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : t('load.failed'));
    }
  };
  return (
    <span className={styles.wrap}>
      <Link
        aria-current={active ? 'page' : undefined}
        className={styles.row}
        style={{ flex: 1, minWidth: 0, textDecoration: 'none', ...(active ? { background: 'var(--lobe-color-fill-tertiary)', color: 'var(--lobe-color-text)' } : {}) }}
        title={c.title}
        to={`/chat/${c.id}`}
      >
        <span className={styles.rowIcon}>
          <Icon icon={Hash} size={18} />
        </span>
        <span className={styles.rowText}>{c.title}</span>
        {c.pinned && (
          <span aria-label={t('pinned')} className={styles.pin} role="img" title={t('pinned')}>
            <Icon icon={Pin} size={13} />
          </span>
        )}
        {c.status === 'waiting' && <WaitDot label={t('waiting')} />}
      </Link>
      <DropdownMenu
        items={[{ icon: c.pinned ? PinOff : Pin, key: 'pin', label: c.pinned ? t('unpin') : t('pin'), onClick: () => void toggle() }]}
      >
        <button aria-label={t('more.actions')} className={styles.menu} type="button">
          <Icon icon={MoreHorizontal} size={16} />
        </button>
      </DropdownMenu>
    </span>
  );
};
