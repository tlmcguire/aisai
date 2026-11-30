/**
 * The toolbar, which is also the window's title bar: the package picker,
 * Pull, Open folder, the two scans, the chip naming the project being
 * inspected, and at the right edge (always in view) the update notice, the
 * model server status, the terminal and Settings. It wraps onto a second row
 * in a narrow window instead of hiding anything. Dropping a folder on the
 * window audits it.
 */

import type { AppController } from '../app';
import type { UpdateStatus } from '../api/bridge';
import type { ProviderInfo } from '../api/types';
import { h } from '../lib/dom';
import { icon } from '../lib/icons';
import { joinMessages, t, tn } from '../lib/i18n';
import { brandMark } from '../lib/logo';
import { isMac } from '../lib/shortcuts';
import { useAuditStore } from '../state/audit';
import { selectProblemCounts, useProblemsStore } from '../state/problems';
import { useUiStore } from '../state/ui';
import { createPackagePicker } from './packagePicker';
import { providerLabel } from './settingsDialog';

/** Toggle a button into its busy state (spinner + disabled). */
export function setBusy(button: HTMLButtonElement, busy: boolean, label?: string): void {
  button.disabled = busy;
  button.classList.toggle('btn-busy', busy);
  const existing = button.querySelector('.spinner');
  if (busy && !existing) {
    button.prepend(h('span', { class: 'spinner', 'aria-hidden': 'true' }));
  } else if (!busy && existing) {
    existing.remove();
  }
  if (label) {
    const text = button.querySelector('.btn-label');
    if (text) text.textContent = label;
  }
}

function button(label: string, className = ''): HTMLButtonElement {
  return h('button', { class: className, type: 'button' }, h('span', { class: 'btn-label', text: label }));
}

export interface Toolbar {
  element: HTMLElement;
  refreshProviders: () => void;
  dispose: () => void;
}

export function createToolbar(controller: AppController, container: HTMLElement): Toolbar {
  const picker = createPackagePicker(controller);
  const brand = h('div', { class: 'brand', 'data-tauri-drag-region': '' }, brandMark(), h('span', { class: 'brand-name', text: 'aisai' }));

  // The project being inspected, always visible: name, version and where it came from.
  const projectLabel = h('span', { class: 'project-label', text: t('toolbar.inspecting') });
  const projectName = h('strong', { class: 'project-name', text: '' });
  const projectMeta = h('span', { class: 'project-meta', text: '' });
  const projectChip = h('div', { class: 'project-chip', hidden: true, role: 'status', 'aria-live': 'polite' }, projectLabel, projectName, projectMeta);
  projectChip.addEventListener('click', () => {
    if (projectChip.classList.contains('is-deleted')) document.getElementById('package-input')?.focus();
  });

  const scanButton = button(t('toolbar.pull'), 'primary');
  scanButton.title = t('toolbar.pullTitle');
  // data-tour marks the controls the tutorials point at (views/tutorials.ts).
  scanButton.dataset.tour = 'pull';
  const folderButton = button(t('toolbar.openFolder'));
  folderButton.dataset.tour = 'open-folder';
  folderButton.title = t('toolbar.openFolderTitle', { shortcut: isMac() ? '⌘O' : 'Ctrl+O' });
  const staticButton = button(t('toolbar.staticScan'));
  staticButton.title = t('toolbar.staticScanTitle');
  staticButton.dataset.tour = 'static-scan';
  staticButton.setAttribute('aria-keyshortcuts', isMac() ? 'Meta+Shift+S' : 'Control+Shift+S');
  const scanOptionsButton = h('button', {
    class: 'ghost icon',
    type: 'button',
    title: t('toolbar.staticScanOptions'),
    'aria-label': t('toolbar.staticScanOptions'),
    'aria-haspopup': 'dialog',
    disabled: true,
  }, icon('chevron-down'));
  const scanOptions = h('dialog', { class: 'confirm-dialog', 'aria-label': t('toolbar.staticScanOptions') });
  const scanTools = (['bandit', 'semgrep'] as const).map((tool) => ({
    tool,
    input: h('input', { type: 'checkbox' }),
  }));
  const scanOptionsCancel = h('button', { type: 'button', class: 'tiny', onclick: () => scanOptions.close() }, t('confirm.cancel'));
  scanOptions.append(
    h('h2', { class: 'confirm-title', text: t('toolbar.staticScanOptions') }),
    h('p', { class: 'confirm-message', text: t('toolbar.staticScanExternalHint') }),
    ...scanTools.map(({ input, tool }) => h('div', { class: 'row' }, h('label', {}, input, ' ', tool === 'bandit' ? 'Bandit' : 'Semgrep'))),
    h('div', { class: 'confirm-actions' }, scanOptionsCancel,
      h('button', {
        type: 'button',
        class: 'primary tiny',
        onclick: () => {
          scanOptions.close();
          if (!staticButton.disabled) {
            void controller.runScan('sast', undefined, scanTools.filter(({ input }) => input.checked).map(({ tool }) => tool));
          }
        },
      }, t('toolbar.staticScan')),
    ),
  );
  scanOptionsButton.addEventListener('click', () => {
    for (const { input } of scanTools) input.checked = false;
    scanOptions.showModal();
    scanOptionsCancel.focus();
  });
  const llmButton = button(t('toolbar.llmScan'));
  llmButton.title = t('toolbar.llmScanTitle');
  llmButton.dataset.tour = 'llm-scan';
  const preProdButton = button(t('toolbar.preProdCheck'));
  preProdButton.title = t('toolbar.preProdCheckTitle');
  preProdButton.dataset.tour = 'preprod-check';

  const problemsBadgeBtn = h(
    'button',
    { class: 'badge problems-status-badge', type: 'button', hidden: true, title: t('toolbar.problemsStatusTitle') },
  );
  problemsBadgeBtn.addEventListener('click', () => {
    const ui = useUiStore.getState();
    ui.setBottomView('problems');
    ui.setTerminalOpen(true);
  });

  const providerChip = h('span', { class: 'provider-chips' }, h('span', { class: 'badge neutral', text: t('toolbar.checkingProvider') }));
  const mockBadge = h('span', { class: 'badge mock', text: t('toolbar.mockData'), hidden: true });
  const terminalButton = h(
    'button',
    { class: 'ghost icon', type: 'button', title: t('toolbar.terminalTitle'), 'aria-label': t('toolbar.terminal'), 'aria-pressed': 'false' },
    icon('terminal'),
  );
  terminalButton.addEventListener('click', () => {
    const ui = useUiStore.getState();
    ui.setTerminalOpen(!ui.terminalOpen);
  });
  const settingsButton = h(
    'button',
    { class: 'ghost icon', type: 'button', title: t('toolbar.settingsTitle', { shortcut: isMac() ? '⌘,' : 'Ctrl+,' }), 'aria-label': t('toolbar.settings') },
    icon('gear'),
  );
  settingsButton.dataset.tour = 'settings';
  terminalButton.dataset.tour = 'terminal';

  // The self-updater: shown only while there is something to say.
  const updateButton = h('button', { class: 'tiny update-button', type: 'button', hidden: true });
  let updateState: UpdateStatus = { state: 'idle' };
  updateButton.addEventListener('click', () => {
    if (updateState.state === 'ready') void window.aisai.installUpdate();
    else if (updateState.state === 'manual') void window.aisai.openReleasePage();
  });
  const unsubscribeUpdate = window.aisai.onUpdateStatus((status) => {
    updateState = status;
    const label: Partial<Record<UpdateStatus['state'], string>> = {
      downloading: t('toolbar.updateDownloading', { version: status.version ?? '', percent: status.percent ?? 0 }),
      ready: t('toolbar.updateReady', { version: status.version ?? t('toolbar.theNewVersion') }),
      manual: t('toolbar.updateManual', { version: status.version ?? '' }),
    };
    const text = label[status.state];
    updateButton.hidden = !text;
    updateButton.textContent = text ?? '';
    updateButton.disabled = status.state === 'downloading';
    updateButton.classList.toggle('primary', status.state === 'ready');
    updateButton.title = status.message ?? t('toolbar.updateBackgroundTitle');
  });

  picker.onScan((packageName, version, ecosystem) => {
    void controller.startAudit(packageName, version, ecosystem);
  });

  picker.onPullLink((url) => {
    void controller.startLinkAudit(url);
  });

  scanButton.addEventListener('click', () => {
    const pkg = picker.packageName();
    if (!pkg) {
      picker.promptForName();
      return;
    }
    if (picker.repoUrl()) {
      void controller.startLinkAudit(pkg);
      return;
    }
    void controller.startAudit(pkg, picker.version(), picker.ecosystem());
  });

  staticButton.addEventListener('click', () => {
    void controller.runScan('sast');
  });

  llmButton.addEventListener('click', () => {
    void controller.runScan('llm');
  });

  preProdButton.addEventListener('click', () => {
    void controller.runPreProdCheck();
  });

  folderButton.addEventListener('click', () => {
    void controller.chooseFolder();
  });

  // Ctrl/Cmd+O opens the folder dialog from anywhere in the window.
  // Dropping a folder on the window audits it.
  const hasFiles = (event: DragEvent): boolean => Boolean(event.dataTransfer?.types.includes('Files'));
  const onDragOver = (event: DragEvent): void => {
    if (!hasFiles(event)) return;
    event.preventDefault();
    document.body.classList.add('drop-target');
  };
  const onDragLeave = (event: DragEvent): void => {
    // relatedTarget is null when the pointer leaves the window.
    if (!event.relatedTarget) document.body.classList.remove('drop-target');
  };
  const onDrop = (event: DragEvent): void => {
    if (!hasFiles(event)) return;
    event.preventDefault();
    document.body.classList.remove('drop-target');
    const file = event.dataTransfer?.files[0];
    if (!file) return;
    void window.aisai
      .folderFromDrop(file)
      .then((folder) => {
        if (folder) {
          void controller.startFolderAudit(folder);
        } else {
          useAuditStore.getState().setError(t('toolbar.dropFolderNotFile'));
        }
      })
      .catch((err: unknown) => {
        useAuditStore.getState().setError(err instanceof Error ? err.message : String(err));
      });
  };
  const onNativeDrop = (event: Event): void => {
    const folder = (event as CustomEvent<string | null>).detail;
    if (folder) void controller.startFolderAudit(folder);
    else useAuditStore.getState().setError(t('toolbar.dropFolderNotFile'));
  };
  window.addEventListener('aisai:native-folder-drop', onNativeDrop);
  document.addEventListener('dragover', onDragOver);
  document.addEventListener('dragleave', onDragLeave);
  document.addEventListener('drop', onDrop);

  settingsButton.addEventListener('click', () => {
    useUiStore.getState().setSettingsOpen(true);
  });

  // Two groups: the controls, which wrap onto a second row when the window is
  // narrow, and the status and settings buttons, which always stay in view at
  // the right edge.
  container.append(
    h('div', { class: 'toolbar-main', 'data-tauri-drag-region': '' }, brand, picker.element, scanButton, folderButton, staticButton, scanOptionsButton, llmButton, preProdButton, projectChip),
    h('div', { class: 'toolbar-end', 'data-tauri-drag-region': '' }, problemsBadgeBtn, updateButton, mockBadge, providerChip, terminalButton, settingsButton),
    scanOptions,
  );

  const refreshProviders = async (): Promise<void> => {
    const providers = await controller.fetchProviders();
    providerChip.replaceChildren(...providerChips(providers));
    void controller.refreshChatModel(providers);
  };

  const showProject = (audit: ReturnType<typeof useAuditStore.getState>['current']): void => {
    projectChip.hidden = !audit;
    if (!audit) return;
    const from =
      audit.source === 'local'
        ? t('toolbar.sourceFolder')
        : audit.source === 'git' || audit.source === 'repo'
          ? t('toolbar.sourceRepository')
          : ({ npm: 'npm', cargo: 'crates.io', golang: 'Go', pypi: 'PyPI' } as Record<string, string>)[audit.ecosystem ?? ''] ?? 'PyPI';
    // Deleted sources leave nothing to inspect: say so and point to the way back.
    projectChip.classList.toggle('is-deleted', Boolean(audit.sourcesDeleted));
    projectLabel.textContent = audit.sourcesDeleted ? t('toolbar.sourcesDeleted') : t('toolbar.inspecting');
    if (audit.sourcesDeleted) {
      projectName.textContent = audit.package;
      projectMeta.textContent = t('toolbar.pullAgainToStart');
      projectChip.title = t('toolbar.sourcesDeletedTitle', { package: audit.package });
      return;
    }
    projectName.textContent = audit.package;
    const nested = audit.skippedRepos?.length ?? 0;
    const checkedAt = audit.advisoryCheckedAt ? new Date(audit.advisoryCheckedAt) : undefined;
    const checked = checkedAt && Number.isFinite(checkedAt.valueOf())
      ? t('toolbar.advisoriesChecked', { date: checkedAt.toLocaleString() })
      : '';
    projectMeta.textContent = joinMessages(
      [
        audit.version && audit.version !== 'local' ? `v${audit.version}` : '',
        from,
        audit.truncated ? t('toolbar.partialCopy') : '',
        nested ? tn('toolbar.nestedReposSkipped', nested) : '',
        checked,
      ].filter(Boolean),
      t('toolbar.dotSeparator'),
    );
    projectChip.classList.toggle('is-partial', Boolean(audit.truncated) || nested > 0);
    const title = audit.version
      ? t('toolbar.projectTitleWithVersion', { package: audit.package, version: audit.version, source: from })
      : t('toolbar.projectTitle', { package: audit.package, source: from });
    const parts = [title];
    if (audit.fileCount) parts.push(tn('toolbar.projectFiles', audit.fileCount));
    if (audit.truncated) parts.push(t('toolbar.projectTruncated'));
    if (nested) parts.push(t('toolbar.projectNested', { repos: audit.skippedRepos?.join(', ') ?? '' }));
    if (checked) parts.push(checked);
    if (audit.advisoryDataVersion) parts.push(audit.advisoryDataVersion);
    projectChip.title = joinMessages(parts, t('toolbar.dotSeparator'));
  };

  const unsubscribeAudit = useAuditStore.subscribe((state) => {
    showProject(state.current);
    brand.classList.toggle('is-busy', state.busy !== null);
    setBusy(scanButton, state.busy === 'audit');
    folderButton.disabled = state.busy === 'audit';
    // A scan needs something pulled, and only one job runs at a time.
    const ready = state.current?.status === 'ready' && !state.current.sourcesDeleted;
    setBusy(staticButton, state.busy === 'scan:sast');
    setBusy(llmButton, state.busy === 'scan:llm');
    staticButton.disabled = !ready || state.busy !== null;
    scanOptionsButton.disabled = staticButton.disabled;
    llmButton.disabled = !ready || state.busy !== null;
    const why = ready ? '' : t('toolbar.pullFirst');
    staticButton.title = why || t('toolbar.staticScanTitle');
    llmButton.title = why || t('toolbar.llmScanTitle');
    const localReady = controller.canRunChecks();
    const checking = useProblemsStore.getState().checking;
    setBusy(preProdButton, checking);
    preProdButton.disabled = !localReady || checking;
    preProdButton.title = localReady ? t('toolbar.preProdCheckTitle') : t('problems.localOnlyTitle');
  });

  const syncProblemsStatus = (): void => {
    const pState = useProblemsStore.getState();
    const counts = selectProblemCounts(pState);
    const localReady = controller.canRunChecks();
    setBusy(preProdButton, pState.checking);
    preProdButton.disabled = !localReady || pState.checking;
    problemsBadgeBtn.hidden = counts.total === 0;
    problemsBadgeBtn.textContent = `${counts.errors}E / ${counts.warnings}W`;
    problemsBadgeBtn.classList.toggle('is-bad', counts.errors > 0);
    problemsBadgeBtn.classList.toggle('is-warn', counts.errors === 0 && counts.warnings > 0);
  };
  const unsubscribeProblems = useProblemsStore.subscribe(syncProblemsStatus);
  syncProblemsStatus();

  showProject(useAuditStore.getState().current);

  const unsubscribeUi = useUiStore.subscribe((state, previous) => {
    if (state.providersStamp !== previous.providersStamp) void refreshProviders();
    if (state.terminalOpen !== previous.terminalOpen) {
      terminalButton.setAttribute('aria-pressed', String(state.terminalOpen));
      terminalButton.classList.toggle('is-on', state.terminalOpen);
    }
  });

  const unsubscribeBackend = window.aisai.onBackendStatus((status) => {
    mockBadge.hidden = status.mode !== 'mock';
    // The first refresh happens while the sidecar is still starting, so
    // it sees no providers at all. When the backend becomes ready the
    // list is fetched again, otherwise the chip would keep saying that
    // no provider is configured for the rest of the session.
    if (status.state === 'ready') {
      void refreshProviders();
    }
  });

  return {
    element: container,
    refreshProviders,
    dispose: () => {
      unsubscribeAudit();
      unsubscribeProblems();
      unsubscribeUi();
      unsubscribeBackend();
      unsubscribeUpdate();
      window.removeEventListener('aisai:native-folder-drop', onNativeDrop);
      document.removeEventListener('dragover', onDragOver);
      document.removeEventListener('dragleave', onDragLeave);
      document.removeEventListener('drop', onDrop);
      document.body.classList.remove('drop-target');
      picker.dispose();
    },
  };
}

function providerChips(providers: ProviderInfo[]): Node[] {
  if (!providers.length) {
    return [h('span', { class: 'badge provider-badge is-bad', role: 'button', tabindex: '0', title: t('toolbar.chooseModelServer'), onclick: () => {
      useUiStore.getState().setSettingsSection('server');
      useUiStore.getState().setSettingsOpen(true);
    } }, h('span', { class: 'status-dot', 'aria-hidden': 'true' }), t('toolbar.noModelServer'))];
  }
  return providers.map((provider) =>
    h(
      'span',
      {
        class: `badge provider-badge ${provider.ok ? 'is-ok' : 'is-bad'}`,
        title: joinMessages(
          [provider.error ?? `${provider.id} (${provider.kind})`, t('toolbar.clickToConfigure')],
          t('toolbar.dotSeparator'),
        ),
        role: 'button',
        tabindex: '0',
        onclick: () => {
          useUiStore.getState().setSettingsSection('server');
          useUiStore.getState().setSettingsOpen(true);
        },
      },
      h('span', { class: 'status-dot', 'aria-hidden': 'true' }),
      provider.ok ? providerLabel(provider.kind) : t('toolbar.providerOffline', { provider: providerLabel(provider.kind) }),
    ),
  );
}
