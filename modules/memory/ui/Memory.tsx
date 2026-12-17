import { Alert, Button, Empty, Flexbox, Skeleton, Switch, Text, TextArea, toast } from '@lobehub/ui';
import { PageHeader } from '@lobehub/ui/dashboard';
import { Action, api, ApiError, call, DialogAction, type Schemas, text, useCan, useLanguage, useT } from '@nuevos/ui';
import { Pencil, Trash2 } from 'lucide-react';
import { useState } from 'react';
import useSWR from 'swr';

type MemoryItem = Schemas['MemoriesMemory'];

const reason = (e: unknown) => (e instanceof ApiError ? e.message : text('system', 'errors.internal'));

function Editor({ memory, onDone }: { memory?: MemoryItem; onDone: () => void }) {
  const t = useT('memory');
  const [draft, setDraft] = useState(memory?.text ?? '');
  const count = [...draft.trim()].length;
  const send = async () => {
    const body = { text: draft.trim() };
    if (memory) await call(api.PUT('/v1/memory/items/{id}', { body, params: { path: { id: memory.id } } }));
    else await call(api.POST('/v1/memory/items', { body }));
    onDone();
  };
  return (
    <DialogAction
      do={send}
      icon={memory ? Pencil : undefined}
      label={t(memory ? 'edit' : 'add')}
      needs="memory:write"
      onOpen={() => setDraft(memory?.text ?? '')}
      ready={count >= 1 && count <= 500}
      submit={text('system', 'save')}
      success={t('saved')}
      title={t(memory ? 'edit' : 'add')}
    >
      <Flexbox gap={8}>
        <TextArea autoSize={{ maxRows: 8, minRows: 3 }} label={t('text')} onChange={(e) => setDraft(e.target.value)} placeholder={t('text.example')} value={draft} />
        {count > 500 && <Text type="danger">{t('error.too_long')}</Text>}
      </Flexbox>
    </DialogAction>
  );
}

function Failed({ error, retry }: { error: unknown; retry: () => void }) {
  return (
    <Flexbox gap={12}>
      <Alert title={reason(error)} type="error" />
      <Flexbox>
        <Button onClick={retry}>{text('system', 'retry')}</Button>
      </Flexbox>
    </Flexbox>
  );
}

export default function Memory() {
  const t = useT('memory');
  const language = useLanguage();
  const canWrite = useCan('memory:write');
  const [busy, setBusy] = useState(false);
  const settings = useSWR('memory/settings', () => call(api.GET('/v1/memory/settings')));
  const items = useSWR('memory/items', () => call(api.GET('/v1/memory/items', { params: { query: { page: 1, size: 200 } } })));
  const reload = () => void items.mutate();
  const at = (time: string) => new Intl.DateTimeFormat(language, { dateStyle: 'medium', timeStyle: 'short' }).format(new Date(time));

  const toggle = async (enabled: boolean) => {
    setBusy(true);
    try {
      await call(api.PUT('/v1/memory/settings', { body: { enabled } }));
      await settings.mutate();
      toast.success(t('saved'));
    } catch (e) {
      toast.error(reason(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <PageHeader title={t('title')} />
      <Flexbox gap={24} style={{ marginBlockStart: 24, maxWidth: 820 }}>
        {settings.error ? (
          <Failed error={settings.error} retry={() => void settings.mutate()} />
        ) : !settings.data ? (
          <Skeleton />
        ) : (
          <Flexbox align="center" gap={16} horizontal justify="space-between">
            <Flexbox gap={4} style={{ minWidth: 0 }}>
              <Text weight={500}>{t('enabled')}</Text>
              <Text type="secondary">{t('enabled.description')}</Text>
            </Flexbox>
            <Switch aria-label={t('enabled')} checked={settings.data.enabled} disabled={!canWrite || busy} onChange={(checked) => void toggle(checked)} />
          </Flexbox>
        )}

        <Flexbox gap={12}>
          <Flexbox align="center" gap={12} horizontal justify="space-between">
            <Text weight={500}>{t('list')}</Text>
            <Flexbox gap={8} horizontal>
              <Editor onDone={reload} />
              {items.data && items.data.total > 0 && (
                <Action
                  confirm={{ content: t('deleteAll.content'), title: t('deleteAll.title') }}
                  danger
                  do={async () => {
                    await call(api.DELETE('/v1/memory/items'));
                    reload();
                  }}
                  label={t('deleteAll')}
                  needs="memory:write"
                  success={t('deletedAll')}
                />
              )}
            </Flexbox>
          </Flexbox>

          {items.error ? (
            <Failed error={items.error} retry={() => void items.mutate()} />
          ) : !items.data ? (
            <Skeleton />
          ) : items.data.total === 0 ? (
            <Empty description={t('empty')} />
          ) : (
            <Flexbox gap={12}>
              {items.data.items.map((memory) => (
                <Flexbox align="center" gap={12} horizontal key={memory.id}>
                  <Flexbox flex={1} gap={4} style={{ minWidth: 0 }}>
                    <Text>{memory.text}</Text>
                    <Text type="secondary">{at(memory.updated_at)}</Text>
                  </Flexbox>
                  <Editor key={memory.text} memory={memory} onDone={reload} />
                  <Action
                    confirm={{ content: t('delete.content'), title: t('delete.title') }}
                    danger
                    do={async () => {
                      await call(api.DELETE('/v1/memory/items/{id}', { params: { path: { id: memory.id } } }));
                      reload();
                    }}
                    icon={Trash2}
                    label={text('system', 'delete')}
                    needs="memory:write"
                    success={t('deleted')}
                  />
                </Flexbox>
              ))}
            </Flexbox>
          )}
        </Flexbox>
      </Flexbox>
    </>
  );
}
