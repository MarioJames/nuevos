import { Flexbox, Text } from '@lobehub/ui';
import { Action, api, call, ListPage, type Schemas, UploadAction, text, useCan, useSignal, useT } from '@nuevos/ui';
import { Trash2 } from 'lucide-react';
import { Link, useNavigate, useParams } from 'react-router';
import useSWR from 'swr';

import { CollectionDialog, type Collection } from './Collections';

const failureKey = (code?: string): 'error.no_text' | 'error.unsupported_type' | 'error.unreadable' | 'error.generic' =>
  code === 'no_text' || code === 'unsupported_type' || code === 'unreadable' ? `error.${code}` : 'error.generic';

export default function Files() {
  const t = useT('knowledge');
  const navigate = useNavigate();
  const { collection: rawCollection } = useParams();
  const collection = rawCollection ?? '';
  const list = useSWR('/v1/knowledge/collections', () => call(api.GET('/v1/knowledge/collections')), {
    shouldRetryOnError: false,
  });
  useSignal('knowledge', () => void list.mutate());
  const current: Collection | undefined = list.data?.find((c) => c.id === collection);
  const canWriteCollection = useCan('knowledge:write', current?.created_by);
  const canChangeCollection = Boolean(current) && canWriteCollection;

  const upload = (file: File) =>
    call(
      api.PUT('/v1/knowledge/files/{id}', {
        body: file as unknown as string,
        bodySerializer: (b) => b,
        headers: { 'Content-Type': /\.(md|markdown)$/i.test(file.name) ? 'text/markdown' : file.type || 'application/octet-stream' },
        params: { path: { id: crypto.randomUUID() }, query: { collection, title: file.name } },
      }),
    );

  const reloadCollections = () => void list.mutate();

  return (
    <Flexbox gap={12}>
      <Link to="/knowledge">
        <Text type="secondary">{t('collections.back')}</Text>
      </Link>
      <ListPage
        actions={(reload) => (
          <Flexbox align="center" gap={8} horizontal>
            {current && canChangeCollection && (
              <>
                <CollectionDialog collection={current} onDone={reloadCollections} />
                <Action
                  confirm={{ content: t('collections.delete.content'), title: t('collections.delete.title', { name: current.name }) }}
                  creator={current.created_by}
                  danger
                  do={async () => {
                    await call(api.DELETE('/v1/knowledge/collections/{id}', { params: { path: { id: current.id } } }));
                    reloadCollections();
                    navigate('/knowledge');
                  }}
                  label={text('system', 'delete')}
                  needs="knowledge:write"
                  success={t('deleted')}
                />
              </>
            )}
            {current && canChangeCollection && (
              <UploadAction accept=".txt,.md,.markdown,.pdf,.docx,.xlsx,.pptx,.doc,.xls,.ppt" do={upload} label={t('upload')} needs="knowledge:write" onDone={reload} success={t('uploaded')} />
            )}
          </Flexbox>
        )}
        columns={[
          { dataIndex: 'title', ellipsis: true, title: t('name') },
          {
            dataIndex: 'status',
            title: t('status'),
            valueEnum: {
              failed: { status: 'Error', text: t('failed') },
              processing: { status: 'Processing', text: t('processing') },
              ready: { status: 'Success', text: t('ready') },
            },
            render: (dom, f: Schemas['FilesFile']) =>
              f.status === 'failed' ? (
                <Flexbox gap={2}>
                  {dom}
                  <Text style={{ whiteSpace: 'normal' }} type="secondary">
                    {t(failureKey(f.error))}
                  </Text>
                </Flexbox>
              ) : (
                dom
              ),
            width: 240,
          },
          { dataIndex: 'updated_at', title: t('updated'), valueType: 'dateTime', width: 200 },
        ]}
        description={current?.description || t('description')}
        load={(q) => call(api.GET('/v1/knowledge/files', { params: { query: { ...q, collection } } }))}
        pending={(f) => f.status === 'processing'}
        rowActions={(f, reload) => (
          <Action
            confirm={{ content: t('delete.content'), title: t('delete.title', { name: f.title }) }}
            creator={f.created_by}
            danger
            do={() => call(api.DELETE('/v1/knowledge/files/{id}', { params: { path: { id: f.id } } })).then(reload)}
            icon={Trash2}
            label={text('system', 'delete')}
            needs="knowledge:write"
            success={t('deleted')}
          />
        )}
        rowKey="id"
        searchPlaceholder={t('search')}
        title={current?.name ?? t('title')}
      />
    </Flexbox>
  );
}
