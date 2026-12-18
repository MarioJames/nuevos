import { Switch, toast } from '@lobehub/ui';
import { api, ApiError, call, Mark, MARK_COLORS, text, useCan, useT } from '@nuevos/ui';
import { useState } from 'react';

import type { Plugin } from './installed';

const color = (name: string) =>
  MARK_COLORS[[...name].reduce((sum, ch) => sum + ch.charCodeAt(0), 0) % MARK_COLORS.length];

export function PluginMark({ plugin, size }: { plugin: Plugin; size: number }) {
  return (
    <Mark color={color(plugin.name)} size={size}>
      {[...(plugin.title || plugin.name)][0] ?? '?'}
    </Mark>
  );
}

/** The switch of a plugin. The company decides about its own plugins in the configuration; a built-in plugin can be switched on or off here. */
export function Enabled({ onDone, plugin }: { onDone: () => Promise<void>; plugin: Plugin }) {
  const t = useT('plugins');
  const can = useCan('plugins:manage');
  const [next, setNext] = useState<boolean>();
  const toggle = async (enabled: boolean) => {
    setNext(enabled);
    try {
      await call(api.PATCH('/v1/plugins/items/{name}', { body: { enabled }, params: { path: { name: plugin.name } } }));
      await onDone();
    } catch (e) {
      toast.error(e instanceof ApiError ? e.message : text('system', 'errors.internal'));
    } finally {
      setNext(undefined);
    }
  };
  if (!can) return null;
  return (
    <Switch
      checked={next ?? plugin.enabled}
      disabled={plugin.company && !plugin.builtin}
      loading={next !== undefined}
      onChange={(enabled) => void toggle(enabled)}
      title={t('enabled')}
    />
  );
}
