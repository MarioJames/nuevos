import { Flexbox, Icon, Text } from '@lobehub/ui';
import { useT } from '@nuevos/ui';
import { BookOpen, LibraryBig } from 'lucide-react';

const json = (text: string): any => {
  try {
    return JSON.parse(text);
  } catch {
    return undefined;
  }
};

/** One line of a conversation: what was looked up in the knowledge base. */
export default function Step({ arguments: args, result }: { arguments: string; result: string; state: string }) {
  const t = useT('knowledge');
  const query = json(args)?.query;
  const found = json(result);
  const names = Array.isArray(found) ? [...new Set(found.map((hit) => hit.title))].join('、') : '';
  return (
    <Flexbox align="center" gap={8} horizontal style={{ minWidth: 0 }}>
      <Icon icon={query ? LibraryBig : BookOpen} size={16} />
      <Text ellipsis>{query ? t('step.search', { query }) : found?.title ? t('step.read', { title: found.title }) : t('step.reading')}</Text>
      {names && (
        <Text ellipsis type="secondary">
          {names}
        </Text>
      )}
    </Flexbox>
  );
}
