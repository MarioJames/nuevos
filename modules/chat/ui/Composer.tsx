import { ActionIcon, Button, createStaticStyles, DropdownMenu, Flexbox, Icon, TextArea, toast } from '@lobehub/ui';
import { ArrowUp, ChevronDown, FileText, Image as ImageIcon, Plus, ShieldCheck, Square, X } from 'lucide-react';
import { type ReactNode, useEffect, useRef, useState } from 'react';
import useSWR from 'swr';

import { getRunOptions, type FileRef, type RunOptions } from './api';
import { useT } from '@nuevos/ui';

const styles = createStaticStyles(({ css, cssVar }) => ({
  box: css`
    position: relative; z-index: 1;
    padding: 12px;
    border: 1px solid ${cssVar.colorBorderSecondary}; border-radius: 16px;
    background: ${cssVar.colorBgContainer};
    box-shadow: 0 2px 6px color-mix(in srgb, ${cssVar.colorText} 6%, transparent), 0 8px 28px -4px color-mix(in srgb, ${cssVar.colorText} 8%, transparent);
    &:focus-within { border-color: ${cssVar.colorPrimaryBorder}; }
  `,
  chip: css`
    display: inline-flex; gap: 6px; align-items: center; max-width: 100%;
    height: 32px; padding-inline: 12px; border-radius: 8px;
    font-size: 13px; color: ${cssVar.colorTextSecondary}; background: ${cssVar.colorFillTertiary};
    > span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
    > img { width: 20px; height: 20px; border-radius: 4px; object-fit: cover; }
    > button { display: inline-flex; padding: 0; border: 0; color: inherit; background: none; cursor: pointer; }
    > button:hover { color: ${cssVar.colorText}; }
  `,
  chipFailed: css`color: ${cssVar.colorError};`,
  choice: css`
    cursor: pointer; display: inline-flex; gap: 6px; align-items: center;
    height: 28px; padding: 0 8px; border: 0; border-radius: 8px;
    font: inherit; font-size: 14px; color: ${cssVar.colorTextTertiary}; background: transparent;
    &:hover { color: ${cssVar.colorText}; background: ${cssVar.colorFillTertiary}; }
    &:disabled { cursor: default; &:hover { color: ${cssVar.colorTextTertiary}; background: transparent; } }
  `,
  dock: css`
    display: flex; gap: 8px; align-items: center;
    margin: -20px 24px 0; padding: 26px 12px 6px; border-radius: 0 0 16px 16px;
    background: ${cssVar.colorFillQuaternary};
  `,
  warn: css`color: ${cssVar.colorWarning}; font-size: 13px; margin-block-start: 8px;`,
  error: css`color: ${cssVar.colorError}; font-size: 13px; margin-block-start: 8px;`,
}));

export const Choice = ({ children, icon, onClick, title }: { children: ReactNode; icon?: ReactNode; onClick?: () => void; title?: string }) => (
  <button className={styles.choice} onClick={onClick} title={title} type="button">
    {icon}
    {children}
  </button>
);

export const fileUrl = (id: string) => `/v1/runs/files/${id}`;

/** A file as a chip. Without `onRemove` it downloads the file. */
export function FileChip({ file, onRemove }: { file: FileRef; onRemove?: () => void }) {
  const t = useT('chat');
  const image = file.type.startsWith('image/');
  const inner = (
    <>
      {image ? <img alt="" src={fileUrl(file.id)} /> : <Icon icon={file.type.startsWith('image/') ? ImageIcon : FileText} size={14} />}
      <span>{file.name}</span>
      {onRemove && (
        <button aria-label={t('remove.file', { name: file.name })} onClick={onRemove} type="button">
          <Icon icon={X} size={13} />
        </button>
      )}
    </>
  );
  return onRemove ? (
    <span className={styles.chip}>{inner}</span>
  ) : (
    <a className={styles.chip} download={file.name} href={fileUrl(file.id)} style={{ textDecoration: 'none' }}>
      {inner}
    </a>
  );
}

export interface SendInfo {
  approve?: string;
  effort?: string;
  files: FileRef[];
  message: string;
  model: string;
}

/** The choices that a message is sent with. An empty `approve` acts without asking. */
export interface Settings {
  approve: string;
  effort?: string;
  model: string;
}

interface Att {
  key: string;
  name: string;
  progress: number;
  ref?: FileRef;
  state: 'failed' | 'ready' | 'uploading';
  type: string;
}

const MODEL_KEY = 'nuevos-chat-model';
const APPROVE_KEY = 'nuevos-chat-approve';
const EFFORT_KEY = 'nuevos.effort';
const stored = (key: string) => {
  try {
    return localStorage.getItem(key) ?? '';
  } catch {
    return '';
  }
};
const storedEffort = () => {
  const value = stored(EFFORT_KEY);
  return value === 'low' || value === 'medium' || value === 'high' ? value : '';
};
/** Pictures get the size that models look at, so that a long conversation stays small. */
async function shrink(file: File): Promise<File> {
  if (!['image/jpeg', 'image/png', 'image/webp'].includes(file.type)) return file;
  const picture = await createImageBitmap(file).catch(() => undefined);
  const scale = picture ? 2048 / Math.max(picture.width, picture.height) : 1;
  if (!picture || (scale >= 1 && file.size < 2_000_000)) return file;
  const canvas = document.createElement('canvas');
  canvas.width = Math.round(picture.width * Math.min(scale, 1));
  canvas.height = Math.round(picture.height * Math.min(scale, 1));
  canvas.getContext('2d')?.drawImage(picture, 0, 0, canvas.width, canvas.height);
  const type = file.type === 'image/jpeg' ? file.type : 'image/webp';
  const blob = await new Promise<Blob | null>((done) => canvas.toBlob(done, type, 0.88));
  return blob && blob.size < file.size ? new File([blob], file.name, { type: blob.type }) : file;
}

const store = (key: string, value: string) => {
  try {
    localStorage.setItem(key, value);
  } catch {}
};

async function upload(att: Att, file: File, patch: (key: string, change: Partial<Att>) => void): Promise<void> {
  const body = new FormData();
  body.append('file', await shrink(file));
  const xhr = new XMLHttpRequest();
  xhr.open('POST', '/v1/runs/files');
  xhr.upload.onprogress = (e) => {
    if (e.lengthComputable) patch(att.key, { progress: Math.round((e.loaded * 100) / e.total) });
  };
  xhr.onload = () => {
    try {
      const parsed = JSON.parse(xhr.responseText) as FileRef;
      if (xhr.status >= 200 && xhr.status < 300 && parsed.id) {
        patch(att.key, { progress: 100, ref: parsed, state: 'ready' });
        return;
      }
    } catch {}
    patch(att.key, { state: 'failed' });
  };
  xhr.onerror = () => patch(att.key, { state: 'failed' });
  xhr.send(body);
}

export default function Composer({
  changes,
  blocked,
  dock,
  external = false,
  files,
  onSend,
  onStop,
  onText,
  placeholder,
  rows = 2,
  running = false,
  settings,
  text,
}: {
  /** The run waits for something else first. */
  blocked?: boolean;
  /** The assistant can use plugins that change something outside of the conversation, so there is something to ask about. */
  changes?: boolean;
  dock?: ReactNode;
  /** The assistant runs a program on a computer; model and effort do not apply to it. */
  external?: boolean;
  /** Files of a message that is written again. */
  files?: FileRef[];
  onSend: (info: SendInfo) => Promise<void>;
  onStop?: () => Promise<void>;
  onText: (value: string) => void;
  placeholder: string;
  rows?: number;
  running?: boolean;
  /** What is used already. Without it the choice of last time counts. */
  settings?: Partial<Settings>;
  text: string;
}) {
  const t = useT('chat');
  const options = useSWR<RunOptions>('chat/options', getRunOptions, { shouldRetryOnError: false });
  const models = options.data?.models ?? [];
  const [picked, setPicked] = useState<Partial<Settings>>({});
  const remembered = models.find((m) => m.name === stored(MODEL_KEY))?.name;
  const model = picked.model ?? (settings?.model || remembered || models[0]?.name || '');
  const approve = picked.approve ?? settings?.approve ?? stored(APPROVE_KEY);
  const effort = picked.effort ?? settings?.effort ?? storedEffort();
  const [atts, setAtts] = useState<Att[]>([]);
  const [busy, setBusy] = useState(false);
  const [sendError, setSendError] = useState('');
  const picker = useRef<HTMLInputElement>(null);

  useEffect(() => setPicked({}), [settings?.model, settings?.approve, settings?.effort]);
  useEffect(() => {
    setAtts((files ?? []).map((f) => ({ key: f.id, name: f.name, progress: 100, ref: f, state: 'ready', type: f.type })));
  }, [files]);
  useEffect(() => setSendError(''), [text]);

  const patch = (key: string, change: Partial<Att>) => setAtts((prev) => prev.map((a) => (a.key === key ? { ...a, ...change } : a)));

  const addFiles = (list: FileList | File[]) => {
    const files = [...list];
    if (!files.length) return;
    const fresh: Att[] = files.map((file, i) => ({
      key: `${Date.now()}-${i}-${file.name}`,
      name: file.name,
      progress: 0,
      state: 'uploading',
      type: file.type,
    }));
    setAtts((prev) => [...prev, ...fresh]);
    fresh.forEach((att, i) => void upload(att, files[i], patch));
  };

  const ready = atts.filter((a) => a.state === 'ready' && a.ref).map((a) => a.ref!);
  const uploading = atts.some((a) => a.state === 'uploading');
  const failed = atts.filter((a) => a.state === 'failed');
  const hasImage = atts.some((a) => a.state !== 'failed' && a.type.startsWith('image/'));
  const imageBlocked = hasImage && !!model && models.length > 0 && !(models.find((m) => m.name === model)?.images ?? false);
  const hasText = text.trim().length > 0;
  const showStop = running && onStop && !hasText && ready.length === 0;
  const canSend = (hasText || ready.length > 0) && !uploading && !failed.length && !imageBlocked && !busy && !blocked;

  const chooseModel = (next: string) => {
    setPicked((p) => ({ ...p, model: next }));
    store(MODEL_KEY, next);
  };
  const chooseApprove = (next: string) => {
    setPicked((p) => ({ ...p, approve: next }));
    store(APPROVE_KEY, next);
  };
  const chooseEffort = (next: string) => {
    setPicked((p) => ({ ...p, effort: next }));
    store(EFFORT_KEY, next);
  };
  const effortLabel = (value: string) =>
    value === 'low' ? t('effort.low') : value === 'medium' ? t('effort.medium') : value === 'high' ? t('effort.high') : t('effort.default');

  const send = async () => {
    if (!canSend) return;
    setBusy(true);
    setSendError('');
    try {
      await onSend({
        approve: approve || undefined,
        effort: external ? undefined : effort || undefined,
        files: ready,
        message: text,
        model: external ? '' : model,
      });
      onText('');
      setAtts([]);
    } catch (e) {
      setSendError(e instanceof Error ? e.message : t('load.failed'));
    } finally {
      setBusy(false);
    }
  };

  const stop = async () => {
    if (!onStop) return;
    setBusy(true);
    try {
      await onStop();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : t('load.failed'));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div
      onDragOver={(e) => e.preventDefault()}
      onDrop={(e) => {
        e.preventDefault();
        if (e.dataTransfer.files.length) addFiles(e.dataTransfer.files);
      }}
      onPaste={(e) => {
        if (e.clipboardData.files.length) {
          e.preventDefault();
          addFiles(e.clipboardData.files);
        }
      }}
    >
      <div className={styles.box}>
        <TextArea
          autoSize={{ maxRows: 8, minRows: rows }}
          onChange={(e) => onText(e.target.value)}
          onKeyDown={(e) => {
            const native = e.nativeEvent as KeyboardEvent;
            if (e.key === 'Enter' && !e.shiftKey && !native.isComposing && e.keyCode !== 229) {
              e.preventDefault();
              if (!showStop) void send();
            }
          }}
          placeholder={placeholder}
          style={{ padding: 0 }}
          value={text}
          variant="borderless"
        />
        {atts.length > 0 && (
          <Flexbox gap={8} horizontal style={{ flexWrap: 'wrap', marginBlockStart: 8 }}>
            {atts.map((a) => (
              <span className={`${styles.chip} ${a.state === 'failed' ? styles.chipFailed : ''}`} key={a.key} title={a.state === 'failed' ? t('upload.failed', { name: a.name }) : a.name}>
                {a.type.startsWith('image/') && a.ref ? <img alt="" src={fileUrl(a.ref.id)} /> : <Icon icon={a.type.startsWith('image/') ? ImageIcon : FileText} size={14} />}
                <span>{a.name}</span>
                {a.state === 'uploading' && <span>{a.progress}%</span>}
                <button aria-label={t('remove.file', { name: a.name })} onClick={() => setAtts((prev) => prev.filter((x) => x.key !== a.key))} type="button">
                  <Icon icon={X} size={13} />
                </button>
              </span>
            ))}
          </Flexbox>
        )}
        {imageBlocked && <div className={styles.warn}>{t('image.needs.model')}</div>}
        {failed.length > 0 && <div className={styles.warn}>{failed.map((a) => t('upload.failed', { name: a.name })).join(' ')}</div>}
        {sendError && (
          <div className={styles.error} role="alert">
            {sendError}
          </div>
        )}
        <input
          hidden
          multiple
          onChange={(e) => {
            if (e.target.files) addFiles(e.target.files);
            e.target.value = '';
          }}
          ref={picker}
          type="file"
        />
        <Flexbox align="center" gap={4} horizontal justify="space-between" style={{ marginBlockStart: 8 }}>
          <Flexbox align="center" gap={4} horizontal>
            <ActionIcon icon={Plus} onClick={() => picker.current?.click()} title={t('add.files')} />
            {changes && (
              <DropdownMenu
                items={[
                  { key: 'changes', label: t(external ? 'approve.changes.external' : 'approve.changes'), onClick: () => chooseApprove('changes') },
                  { key: 'direct', label: t('approve.direct'), onClick: () => chooseApprove('') },
                ]}
              >
                <Choice icon={<Icon icon={ShieldCheck} size={16} />} title={t('approve.title')}>
                  {approve ? t(external ? 'approve.changes.external' : 'approve.changes') : t('approve.direct')}
                </Choice>
              </DropdownMenu>
            )}
          </Flexbox>
          <Flexbox align="center" gap={8} horizontal>
            {!external && (
              <>
                <DropdownMenu
                  items={[
                    { key: 'default', label: t('effort.default'), onClick: () => chooseEffort('') },
                    { key: 'low', label: t('effort.low'), onClick: () => chooseEffort('low') },
                    { key: 'medium', label: t('effort.medium'), onClick: () => chooseEffort('medium') },
                    { key: 'high', label: t('effort.high'), onClick: () => chooseEffort('high') },
                  ]}
                >
                  <Choice title={t('effort.title')}>
                    {effortLabel(effort)} <Icon icon={ChevronDown} size={14} />
                  </Choice>
                </DropdownMenu>
                <DropdownMenu
                  items={
                    models.length
                      ? models.map((m) => ({ key: m.name, label: m.name, onClick: () => chooseModel(m.name) }))
                      : [{ key: 'none', label: t('model.none') }]
                  }
                >
                  <Choice title={t('model')}>
                    {model || t('model.none')} <Icon icon={ChevronDown} size={14} />
                  </Choice>
                </DropdownMenu>
              </>
            )}
            {showStop ? (
              <Button aria-label={t('stop')} icon={Square} loading={busy} onClick={() => void stop()} shape="circle" title={t('stop')} type="primary" />
            ) : (
              <Button
                aria-label={t('send')}
                disabled={!canSend}
                icon={ArrowUp}
                loading={busy}
                onClick={() => void send()}
                shape="circle"
                title={t('send')}
                type="primary"
              />
            )}
          </Flexbox>
        </Flexbox>
      </div>
      {dock && <div className={styles.dock}>{dock}</div>}
    </div>
  );
}
