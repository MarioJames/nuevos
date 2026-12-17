import { Alert, Button, Flexbox, Input, Modal, Skeleton, Text } from '@lobehub/ui';
import { Row } from '@nuevos/ui';
import { Hash } from 'lucide-react';
import { useEffect, useState } from 'react';

import { listConversations, type Conversation } from './api';
import { useT } from '@nuevos/ui';

/** Search and browse all conversations, optionally only those of one assistant. */
export function SearchDialog({ agent, onClose, open }: { agent?: string; onClose: () => void; open: boolean }) {
  const t = useT('chat');
  const [search, setSearch] = useState('');
  const [items, setItems] = useState<Conversation[]>([]);
  const [page, setPage] = useState(1);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(false);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    if (!open) return;
    setSearch('');
    setItems([]);
    setPage(1);
  }, [open, agent]);

  useEffect(() => {
    if (!open) return;
    let live = true;
    const timer = setTimeout(() => {
      setLoading(true);
      setFailed(false);
      listConversations({ agent, page, search: search || undefined, size: 20 })
        .then((r) => {
          if (!live) return;
          setTotal(r.total);
          setItems((prev) => (page === 1 ? r.items : [...prev, ...r.items]));
        })
        .catch(() => {
          if (live) setFailed(true);
        })
        .finally(() => {
          if (live) setLoading(false);
        });
    }, page === 1 ? 250 : 0);
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [open, agent, page, search]);

  return (
    <Modal footer={null} onCancel={onClose} open={open} title={t('search')} width={640}>
      <Flexbox gap={12}>
        <Input
          onChange={(e) => {
            setSearch(e.target.value);
            setPage(1);
          }}
          placeholder={t('search.placeholder')}
          value={search}
        />
        {failed ? (
          <Alert title={t('load.failed')} type="error" />
        ) : loading && page === 1 ? (
          <Skeleton />
        ) : items.length === 0 ? (
          <Text type="secondary">{t('search.empty')}</Text>
        ) : (
          <>
            {items.map((c) => (
              <div key={c.id} onClick={onClose} role="presentation">
                <Row href={`/chat/${c.id}`} icon={Hash} label={c.title} />
              </div>
            ))}
            {items.length < total && (
              <Button loading={loading} onClick={() => setPage((p) => p + 1)}>
                {t('search.more')}
              </Button>
            )}
          </>
        )}
      </Flexbox>
    </Modal>
  );
}
