import { Flexbox, Icon, Text } from '@lobehub/ui';
import { useT } from '@nuevos/ui';
import { Brain } from 'lucide-react';

const json = (text: string): any => {
  try {
    return JSON.parse(text);
  } catch {
    return undefined;
  }
};

/** One line of a conversation: what the assistant remembered or forgot. */
export default function Step({ arguments: args, result, state }: { arguments: string; result: string; state: string }) {
  const t = useT('memory');
  const asked = json(args);
  const done = json(result);
  const text = typeof asked?.text === 'string' && asked.text ? asked.text : typeof done?.text === 'string' ? done.text : '';
  const forgot = !text && (typeof asked?.id === 'string' || done?.forgotten === true);
  return (
    <Flexbox align="center" gap={8} horizontal style={{ minWidth: 0 }}>
      <Icon icon={Brain} size={16} />
      {/* Until it is done, a call may still wait for approval or not run at all. */}
      <Text ellipsis>
        {state === 'done'
          ? text
            ? t('step.saved', { text })
            : forgot
              ? t('step.forgot')
              : t('step.saving')
          : text
            ? t('step.save', { text })
            : forgot
              ? t('step.forget')
              : t('step.saving')}
      </Text>
    </Flexbox>
  );
}
