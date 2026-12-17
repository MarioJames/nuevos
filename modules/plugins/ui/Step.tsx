import { Flexbox, Icon, Text } from '@lobehub/ui';
import { useT } from '@nuevos/ui';
import { GraduationCap } from 'lucide-react';

interface Props {
  arguments: string;
  result: string;
  state: string;
}

function readArguments(raw: string): { name?: string } {
  try {
    const parsed = JSON.parse(raw) as unknown;
    return parsed && typeof parsed === 'object' ? (parsed as { name?: string }) : {};
  } catch {
    return {};
  }
}

export default function Step({ arguments: raw }: Props) {
  const t = useT('plugins');
  const { name = '…' } = readArguments(raw);
  return (
    <Flexbox align="center" gap={8} horizontal style={{ minWidth: 0 }}>
      <Icon icon={GraduationCap} size={16} />
      <Text ellipsis>{t('step.skill', { name })}</Text>
    </Flexbox>
  );
}
