import { createStaticStyles, cssVar, Flexbox, Icon, Text } from '@lobehub/ui';
import {
  AlertTriangle,
  BadgeCheck,
  CheckCircle2,
  Info,
  type LucideIcon,
  Sparkles,
  Terminal,
  Ticket,
  XCircle,
  Zap,
} from 'lucide-react';
import type { ReactNode } from 'react';

import type { ActionMetaField, ActionReceiptTone, ParsedActionReceipt } from './events';

const styles = createStaticStyles(({ css, cssVar }) => ({
  badgePill:
    css`display: inline-flex; flex: none; gap: 6px; align-items: center; padding: 3px 10px; border-radius: 999px; font-size: 12px; font-weight: 600; line-height: 1.4; white-space: nowrap;`,
  callout: css`box-sizing: border-box; width: 100%; padding: 14px 16px; border-radius: 14px;`,
  calloutIcon:
    css`display: inline-flex; flex: none; align-items: center; justify-content: center; width: 36px; height: 36px; border-radius: 12px;`,
  command:
    css`box-sizing: border-box; width: 100%; padding: 12px 14px; border: 1px solid ${cssVar.colorBorderSecondary}; border-radius: 12px; background: ${cssVar.colorFillTertiary}; font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;`,
  compact:
    css`box-sizing: border-box; width: 100%; padding: 10px 14px; border: 1px solid ${cssVar.colorBorderSecondary}; border-radius: 14px; background: ${cssVar.colorBgContainer}; box-shadow: 0 1px 3px color-mix(in srgb, ${cssVar.colorText} 8%, transparent), 0 4px 14px color-mix(in srgb, ${cssVar.colorText} 6%, transparent);`,
  divider: css`border-top: 1px dashed ${cssVar.colorBorderSecondary};`,
  metaChip:
    css`display: inline-flex; gap: 6px; align-items: center; padding: 4px 10px; border: 1px solid ${cssVar.colorBorderSecondary}; border-radius: 999px; background: ${cssVar.colorFillTertiary}; font-size: 12px; line-height: 1.4;`,
  metaChipLabel: css`color: ${cssVar.colorTextSecondary};`,
  metaChipValue: css`font-weight: 500; color: ${cssVar.colorText};`,
  metaValues: css`font-size: 12px; line-height: 1.5; color: ${cssVar.colorTextSecondary}; word-break: break-word;`,
  monoTitle:
    css`font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 14px; font-weight: 600; line-height: 1.45; color: ${cssVar.colorText}; word-break: break-word;`,
  stamp:
    css`box-sizing: border-box; width: 100%; padding: 14px 16px 14px 18px; border: 1px solid ${cssVar.colorBorderSecondary}; border-radius: 14px; background: ${cssVar.colorBgContainer}; box-shadow: 0 1px 3px color-mix(in srgb, ${cssVar.colorText} 8%, transparent);`,
  ticket:
    css`box-sizing: border-box; width: 100%; padding: 14px 16px; border: 1px solid ${cssVar.colorBorderSecondary}; border-radius: 14px; background: ${cssVar.colorBgContainer};`,
  ticketGrid: css`display: flex; flex-wrap: wrap; gap: 10px 24px;`,
  ticketIcon:
    css`display: inline-flex; flex: none; align-items: center; justify-content: center; width: 34px; height: 34px; border: 1px solid ${cssVar.colorBorderSecondary}; border-radius: 10px; background: ${cssVar.colorFillTertiary};`,
  ticketLabel: css`font-size: 11px; line-height: 1.4; color: ${cssVar.colorTextTertiary};`,
  ticketValue: css`font-size: 13px; font-weight: 500; line-height: 1.45; color: ${cssVar.colorText}; word-break: break-word;`,
  token:
    css`display: inline-flex; align-items: center; padding: 3px 8px; border: 1px solid ${cssVar.colorBorderSecondary}; border-radius: 6px; background: ${cssVar.colorBgContainer}; font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 12px; line-height: 1.5; color: ${cssVar.colorText}; word-break: break-all;`,
}));

const TONE_COLORS: Record<ActionReceiptTone, string> = {
  danger: cssVar.colorError,
  info: cssVar.colorInfo,
  neutral: cssVar.colorTextSecondary,
  success: cssVar.colorSuccess,
  warning: cssVar.colorWarning,
};

const TONE_ICONS: Record<ActionReceiptTone, LucideIcon> = {
  danger: XCircle,
  info: Info,
  neutral: Sparkles,
  success: CheckCircle2,
  warning: AlertTriangle,
};

const toneIcon = (toneColor: string, icon: LucideIcon, size = 14) => (
  <span style={{ color: toneColor, display: 'inline-flex', flex: 'none' }}>
    <Icon icon={icon} size={size} />
  </span>
);

const BadgePill = ({ children, toneColor }: { children: ReactNode; toneColor: string }) => (
  <span
    className={styles.badgePill}
    style={{
      background: `color-mix(in srgb, ${toneColor} 12%, ${cssVar.colorBgContainer})`,
      border: `1px solid color-mix(in srgb, ${toneColor} 28%, transparent)`,
      color: cssVar.colorText,
    }}
  >
    {children}
  </span>
);

const MetaChips = ({ meta }: { meta: ActionMetaField[] }) =>
  meta.length ? (
    <Flexbox gap={6} horizontal wrap="wrap">
      {meta.map((field, i) => (
        <span className={styles.metaChip} key={`${field.label}-${field.value}-${i}`}>
          <span className={styles.metaChipLabel}>{field.label}</span>
          <span className={styles.metaChipValue}>{field.value}</span>
        </span>
      ))}
    </Flexbox>
  ) : null;

const Subtitle = ({ subtitle }: { subtitle?: string }) =>
  subtitle ? (
    <Text style={{ fontSize: 13, lineHeight: 1.5 }} type="secondary">
      {subtitle}
    </Text>
  ) : null;

export function ActionReceipt({ receipt }: { receipt: ParsedActionReceipt }) {
  const toneColor = TONE_COLORS[receipt.tone];
  const ToneIcon = TONE_ICONS[receipt.tone];
  const rootData = {
    'data-action-receipt-style': receipt.style,
    'data-action-receipt-tone': receipt.tone,
  };

  switch (receipt.style) {
    case 'stamp': {
      const badgeLabel = receipt.badge ?? `${receipt.tone.charAt(0).toUpperCase()}${receipt.tone.slice(1)}`;
      return (
        <Flexbox
          className={styles.stamp}
          gap={10}
          style={{ boxShadow: `inset 3px 0 0 ${toneColor}, 0 1px 3px color-mix(in srgb, ${cssVar.colorText} 8%, transparent)` }}
          {...rootData}
        >
          <Flexbox align="center" gap={10} horizontal justify="space-between" style={{ flexWrap: 'wrap' }}>
            <Flexbox align="center" gap={8} horizontal style={{ minWidth: 0 }}>
              {toneIcon(toneColor, BadgeCheck, 18)}
              <Text strong>{receipt.title}</Text>
            </Flexbox>
            <BadgePill toneColor={toneColor}>
              {toneIcon(toneColor, ToneIcon, 14)}
              {badgeLabel}
            </BadgePill>
          </Flexbox>
          <Subtitle subtitle={receipt.subtitle} />
          <MetaChips meta={receipt.meta} />
        </Flexbox>
      );
    }
    case 'callout':
      return (
        <Flexbox
          align="flex-start"
          className={styles.callout}
          gap={12}
          horizontal
          style={{
            background: `color-mix(in srgb, ${toneColor} 7%, ${cssVar.colorBgContainer})`,
            border: `1px solid color-mix(in srgb, ${toneColor} 24%, transparent)`,
          }}
          {...rootData}
        >
          <span
            className={styles.calloutIcon}
            style={{ background: `color-mix(in srgb, ${toneColor} 14%, ${cssVar.colorBgContainer})`, color: toneColor }}
          >
            <Icon icon={ToneIcon} size={18} />
          </span>
          <Flexbox gap={6} style={{ flex: 1, minWidth: 0 }}>
            <Flexbox align="center" gap={8} horizontal style={{ flexWrap: 'wrap' }}>
              <Text strong>{receipt.title}</Text>
              {receipt.badge && <BadgePill toneColor={toneColor}>{receipt.badge}</BadgePill>}
            </Flexbox>
            <Subtitle subtitle={receipt.subtitle} />
            <MetaChips meta={receipt.meta} />
          </Flexbox>
        </Flexbox>
      );
    case 'ticket':
      return (
        <Flexbox className={styles.ticket} gap={10} {...rootData}>
          <Flexbox align="center" gap={10} horizontal justify="space-between" style={{ flexWrap: 'wrap' }}>
            <Flexbox align="center" gap={8} horizontal style={{ minWidth: 0 }}>
              <span className={styles.ticketIcon} style={{ color: toneColor }}>
                <Icon icon={Ticket} size={17} />
              </span>
              <Text strong>{receipt.title}</Text>
            </Flexbox>
            {receipt.badge && (
              <BadgePill toneColor={toneColor}>
                {toneIcon(toneColor, ToneIcon, 13)}
                {receipt.badge}
              </BadgePill>
            )}
          </Flexbox>
          <Subtitle subtitle={receipt.subtitle} />
          {receipt.meta.length > 0 && (
            <>
              <div className={styles.divider} />
              <div className={styles.ticketGrid}>
                {receipt.meta.map((field, i) => (
                  <Flexbox gap={2} key={`${field.label}-${field.value}-${i}`}>
                    <span className={styles.ticketLabel}>{field.label}</span>
                    <span className={styles.ticketValue}>{field.value}</span>
                  </Flexbox>
                ))}
              </div>
            </>
          )}
        </Flexbox>
      );
    case 'command':
      return (
        <Flexbox className={styles.command} gap={8} {...rootData}>
          <Flexbox align="center" gap={8} horizontal style={{ flexWrap: 'wrap' }}>
            {toneIcon(cssVar.colorTextSecondary, Terminal, 16)}
            <span className={styles.monoTitle}>{receipt.title}</span>
            {receipt.badge && <BadgePill toneColor={toneColor}>{receipt.badge}</BadgePill>}
          </Flexbox>
          <Subtitle subtitle={receipt.subtitle} />
          {receipt.meta.length > 0 && (
            <Flexbox gap={6} horizontal wrap="wrap">
              {receipt.meta.map((field, i) => (
                <span className={styles.token} key={`${field.label}-${field.value}-${i}`}>
                  {field.label}={field.value}
                </span>
              ))}
            </Flexbox>
          )}
        </Flexbox>
      );
    case 'compact':
      return (
        <Flexbox align="center" className={styles.compact} gap={10} horizontal {...rootData}>
          {toneIcon(toneColor, Zap, 16)}
          <Flexbox gap={2} style={{ flex: 1, minWidth: 0 }}>
            <Flexbox align="center" gap={8} horizontal style={{ flexWrap: 'wrap' }}>
              <Text strong>{receipt.title}</Text>
              {receipt.badge && <BadgePill toneColor={toneColor}>{receipt.badge}</BadgePill>}
            </Flexbox>
            <Subtitle subtitle={receipt.subtitle} />
            {receipt.meta.length > 0 && <span className={styles.metaValues}>{receipt.meta.map((field) => field.value).join(' · ')}</span>}
          </Flexbox>
        </Flexbox>
      );
  }
}

export default ActionReceipt;
