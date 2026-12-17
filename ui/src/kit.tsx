// What pages of every module have in common. Plain components such as buttons
// and inputs come from @lobehub/ui and are not wrapped here.
import { ActionIcon, Alert, Button, type ButtonProps, confirmModal, Flexbox, Modal, toast, Upload } from '@lobehub/ui';
import { PageHeader } from '@lobehub/ui/dashboard';
import { type ProColumns, ProTable, type ProTableActionType } from '@lobehub/ui/pro-table';
import { type ReactNode, useContext, useRef, useState } from 'react';

import { ApiError } from './api';
import { text, useT } from './i18n';
import { Me } from './sdk';
import type { Permission } from './types.gen';

/**
 * `useCan('knowledge:write', file.created_by)`. Leave out the creator for things that are new.
 * The server checks again. This only hides what would fail.
 */
export const useCan = (permission: Permission, creator?: string) => {
  const { permissions, subject } = useContext(Me);
  return permissions[permission] === 'all' || (permissions[permission] === 'own' && (creator === undefined || creator === subject));
};

const reason = (e: unknown) => (e instanceof ApiError ? e.message : text('system', 'errors.internal'));

interface ActionProps {
  /** Who created the thing it changes. People who may only touch their own do not see it on others. */
  creator?: string;
  /** Asks first. Say what happens in `content`. */
  confirm?: { content: string; title: string };
  danger?: boolean;
  do: () => Promise<unknown>;
  /** An icon makes an icon button, named by `label`. */
  icon?: ButtonProps['icon'];
  label: string;
  /** Without this permission nothing is shown. */
  needs: Permission;
  /** Said when it worked. */
  success: string;
}

/** A button for one change: permission, question, progress and outcome included. */
export function Action({ confirm, creator, danger, do: run, icon, label, needs, success }: ActionProps) {
  const [busy, setBusy] = useState(false);
  if (!useCan(needs, creator)) return null;
  const go = async () => {
    setBusy(true);
    try {
      await run();
      toast.success(success);
    } catch (e) {
      toast.error(reason(e));
      throw e; // keeps the question open, so it can be tried again
    } finally {
      setBusy(false);
    }
  };
  const onClick = () =>
    confirm
      ? void confirmModal({ ...confirm, cancelText: text('system', 'cancel'), okButtonProps: { danger }, okText: label, onOk: go })
      : void go().catch(() => {});
  return icon ? (
    <ActionIcon aria-label={label} danger={danger} icon={icon} loading={busy} onClick={onClick} title={label} />
  ) : (
    <Button danger={danger} loading={busy} onClick={onClick}>
      {label}
    </Button>
  );
}

interface DialogActionProps {
  /** The fields. Their values belong to the caller. */
  children: ReactNode;
  do: () => Promise<unknown>;
  icon?: ButtonProps['icon'];
  label: string;
  needs: Permission;
  /** Sets the fields to what they should be at the start. */
  onOpen: () => void;
  /** Whether enough is filled in to try. */
  ready: boolean;
  submit?: string;
  success?: string;
  title: string;
}

/** A button that asks for input in a dialog. The dialog stays open until it worked. */
export function DialogAction({ children, do: run, icon, label, needs, onOpen, ready, submit, success, title }: DialogActionProps) {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [wrong, setWrong] = useState<unknown>();
  if (!useCan(needs)) return null;
  const show = () => {
    onOpen();
    setWrong(undefined);
    setOpen(true);
  };
  const go = async () => {
    setBusy(true);
    setWrong(undefined);
    try {
      await run();
      if (success) toast.success(success);
      setOpen(false);
    } catch (e) {
      setWrong(e);
    } finally {
      setBusy(false);
    }
  };
  return (
    <>
      {icon ? <ActionIcon aria-label={label} icon={icon} onClick={show} title={label} /> : <Button onClick={show} type="primary">{label}</Button>}
      <Modal
        cancelText={text('system', 'cancel')}
        confirmLoading={busy}
        okButtonProps={{ disabled: !ready }}
        okText={submit ?? label}
        onCancel={() => setOpen(false)}
        onOk={() => void go()}
        open={open}
        title={title}
        width={640}
      >
        <Flexbox gap={16} onChange={() => setWrong(undefined)}>
          {children}
          {wrong !== undefined && <Alert description={wrong instanceof ApiError && wrong.code === 'invalid_request' ? wrong.detail : undefined} title={reason(wrong)} type="error" />}
        </Flexbox>
      </Modal>
    </>
  );
}

interface UploadActionProps {
  accept: string;
  /** Sends one file. */
  do: (file: File) => Promise<unknown>;
  label: string;
  needs: Permission;
  onDone?: () => void;
  success: string;
}

/** Sends the chosen files and names the ones that failed. */
export function UploadAction({ accept, do: send, label, needs, onDone, success }: UploadActionProps) {
  const [busy, setBusy] = useState(false);
  if (!useCan(needs)) return null;
  const onFiles = async (files: File[]) => {
    setBusy(true);
    const results = await Promise.allSettled(files.map(send));
    setBusy(false);
    const failed = results.flatMap((r, i) => (r.status === 'rejected' ? [{ name: files[i].name, why: r.reason as unknown }] : []));
    if (failed.length < files.length) toast.success(success);
    if (failed.length > 0) {
      const { why } = failed[0];
      toast.error({ description: reason(why), title: text('system', 'upload.failed', { names: failed.map((f) => f.name).join(', ') }) });
    }
    onDone?.();
  };
  return (
    // The button inside takes focus, so the wrapper must not be a second one.
    <Upload accept={accept} disabled={busy} multiple onFiles={(f) => void onFiles(f)} role="none" tabIndex={-1}>
      <Button loading={busy} type="primary">
        {label}
      </Button>
    </Upload>
  );
}

interface ListPageProps<T> {
  /** Buttons in the page header. Call `reload` after a change. */
  actions?: (reload: () => void) => ReactNode;
  columns: ProColumns<T>[];
  description?: string;
  load: (q: { page: number; search?: string; size: number }) => Promise<{ items: T[]; total: number }>;
  /** Asks again every few seconds while this is true for a row. */
  pending?: (row: T) => boolean;
  rowActions?: (row: T, reload: () => void) => ReactNode;
  rowActionsWidth?: number;
  rowKey: keyof T & string;
  searchPlaceholder?: string;
  title: string;
}

/** A page with one list: search, pages, refresh, loading, empty and failed states. */
export function ListPage<T extends object>({ actions, columns, description, load, pending, rowActions, rowActionsWidth = 80, rowKey, searchPlaceholder, title }: ListPageProps<T>) {
  const t = useT('system');
  const table = useRef<ProTableActionType>(undefined);
  const [failed, setFailed] = useState<string>();
  const reload = () => void table.current?.reload();
  return (
    <>
      <PageHeader action={actions?.(reload)} description={description} title={title} />
      <ProTable<T>
        actionRef={table}
        columns={rowActions ? [...columns, { key: 'actions', render: (_, row) => rowActions(row, reload), title: t('actions'), valueType: 'option', width: rowActionsWidth }] : columns}
        locale={failed ? { emptyText: failed } : undefined}
        options={{ density: false, reload: true, search: searchPlaceholder ? { placeholder: searchPlaceholder } : false, setting: false }}
        polling={pending && ((rows) => (rows.some(pending) ? 2000 : 0))}
        request={async ({ current = 1, keyword, pageSize = 20 }) => {
          try {
            const { items, total } = await load({ page: current, search: keyword, size: pageSize });
            setFailed(undefined);
            return { data: items, success: true, total };
          } catch (e) {
            setFailed(reason(e));
            return { data: [], success: false, total: 0 };
          }
        }}
        rowKey={rowKey}
        search={false}
        variant="outlined"
      />
    </>
  );
}
