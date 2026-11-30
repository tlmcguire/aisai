import { plainText, t, type MessageKey } from '../lib/i18n';
import type { AisaiBridge, BackendStatus, MenuCommand, UpdateStatus } from './bridge';
import type { Event } from './types';

interface TauriRuntime {
  core: { invoke<T>(command: string, args?: Record<string, unknown>): Promise<T> };
  event: { listen<T>(event: string, handler: (event: { payload: T }) => void): Promise<() => void> };
}

declare global {
  interface Window {
    __TAURI__?: TauriRuntime;
  }
}

const RELEASES = 'https://github.com/tlmcguire/aisai/releases/latest';
const MENU: Record<string, MessageKey> = {
  about: 'menu.about',
  edit: 'menu.edit',
  file: 'menu.file',
  'export-html': 'menu.exportHtml',
  'export-pdf': 'menu.exportPdf',
  'open-folder': 'menu.openFolder',
  redo: 'menu.redo',
  save: 'menu.save',
  settings: 'menu.settings',
  shortcuts: 'menu.keyboardShortcuts',
  tutorials: 'menu.tutorials',
  undo: 'menu.undo',
};

/** Install the same narrow bridge used by the Electron renderer. */
export async function initTauriBridge(): Promise<void> {
  const runtime = window.__TAURI__;
  if (!runtime || window.aisai) return;
  const { invoke } = runtime.core;
  let active = true;
  let onEvent: ((event: Event) => void) | undefined;
  let status: BackendStatus = { state: 'starting', mode: 'mock', message: 'Starting the AISAI backend' };
  const statusListeners = new Set<(status: BackendStatus) => void>();
  const menuListeners = new Set<(command: MenuCommand) => void>();
  const updateListeners = new Set<(status: UpdateStatus) => void>();
  let updater: UpdateStatus = { state: 'idle' };
  let shortcuts: Record<string, string> = {};
  const setMenu = (): Promise<void> => invoke('aisai_set_menu', {
    shortcuts, labels: Object.fromEntries(Object.entries(MENU).map(([id, key]) => [id, plainText(t(key))])),
  });
  const openReleasePage = (): Promise<void> => invoke('aisai_open_external', { url: RELEASES });

  const bridge: AisaiBridge = {
    getMode: () => status.mode,
    getStatus: () => status,
    onBackendStatus(listener) {
      statusListeners.add(listener);
      listener(status);
      return () => statusListeners.delete(listener);
    },
    http: (method, path, body) => invoke('aisai_http', { method, path, body }),
    connectEvents(listener) {
      active = true;
      onEvent = listener;
    },
    disconnect() {
      active = false;
      onEvent = undefined;
    },
    // The sidecar pipe is private to this window and delivers every event.
    send() {},
    chooseFolder: () => invoke('aisai_folder_choose'),
    // This host receives native window drops instead of DOM File objects.
    folderFromDrop: async () => null,
    providerKeyStatus: (kind) => invoke('aisai_secret_has', { kind }),
    forgetProviderKey: (kind) => invoke('aisai_secret_forget', { kind }),
    async exportPdf(html) {
      await invoke('aisai_print_report', { html });
      // The OS print dialog owns the save path and the cancellation result.
      return { saved: false };
    },
    async showInFolder() {},
    openExternal: (url) => invoke('aisai_open_external', { url }),
    onMenuCommand(listener) {
      menuListeners.add(listener);
      return () => menuListeners.delete(listener);
    },
    setMenuShortcuts(next) {
      shortcuts = next;
      return setMenu();
    },
    setLocale() {
      void setMenu().catch(console.error);
    },
    onUpdateStatus(listener) {
      updateListeners.add(listener);
      listener(updater);
      return () => updateListeners.delete(listener);
    },
    checkForUpdates: () => invoke('aisai_update_check'),
    installUpdate: () => invoke('aisai_update_install'),
    openReleasePage,
  };
  window.aisai = bridge;
  try {
    await Promise.all([
      runtime.event.listen<BackendStatus>('aisai://status', ({ payload }) => {
        status = payload;
        for (const listener of statusListeners) listener(status);
      }),
      runtime.event.listen<Event>('aisai://event', ({ payload }) => {
        if (active) onEvent?.(payload);
      }),
      runtime.event.listen<UpdateStatus>('aisai://update', ({ payload }) => {
        updater = payload;
        for (const listener of updateListeners) listener(updater);
      }),
      runtime.event.listen<MenuCommand>('aisai://menu', ({ payload }) => {
        for (const listener of menuListeners) listener(payload);
      }),
      runtime.event.listen<string | null>('aisai://folder-drop', ({ payload }) => {
        window.dispatchEvent(new CustomEvent('aisai:native-folder-drop', { detail: payload }));
      }),
    ]);
    const observed = status;
    const initial = await invoke<BackendStatus>('aisai_status_get');
    if (status === observed) status = initial;
  } catch (error: unknown) {
    console.error('Could not initialize desktop IPC', error);
    status = { state: 'error', mode: 'mock', message: 'Could not connect to the AISAI desktop host' };
  }
}
