import { Action, api, call, ListPage, UploadAction, text, useT } from '@nuevos/ui';
import { Trash2 } from 'lucide-react';

const upload = (file: File) =>
  call(
    api.PUT('/v1/knowledge/files/{id}', {
      body: file as unknown as string,
      bodySerializer: (b) => b,
      headers: { 'Content-Type': file.name.endsWith('.md') ? 'text/markdown' : 'text/plain' },
      params: { path: { id: crypto.randomUUID() }, query: { collection: 'default', title: file.name } },
    }),
  );

export default function Files() {
  const t = useT('knowledge');
  return (
    <ListPage
      actions={(reload) => <UploadAction accept=".txt,.md" do={upload} label={t('upload')} needs="knowledge:write" onDone={reload} success={t('uploaded')} />}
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
          width: 140,
        },
        { dataIndex: 'updated_at', title: t('updated'), valueType: 'dateTime', width: 200 },
      ]}
      description={t('description')}
      load={(q) => call(api.GET('/v1/knowledge/files', { params: { query: q } }))}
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
      title={t('title')}
    />
  );
}
