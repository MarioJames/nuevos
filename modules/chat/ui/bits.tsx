import { createStaticStyles, Icon } from '@lobehub/ui';
import type { IconProps } from '@lobehub/ui';
import type { ReactNode } from 'react';

const styles = createStaticStyles(({ css, cssVar }) => ({
  dot: css`flex: none; width: 7px; height: 7px; border-radius: 50%; background: ${cssVar.colorWarning};`,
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
