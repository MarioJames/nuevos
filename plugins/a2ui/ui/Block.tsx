import { type A2uiHost, A2uiHostProvider, HostedSurface } from '@lobehub/a2ui/react';
import { Alert, createStaticStyles, Flexbox, Text, toast } from '@lobehub/ui';
import { useBlockAction, useLanguage, useT } from '@nuevos/ui';
import { useEffect, useMemo, useRef, useState } from 'react';

import { extractInitialDataModel, mergeDataModelPatch, parseSurfaceRecord, toBlockActionInput } from './parse';

const styles = createStaticStyles(({ css, cssVar }) => ({
  alert: css`
    width: 100%;
  `,
  loading: css`
    box-sizing: border-box;
    width: 100%;
    padding: 12px 16px;
    border: 1px solid ${cssVar.colorBorderSecondary};
    border-radius: ${cssVar.borderRadiusLG};
    background: ${cssVar.colorFillQuaternary};
  `,
  root: css`
    box-sizing: border-box;
    width: 100%;
  `,
}));

/** What the chat.block slot passes to a plugin view for one tool call. */
export interface BlockProps {
  arguments: string;
  callId: string;
  result: string;
  runId: string;
  state: string;
}

export default function Block({ callId, result, runId, state }: BlockProps) {
  const t = useT('a2ui');
  const language = useLanguage();
  const sendBlockAction = useBlockAction();

  const record = useMemo(() => parseSurfaceRecord(result), [result]);

  // Live data model pushed by pure-logic actions; undefined until the first
  // patch, and reset whenever a different card takes this block's place.
  const [dataModel, setDataModel] = useState<Record<string, unknown> | undefined>(undefined);
  useEffect(() => {
    setDataModel(undefined);
  }, [record]);

  // useT returns a new function on every render; the ref keeps the host
  // memoized while its error toast still speaks the current language.
  const say = useRef(t);
  say.current = t;

  const host = useMemo<A2uiHost>(
    () => ({
      canAct: Boolean(runId),
      locale: language,
      sendAction: async (action, surface) => {
        try {
          const res = (await sendBlockAction(toBlockActionInput(action, surface, runId, callId))) as {
            success?: boolean;
            prompted?: boolean;
            notice?: string;
            data?: Record<string, unknown>;
            error?: string;
          } | void;
          if (res && res.success === false) {
            toast.error(res.error || say.current('action_failed'));
            return false;
          }
          if (res?.notice) toast.success(res.notice);
          if (
            res?.data &&
            typeof res.data.dataModel === 'object' &&
            res.data.dataModel !== null &&
            !Array.isArray(res.data.dataModel)
          ) {
            const patch = res.data.dataModel as Record<string, unknown>;
            setDataModel((prev) => mergeDataModelPatch(prev ?? extractInitialDataModel(surface), patch));
          }
          // A prompt-producing submission closes the surface; a pure-logic
          // action (prompted: false) keeps it interactive for live updates.
          return res ? Boolean(res.prompted) : true;
        } catch {
          toast.error(say.current('action_failed'));
          return false;
        }
      },
    }),
    [callId, language, runId, sendBlockAction],
  );

  if (state === 'working') {
    return (
      <Flexbox align="center" className={styles.loading} horizontal>
        <Text type="secondary">{t('loading')}</Text>
      </Flexbox>
    );
  }
  if (state === 'failed' || !record) {
    return <Alert className={styles.alert} title={t('render_failed')} type="warning" />;
  }
  return (
    <Flexbox className={styles.root}>
      <A2uiHostProvider value={host}>
        <HostedSurface dataModel={dataModel} record={record} />
      </A2uiHostProvider>
    </Flexbox>
  );
}
