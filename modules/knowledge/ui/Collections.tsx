import { Alert, Button, createStaticStyles, Empty, Flexbox, Input, Text } from '@lobehub/ui';
import { PageHeader, PageLoading } from '@lobehub/ui/dashboard';
import { api, call, DialogAction, text, useCan, useSignal, useT, type Schemas } from '@nuevos/ui';
import { useState } from 'react';
import { useNavigate } from 'react-router';
import useSWR from 'swr';

const styles = createStaticStyles(({ css, cssVar }) => ({
  card: css`
    box-sizing: border-box; min-width: 0; padding: 16px; border: 1px solid ${cssVar.colorBorderSecondary};
    border-radius: ${cssVar.borderRadiusLG}; background: ${cssVar.colorBgContainer}; cursor: pointer;
    &:hover { border-color: ${cssVar.colorBorder}; }
  `,
  grid: css`
    display: grid; gap: 12px;
    grid-template-columns: repeat(auto-fill, minmax(min(300px, 100%), 1fr));
  `,
}));

export type Collection = Schemas['FilesCollection'];

const characters = (s: string) => [...s].length;

/** The dialog for a new knowledge base, or for renaming the given one. */
export function CollectionDialog({ collection, onDone }: { collection?: Collection; onDone?: () => void }) {
  const t = useT('knowledge');
  const [name, setName] = useState(collection?.name ?? '');
  const [description, setDescription] = useState(collection?.description ?? '');
  const isNew = !collection;
  const can = useCan('knowledge:write', collection?.created_by);
  if (!can) return null;
  return (
    <DialogAction
      do={async () => {
        await call(
          api.PUT('/v1/knowledge/collections/{id}', {
            body: { description: description.trim(), name: name.trim() },
            params: { path: { id: collection?.id ?? crypto.randomUUID() } },
          }),
        );
        onDone?.();
      }}
      label={isNew ? t('collections.new') : t('collections.rename')}
      needs="knowledge:write"
      onOpen={() => {
        setName(collection?.name ?? '');
        setDescription(collection?.description ?? '');
      }}
      ready={characters(name.trim()) > 0 && characters(name.trim()) <= 50 && characters(description.trim()) <= 200}
      success={isNew ? t('collections.created') : t('collections.renamed')}
      title={isNew ? t('collections.new') : t('collections.rename')}
    >
      <Input
        autoFocus
        label={t('name')}
        onChange={(e) => setName(e.target.value)}
        placeholder={t('collections.name.placeholder')}
        value={name}
      />
      <Input
        label={t('collections.intro')}
        onChange={(e) => setDescription(e.target.value)}
        placeholder={t('collections.intro.placeholder')}
        value={description}
      />
    </DialogAction>
  );
}

export default function Collections() {
  const t = useT('knowledge');
  const navigate = useNavigate();
  const list = useSWR('/v1/knowledge/collections', () => call(api.GET('/v1/knowledge/collections')), {
    shouldRetryOnError: false,
  });
  useSignal('knowledge', () => void list.mutate());

  const items = list.data ?? [];
  const reload = () => void list.mutate();

  return (
    <>
      <PageHeader action={<CollectionDialog onDone={reload} />} description={t('description')} title={t('title')} />
      {list.error ? (
        <Alert
          action={<Button onClick={() => void list.mutate()}>{text('system', 'retry')}</Button>}
          title={list.error instanceof Error ? list.error.message : text('system', 'errors.internal')}
          type="error"
        />
      ) : !list.data ? (
        <PageLoading />
      ) : items.length === 0 ? (
        <Empty description={t('collections.empty')}>
          <CollectionDialog onDone={reload} />
        </Empty>
      ) : (
        <Flexbox className={styles.grid} gap={12} style={{ marginBlockStart: 16 }}>
          {items.map((c) => (
            <div
              className={styles.card}
              key={c.id}
              onClick={() => navigate(`/knowledge/${encodeURIComponent(c.id)}`)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') navigate(`/knowledge/${encodeURIComponent(c.id)}`);
              }}
              role="button"
              tabIndex={0}
            >
              <Flexbox gap={8}>
                <Text ellipsis strong>
                  {c.name}
                </Text>
                {c.description && (
                  <Text ellipsis type="secondary">
                    {c.description}
                  </Text>
                )}
                <Text type="secondary">
                  {t('collections.files', { count: c.files })} · {t('collections.updated')} {new Date(c.updated_at).toLocaleString()}
                </Text>
              </Flexbox>
            </div>
          ))}
        </Flexbox>
      )}
    </>
  );
}
