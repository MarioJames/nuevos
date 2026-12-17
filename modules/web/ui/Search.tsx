import { Flexbox, Icon, Text } from '@lobehub/ui';
import { useT } from '@nuevos/ui';
import { Globe } from 'lucide-react';

interface Props {
  arguments: string;
  result: string;
  state: string;
}

const json = <T,>(text: string): Partial<T> => {
  try {
    return JSON.parse(text) as Partial<T>;
  } catch {
    return {};
  }
};

const list = (text: string): unknown[] => {
  try {
    const parsed: unknown = JSON.parse(text);
    return Array.isArray(parsed) ? parsed : [];
  } catch {
    return [];
  }
};

/** One line of a chat step: what was searched, and how much was found. */
export default function Search({ arguments: args, result, state }: Props) {
  const t = useT('web');
  const { query } = json<{ query?: string }>(args);
  const note = state === 'done' ? t('found', { n: list(result).length }) : state === 'failed' && result ? result : undefined;
  return (
    <Flexbox align="center" gap={8} horizontal style={{ minWidth: 0 }}>
      <Icon icon={Globe} size={16} />
      <Text ellipsis>{query ? t('search', { query }) : t('tools.title')}</Text>
      {note && (
        <Text ellipsis type="secondary">
          {note}
        </Text>
      )}
    </Flexbox>
  );
}
