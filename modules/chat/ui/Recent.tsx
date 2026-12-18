import { Flexbox, Text } from '@lobehub/ui';
import { useSignal, useT } from '@nuevos/ui';
import { MoreHorizontal } from 'lucide-react';
import { useState } from 'react';
import useSWR, { mutate } from 'swr';

import { listConversations } from './api';
import { ConversationRow, PlainRow } from './bits';
import { SearchDialog } from './dialog';

/** The newest conversations, in the sidebar. */
export default function Recent() {
  const t = useT('chat');
  const [open, setOpen] = useState(false);
  const { data, error } = useSWR(['chat/conversations', 'recent'], () => listConversations({ page: 1, size: 8 }));
  useSignal('chat', () => void mutate((key) => Array.isArray(key) && key[0] === 'chat/conversations'));
  return (
    <Flexbox gap={1}>
      {error ? (
        <Text style={{ paddingInline: 8 }} type="secondary">
          {t('recent.failed')}
        </Text>
      ) : data && data.items.length === 0 ? (
        <Text style={{ paddingInline: 8 }} type="secondary">
          {t('no.conversations')}
        </Text>
      ) : (
        (data?.items ?? []).map((c) => <ConversationRow c={c} key={c.id} />)
      )}
      <PlainRow icon={MoreHorizontal} label={t('more')} onClick={() => setOpen(true)} />
      <SearchDialog onClose={() => setOpen(false)} open={open} />
    </Flexbox>
  );
}
