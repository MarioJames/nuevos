import { Flexbox, Text } from '@lobehub/ui';
import { Mark, Row, useT } from '@nuevos/ui';
import { Plus } from 'lucide-react';
import { useLocation } from 'react-router';
import useSWR from 'swr';

import { agentLetter, agentName, listAgents } from './api';

/** The assistants of the person, in the sidebar. */
export default function Agents() {
  const t = useT('chat');
  const { pathname } = useLocation();
  const { data, error } = useSWR(['chat/agents'], listAgents);
  if (error)
    return (
      <Text style={{ paddingInline: 8 }} type="secondary">
        {t('agents.failed')}
      </Text>
    );
  return (
    <Flexbox gap={1}>
      {(data?.items ?? []).map((a) => (
        // The tip of an assistant that a plugin brings names the plugin.
        <div key={a.id} title={a.plugin || undefined}>
          <Row
            active={pathname === `/chat/with/${a.id}`}
            href={`/chat/with/${a.id}`}
            label={agentName(a, t('agent.default'))}
            lead={<Mark color={a.color || undefined} size={22}>{agentLetter(a, t('agent.default'))}</Mark>}
          />
        </div>
      ))}
      <Row href="/agents/new" icon={Plus} label={t('agent.create')} />
    </Flexbox>
  );
}
