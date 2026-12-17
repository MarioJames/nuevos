import { Flexbox, Icon, Text } from '@lobehub/ui';
import { useT } from '@nuevos/ui';
import { Download, FilePen, FileText, SquareTerminal } from 'lucide-react';

/** Parses a tool result or arguments text; incomplete JSON while streaming gives {}. */
const json = (s: string): Record<string, unknown> => {
  try {
    const v: unknown = JSON.parse(s);
    return v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : {};
  } catch {
    return {};
  }
};

const cut = (s: string, n: number) => (s.length > n ? `${s.slice(0, n)}…` : s);
const str = (v: unknown) => (typeof v === 'string' ? v : '');

/**
 * One line that says what a sandbox tool did. The chat step slot passes
 * {arguments, result, state} as strings and no tool name, so the kind is
 * told by the arguments: command (run), paths (export), content (write),
 * old/new (edit), and path alone (read).
 */
export default function Step({ arguments: argsText, result, state }: { arguments: string; result: string; state: string }) {
  const t = useT('sandbox');
  const args = json(argsText);
  const out = json(result);
  const path = cut(str(args.path), 60);

  let icon = FileText;
  let label = path ? t('tools.read', { path }) : t('tools.run');
  if ('command' in args) {
    icon = SquareTerminal;
    label = t('tools.run');
  } else if ('paths' in args) {
    icon = Download;
    const files = Array.isArray(out.files) ? out.files.length : Array.isArray(args.paths) ? args.paths.length : 0;
    label = t('tools.export', { count: files });
  } else if ('content' in args) {
    icon = FilePen;
    label = path ? t('tools.write', { path }) : t('tools.run');
  } else if ('old' in args) {
    icon = FilePen;
    label = path ? t('tools.edit', { path }) : t('tools.run');
  }

  // Every command starts in /work, so going there says nothing.
  const command = str(args.command).replace(/^cd \/work\s*(&&|;|\n)\s*/, '');
  const note = cut(command.replace(/\s+/g, ' '), 80);
  const exit = typeof out.exit_code === 'number' && out.exit_code !== 0 ? out.exit_code : undefined;

  return (
    <Flexbox align="center" gap={8} horizontal>
      <Icon icon={icon} />
      <Text type={state === 'failed' ? 'danger' : undefined}>{label}</Text>
      {note && <Text ellipsis type="secondary">{note}</Text>}
      {exit !== undefined && <Text type="secondary">{t('tools.exit', { code: exit })}</Text>}
    </Flexbox>
  );
}
