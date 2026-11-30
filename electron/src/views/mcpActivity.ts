import { h } from '../lib/dom';
import { t } from '../lib/i18n';

/** A redacted completion record from an inbound aisai-mcp call. */
export interface MCPToolActivity {
  at: string;
  tool: string;
  ok: boolean;
  resultBytes: number;
}

export function createMCPActivityPanel(load: () => Promise<{ entries: MCPToolActivity[] }>): {
  element: HTMLElement;
  refresh: () => Promise<void>;
} {
  const refreshButton = h('button', { class: 'tiny', type: 'button' }, t('settings.mcpActivityRefresh'));
  const status = h('p', { class: 'pref-hint', role: 'status' });
  const list = h('ol', { class: 'mcp-activity-list', hidden: true });
  const element = h('section', { id: 'mcp-activity', class: 'pref-group' },
    h('div', { class: 'row' }, h('h4', { text: t('settings.mcpActivityTitle') }), refreshButton),
    status,
    list,
  );

  const refresh = async (): Promise<void> => {
    if (refreshButton.disabled) return;
    refreshButton.disabled = true;
    try {
      const { entries } = await load();
      list.replaceChildren(...entries.map((entry) => h('li', { class: 'row' },
        h('code', { text: entry.tool }),
        h('span', { class: `badge ${entry.ok ? 'ok' : 'bad'}`, text: t(entry.ok ? 'settings.mcpActivitySucceeded' : 'settings.mcpActivityFailed') }),
        h('span', { class: 'muted', text: t('settings.mcpActivityResultSize', { bytes: entry.resultBytes }) }),
        h('time', { datetime: entry.at, class: 'muted', text: new Date(entry.at).toLocaleString() }),
      )));
      list.hidden = entries.length === 0;
      status.textContent = entries.length ? '' : t('settings.mcpActivityEmpty');
    } catch {
      status.textContent = t('settings.mcpActivityUnavailable');
    } finally {
      refreshButton.disabled = false;
    }
  };
  refreshButton.addEventListener('click', () => void refresh());
  return { element, refresh };
}
