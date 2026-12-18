import { Flexbox, Icon, Text } from '@lobehub/ui';
import { useT } from '@nuevos/ui';
import { FilePen, FileText, Laptop, SquareTerminal } from 'lucide-react';

/** Parses tool arguments; incomplete JSON while streaming gives {}. */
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
 * One line that says what a device tool did; the chat row itself unfolds the
 * arguments and the result. The kind is told by the arguments: command (run), content
 * (write), old/new (edit), path alone (read), and none of them (list).
 */
export default function Step({ arguments: argsText, result, state }: { arguments: string; result: string; state: string }) {
  const t = useT('devices');
  const args = json(argsText);
  const device = cut(str(args.device) || '…', 60);
  const path = cut(str(args.path) || '…', 60);
  const command = str(args.command);

  let icon = Laptop;
  let label = t('step.list');
  if ('command' in args) {
    icon = SquareTerminal;
    label = t('step.run', { device });
  } else if ('content' in args) {
    icon = FilePen;
    label = t('step.write', { device, path });
  } else if ('old' in args) {
    icon = FilePen;
    label = t('step.edit', { device, path });
  } else if ('path' in args) {
    icon = FileText;
    label = t('step.read', { device, path });
  }

  const failed = state === 'failed' || result.startsWith('Error: ');

  const note = cut(command.replace(/\s+/g, ' '), 80);

  return (
    <Flexbox align="center" gap={8} horizontal style={{ minWidth: 0 }}>
      <Icon icon={icon} />
      <Text ellipsis type={failed ? 'danger' : undefined}>
        {label}
      </Text>
      {note && (
        <Text ellipsis type="secondary">
          {note}
        </Text>
      )}
    </Flexbox>
  );
}
