import { createStaticStyles, DropdownMenu, Flexbox, Icon, Text } from '@lobehub/ui';
import { Mark, Me, send, useT } from '@nuevos/ui';
import { ChevronDown } from 'lucide-react';
import { useContext, useState } from 'react';
import { useNavigate, useParams } from 'react-router';
import useSWR from 'swr';

import { agentChanges, agentLetter, agentName, getRunOptions, listAgents, refreshChats, type Agent, type Conversation } from './api';
import Composer, { Choice, type SendInfo } from './Composer';

const styles = createStaticStyles(({ css, cssVar }) => ({
  hello: css`margin: 0 0 24px; font-size: 32px; font-weight: 700; line-height: 48px;`,
  page: css`box-sizing: border-box; width: 100%; max-width: 808px; min-height: 100%; margin-inline: auto; padding: 24px 24px 100px;`,
  question: css`
    cursor: pointer; height: 34px; padding: 0 14px; border: 1px solid ${cssVar.colorBorderSecondary}; border-radius: 17px;
    font: inherit; font-size: 14px; color: ${cssVar.colorTextSecondary}; background: ${cssVar.colorBgContainer};
    &:hover { color: ${cssVar.colorText}; border-color: ${cssVar.colorBorder}; }
  `,
}));

/** The start page, or the start of a conversation with one assistant. */
export default function Start() {
  const t = useT('chat');
  const { agent } = useParams();
  const me = useContext(Me);
  const navigate = useNavigate();
  const [text, setText] = useState('');
  const [picked, setPicked] = useState<string>();
  const agents = useSWR(['chat/agents'], listAgents);
  const options = useSWR('chat/options', getRunOptions, { shouldRetryOnError: false });
  const items: Agent[] = agents.data?.items ?? [];
  const withAgent = agent !== undefined;
  const selectedId = agent ?? picked ?? items[0]?.id ?? 'default';
  const selected = items.find((x) => x.id === selectedId);
  const fallback = t('agent.default');
  const nameOf = (x: Agent) => agentName(x, fallback);
  const shown = selected ?? { color: '', description: '', id: selectedId, name: '' };
  const unavailable = withAgent && agents.data !== undefined && !selected;

  const create = async (info: SendInfo) => {
    if (unavailable) throw new Error(t('errors.not_found'));
    const conversation = await send<Conversation>('POST', '/v1/chat/conversations', {
      agent: selectedId,
      approve: info.approve,
      effort: info.effort,
      files: info.files.map((f) => f.id),
      message: info.message.trim(),
      model: info.model || undefined,
    });
    refreshChats();
    navigate(`/chat/${conversation.id}`);
  };

  return (
    <Flexbox className={styles.page} justify="center">
      {withAgent ? (
        <Flexbox gap={8} style={{ marginBlockEnd: 24 }}>
          <Mark color={shown.color || undefined} size={48}>
            {agentLetter(shown, fallback)}
          </Mark>
          <h1 style={{ fontSize: 24, fontWeight: 700, margin: '8px 0 0' }}>{nameOf(shown)}</h1>
          {shown.description && <Text type="secondary">{shown.description}</Text>}
        </Flexbox>
      ) : (
        <h1 className={styles.hello}>
          {t('hello', { name: me.name })}
          <br />
          {t('hello.line')}
        </h1>
      )}
      <Composer
        dock={
          !withAgent ? (
            <DropdownMenu
              items={items.map((x) => ({
                key: x.id,
                label: x.plugin ? <span title={x.plugin}>{nameOf(x)}</span> : nameOf(x),
                onClick: () => setPicked(x.id),
              }))}
            >
              <Choice
                icon={<Mark color={shown.color || undefined} size={22}>{agentLetter(shown, fallback)}</Mark>}
                title={selected?.plugin || undefined}
              >
                {nameOf(shown)} <Icon icon={ChevronDown} size={14} />
              </Choice>
            </DropdownMenu>
          ) : undefined
        }
        changes={agentChanges(selected, options.data?.toolsets)}
        external={!!selected?.external}
        onSend={create}
        settings={!selected?.external && selected?.model ? { model: selected.model } : undefined}
        onText={setText}
        placeholder={withAgent ? t('agent.placeholder', { name: nameOf(shown) }) : t('start.placeholder')}
        text={text}
      />
      {withAgent && (shown.questions?.length ?? 0) > 0 && (
        <Flexbox gap={8} horizontal style={{ flexWrap: 'wrap', marginBlockStart: 16 }}>
          {shown.questions!.map((q) => (
            <button className={styles.question} key={q} onClick={() => setText(q)} type="button">
              {q}
            </button>
          ))}
        </Flexbox>
      )}
    </Flexbox>
  );
}
