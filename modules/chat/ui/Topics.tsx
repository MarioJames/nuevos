import { Text } from '@lobehub/ui';
import { Group, Mark, Row, Side, useSignal, useT } from '@nuevos/ui';
import { Hash, MessageSquarePlus, Search, SlidersHorizontal } from 'lucide-react';
import { useState } from 'react';
import { useLocation, useParams } from 'react-router';
import useSWR, { mutate } from 'swr';

import { agentLetter, agentName, getConversation, listConversations, useAgent, type Conversation } from './api';
import { PlainRow, WaitDot } from './bits';
import { SearchDialog } from './dialog';

const dayStart = (d: Date) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();

function bucket(at: string, now: number): number {
  const days = Math.round((dayStart(new Date(now)) - dayStart(new Date(at))) / 86_400_000);
  if (days <= 0) return 0;
  if (days === 1) return 1;
  if (days <= 7) return 2;
  return 3;
}

/** The sidebar of a conversation with one assistant: its topics, newest first. */
export default function Topics() {
  const t = useT('chat');
  const { agent, id } = useParams();
  const { pathname } = useLocation();
  const [searchOpen, setSearchOpen] = useState(false);
  const conversation = useSWR(id ? ['chat/conversation', id] : null, () => getConversation(id!));
  const agentId = agent ?? conversation.data?.agent ?? 'default';
  const { agent: a, gone } = useAgent(agentId);
  const fallback = t('agent.default');
  const name = a ? agentName(a, fallback) : gone ? t('agent.gone') : agentId === 'default' ? fallback : '';
  const letter = a ? agentLetter(a, fallback) : name.slice(0, 1);
  const topics = useSWR(['chat/conversations', 'topics', agentId], () => listConversations({ agent: agentId, page: 1, size: 50 }));
  useSignal('chat', () => void mutate((key) => Array.isArray(key) && key[0] === 'chat/conversations'));
  const groups = [t('group.today'), t('group.yesterday'), t('group.week'), t('group.earlier')];
  const rows = (items: Conversation[]) =>
    items.map((c) => (
      <Row
        active={pathname === `/chat/${c.id}`}
        href={`/chat/${c.id}`}
        icon={Hash}
        key={c.id}
        label={c.title}
        trail={c.status === 'waiting' ? <WaitDot label={t('waiting')} /> : undefined}
      />
    ));

  return (
    <Side back="/" lead={<Mark color={a?.color || undefined} size={28}>{letter}</Mark>} title={name}>
      {!gone && <Row active={pathname === `/chat/with/${agentId}`} href={`/chat/with/${agentId}`} icon={MessageSquarePlus} label={t('topic.new')} />}
      <PlainRow icon={Search} label={t('search')} onClick={() => setSearchOpen(true)} />
      {agentId !== 'default' && !gone && <Row href={`/agents/${agentId}`} icon={SlidersHorizontal} label={t('agent.settings')} />}
      <div style={{ blockSize: 8 }} />
      {groups.map((title, i) => {
        const items = (topics.data?.items ?? []).filter((c) => bucket(c.active_at, Date.now()) === i);
        return items.length ? (
          <Group key={title} title={title}>
            {rows(items)}
          </Group>
        ) : null;
      })}
      {topics.data && topics.data.items.length === 0 && (
        <Text style={{ paddingInline: 8 }} type="secondary">
          {t('no.conversations')}
        </Text>
      )}
      <SearchDialog agent={agentId} onClose={() => setSearchOpen(false)} open={searchOpen} />
    </Side>
  );
}
