import { Flexbox, Icon, Text } from '@lobehub/ui';
import { useT } from '@nuevos/ui';
import { FileText } from 'lucide-react';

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

const hostOf = (raw: string) => {
  try {
    return new URL(raw).host;
  } catch {
    return '';
  }
};

/** One line of a chat step: what was read, and where it came from. */
export default function Read({ arguments: args, result, state }: Props) {
  const t = useT('web');
  const { url } = json<{ url?: string }>(args);
  const page = json<{ title?: string; url?: string }>(result);
  const host = hostOf(page.url ?? '') || hostOf(url ?? '');
  const title = state === 'done' ? page.title : undefined;
  const note = state === 'failed' && result ? result : host || undefined;
  return (
    <Flexbox align="center" gap={8} horizontal style={{ minWidth: 0 }}>
      <Icon icon={FileText} size={16} />
      <Text ellipsis>{title ? t('read', { title }) : t('read.page')}</Text>
      {note && (
        <Text ellipsis type="secondary">
          {note}
        </Text>
      )}
    </Flexbox>
  );
}
