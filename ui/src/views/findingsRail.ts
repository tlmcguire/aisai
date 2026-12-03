/**
 * The findings rail: every finding of the audit as a card, with search,
 * severity chips, CWE, tool and state filters, sorting, and triage actions
 * (confirm, suppress until a date, mark fixed, propose a fix). Its bottom
 * row exports the report as PDF or HTML; File › Export Report and its
 * shortcut arrive here as aisai:export-report events.
 */

import type { AppController } from '../app';
import { SEVERITIES, type Finding, type FindingState, type ScannerImportRun, type Severity } from '../api/types';
import { h } from '../lib/dom';
import { t } from '../lib/i18n';
import { setBusy } from './toolbar';
import { confirmDialog } from './confirm';
import { icon } from '../lib/icons';
import { severityClass, severityLabel, severityWeight } from '../lib/severity';
import { useFindingsStore, type FindingSortKey } from '../state/findings';
import { useGraphStore } from '../state/graph';
import { useAuditStore } from '../state/audit';
import { isMaliciousAdvisory, useAdvisoryStore } from '../state/advisories';

interface AdvisoryCallPath {
  id: string;
  steps: string[];
}

/** The sort keys, with their labels in the current language. */
function sortKeys(): Array<{ key: FindingSortKey; label: string }> {
  return [
    { key: 'severity', label: t('findings.sortSeverity') },
    { key: 'confidence', label: t('findings.sortConfidence') },
    { key: 'cwe', label: t('findings.sortCwe') },
    { key: 'file', label: t('findings.sortFile') },
    { key: 'tool', label: t('findings.sortTool') },
  ];
}

function defaultExpiry(): string {
  const date = new Date();
  date.setDate(date.getDate() + 30);
  return date.toISOString().slice(0, 10);
}

export interface FindingsRail {
  element: HTMLElement;
  dispose: () => void;
}

export function createFindingsRail(controller: AppController, container: HTMLElement): FindingsRail {
  const searchInput = h('input', {
    type: 'search',
    'data-findings-search': '',
    placeholder: t('findings.filterPlaceholder'),
    'aria-label': t('findings.searchLabel'),
  });

  const severityChips = SEVERITIES.map((severity) =>
    h(
      'button',
      {
        class: `chip ${severityClass(severity)}`,
        type: 'button',
        'aria-pressed': 'false',
        // The severity is a value, so it travels in the markup rather than
        // in the label, which is translated.
        dataset: { severity },
        onclick: () => useFindingsStore.getState().toggleSeverity(severity),
      },
      severityLabel(severity),
    ),
  );

  const cweSelect = h(
    'select',
    { 'aria-label': t('findings.filterByCwe'), onchange: () => onSelectChange(cweSelect, 'cwe') },
    h('option', { value: '' }, t('findings.allCwes')),
  );
  const toolSelect = h(
    'select',
    { 'aria-label': t('findings.filterByTool'), onchange: () => onSelectChange(toolSelect, 'tool') },
    h('option', { value: '' }, t('findings.allTools')),
  );
  const stateSelect = h(
    'select',
    { 'aria-label': t('findings.filterByState'), onchange: () => onSelectChange(stateSelect, 'state') },
    h('option', { value: '' }, t('findings.anyState')),
    h('option', { value: 'open' }, t('findings.stateOpen')),
    h('option', { value: 'confirmed' }, t('findings.stateConfirmed')),
    h('option', { value: 'suppressed' }, t('findings.stateSuppressed')),
    h('option', { value: 'fixed' }, t('findings.stateFixed')),
  );
  const packageSelect = h(
    'select',
    { 'aria-label': t('findings.filterByPackage'), onchange: () => onSelectChange(packageSelect, 'package') },
    h('option', { value: '' }, t('findings.allPackages')),
  );
  const activeFilters = h('div', { class: 'row' });

  const expiryInput = h('input', {
    type: 'date',
    'aria-label': t('findings.suppressUntilDateLabel'),
    value: defaultExpiry(),
    title: t('findings.expiryDateTitle'),
  });

  const showSuppressed = h('input', {
    type: 'checkbox',
    id: 'show-suppressed',
    onchange: () => useFindingsStore.getState().setShowSuppressed(showSuppressed.checked),
  });

  const sortRow = h(
    'div',
    { class: 'sort-row' },
    h('span', { text: t('findings.sortLabel') }),
    ...sortKeys().map(({ key, label }) =>
      h(
        'button',
        {
          class: 'chip',
          type: 'button',
          dataset: { sort: key },
          onclick: () => useFindingsStore.getState().setSort(key),
        },
        h('span', { class: 'sort-label', text: label }),
        h('span', { class: 'sort-dir' }),
      ),
    ),
  );

  const list = h('ul', { class: 'finding-list' });
  // The report, as a PDF to share or as the HTML page it is printed from.
  const pdfButton = h('button', { class: 'tiny', type: 'button', title: t('findings.exportPdfTitle') }, h('span', { class: 'btn-label', text: 'PDF' }));
  const htmlButton = h('button', { class: 'tiny', type: 'button', title: t('findings.exportHtmlTitle') }, h('span', { class: 'btn-label', text: 'HTML' }));
  const exportStatus = h('span', { class: 'export-status', role: 'status', 'aria-live': 'polite' });
  const runExport = async (format: 'pdf' | 'html', button: HTMLButtonElement): Promise<void> => {
    setBusy(button, true);
    exportStatus.className = 'export-status';
    exportStatus.textContent = format === 'pdf' ? t('findings.makingPdf') : '';
    const result = await controller.exportReport(format);
    setBusy(button, false);
    if (result.error) {
      exportStatus.className = 'export-status is-error';
      exportStatus.textContent = t('findings.exportFailed', { error: result.error });
      return;
    }
    if (!result.saved || !result.path) {
      exportStatus.textContent = '';
      return;
    }
    const saved = result.path;
    exportStatus.replaceChildren(
      t('findings.savedFile', { name: saved.split(/[\\/]/).pop() ?? t('findings.thePdf') }),
      h('button', { class: 'link-button', type: 'button', text: t('findings.show'), onclick: () => void window.aisai.showInFolder(saved) }),
    );
  };
  // File › Export Report and its shortcut arrive here, so they share the status line.
  window.addEventListener('aisai:export-report', async (event) => {
    const format = (event as CustomEvent<'pdf' | 'html'>).detail === 'html' ? 'html' : 'pdf';
    if (!useFindingsStore.getState().findings.length) {
      const ok = await confirmDialog(t('findings.exportEmptyConfirm'), { confirmLabel: t('findings.exportAnyway'), cancelLabel: t('findings.cancel') });
      if (!ok) return;
    }
    void runExport(format, format === 'pdf' ? pdfButton : htmlButton);
  });
  pdfButton.addEventListener('click', () => void runExport('pdf', pdfButton));
  htmlButton.addEventListener('click', () => void runExport('html', htmlButton));
  const reportRow = h('div', { class: 'row export-row' }, h('span', { class: 'export-label', text: t('findings.exportReport') }), pdfButton, htmlButton, exportStatus);

  const scannerButton = h('button', { class: 'tiny', type: 'button' }, t('findings.importScanner'));
  const scannerActivity = h('span', { role: 'status', 'aria-live': 'polite' });
  const scannerRow = h('div', { class: 'row', hidden: true }, scannerButton, scannerActivity);
  let scannerRequest = 0;
  const showScannerActivity = (last: ScannerImportRun | null | undefined): void => {
    scannerActivity.textContent = !last ? '' : last.failed ? t('findings.scannerFailed') : t('findings.scannerSummary', {
      tool: last.tool,
      imported: last.imported,
      duplicates: last.duplicates,
      invalid: last.invalid,
      resultBytes: last.resultBytes,
    });
  };
  const refreshScanner = async (): Promise<void> => {
    const { current } = useAuditStore.getState();
    const request = ++scannerRequest;
    scannerRow.hidden = true;
    scannerActivity.textContent = '';
    setBusy(scannerButton, false);
    if (current?.status !== 'ready' || current.sourcesDeleted) return;
    try {
      const status = await controller.scannerStatus(current.id);
      if (request !== scannerRequest || !status.enabled) return;
      scannerRow.hidden = false;
      showScannerActivity(status.last);
    } catch {
      if (request === scannerRequest) scannerRow.hidden = true;
    }
  };
  scannerButton.addEventListener('click', async () => {
    const { current } = useAuditStore.getState();
    if (current?.status !== 'ready' || current.sourcesDeleted) return;
    const request = ++scannerRequest;
    setBusy(scannerButton, true);
    try {
      const result = await controller.importScannerFindings(current.id);
      if (request === scannerRequest) showScannerActivity(result);
    } catch {
      if (request === scannerRequest) scannerActivity.textContent = t('findings.scannerFailed');
    } finally {
      if (request === scannerRequest) setBusy(scannerButton, false);
    }
  });

  const controls = h(
    'div',
    { class: 'rail-controls' },
    h('div', { class: 'row' }, searchInput),
    // The graph pane has its own severity row; the label tells the two apart.
    h('div', { class: 'row' }, h('span', { class: 'row-label', text: t('findings.filterLabel') }), ...severityChips),
    h('div', { class: 'row' }, cweSelect, toolSelect, stateSelect, packageSelect),
    activeFilters,
    h(
      'div',
      { class: 'row' },
      h('label', { for: 'show-suppressed', text: t('findings.showSuppressed') }),
      showSuppressed,
      h('span', { text: t('findings.suppressUntil') }),
      expiryInput,
    ),
    sortRow,
    reportRow,
    scannerRow,
  );

  const body = h('div', { class: 'pane-body' }, list);
  container.dataset.tour = 'findings';
  reportRow.dataset.tour = 'export';
  container.append(controls, body);

  function onSelectChange(select: HTMLSelectElement, kind: 'cwe' | 'tool' | 'state' | 'package'): void {
    const value = select.value;
    const store = useFindingsStore.getState();
    if (kind === 'cwe') {
      store.toggleCwe(value);
      select.value = '';
    } else if (kind === 'tool') {
      store.toggleTool(value);
      select.value = '';
    } else if (kind === 'package') {
      store.togglePackage(value);
      select.value = '';
    } else {
      store.toggleState(value as FindingState);
      select.value = '';
    }
  }

  function visibleFindings(): Finding[] {
    const state = useFindingsStore.getState();
    const search = state.search.trim().toLowerCase();
    const selectedPackage = useGraphStore.getState().selectedId;
    const list = state.findings.filter((finding) => {
      if (!state.showSuppressed && finding.state === 'suppressed') return false;
      if (state.severities.length && !state.severities.includes(finding.severity)) return false;
      if (state.cwes.length && !(finding.cwe && state.cwes.includes(finding.cwe))) return false;
      if (state.tools.length && !state.tools.includes(finding.tool)) return false;
      if (state.packages.length && !(finding.package && state.packages.includes(finding.package)))
        return false;
      if (selectedPackage && finding.package !== selectedPackage) return false;
      if (state.states.length && !state.states.includes(finding.state)) return false;
      if (!search) return true;
      return (
        finding.message.toLowerCase().includes(search) ||
        finding.file.toLowerCase().includes(search) ||
        finding.id.toLowerCase().includes(search) ||
        (finding.cwe ?? '').toLowerCase().includes(search) ||
        finding.rule.toLowerCase().includes(search)
      );
    });

    const direction = state.sortDir === 'asc' ? 1 : -1;
    const weight = (finding: Finding): number | string => {
      switch (state.sortKey) {
        case 'severity':
          return severityWeight(finding.severity);
        case 'confidence':
          return finding.confidence;
        case 'cwe':
          return finding.cwe ?? '';
        case 'file':
          return finding.file;
        case 'tool':
          return finding.tool;
        default:
          return 0;
      }
    };
    return list.sort((a, b) => {
      const left = weight(a);
      const right = weight(b);
      if (left === right) return a.id.localeCompare(b.id);
      return (left > right ? 1 : -1) * direction;
    });
  }

  function findingCard(finding: Finding, callPaths: AdvisoryCallPath[]): HTMLElement {
    const store = useFindingsStore.getState();
    const selected = store.selectedId === finding.id;

    const actions = h(
      'div',
      { class: 'actions' },
      h(
        'button',
        {
          class: 'tiny',
          type: 'button',
          onclick: (event: Event) => {
            event.stopPropagation();
            void controller.setFindingState(finding.id, 'confirmed');
          },
        },
        t('findings.confirm'),
      ),
      h(
        'button',
        {
          class: 'tiny',
          type: 'button',
          onclick: (event: Event) => {
            event.stopPropagation();
            const date = expiryInput.value || defaultExpiry();
            void controller.setFindingState(
              finding.id,
              'suppressed',
              new Date(`${date}T00:00:00Z`).toISOString(),
            );
          },
        },
        t('findings.suppress'),
      ),
      h(
        'button',
        {
          class: 'tiny',
          type: 'button',
          onclick: (event: Event) => {
            event.stopPropagation();
            void controller.setFindingState(finding.id, 'fixed');
          },
        },
        t('findings.markFixed'),
      ),
      h(
        'button',
        {
          class: 'tiny',
          type: 'button',
          onclick: (event: Event) => {
            event.stopPropagation();
            void controller.proposeFix(finding.id);
          },
        },
        t('findings.proposeFix'),
      ),
    );

    const meta = h(
      'div',
      { class: 'meta' },
      h('span', { text: `${finding.file}:${finding.startLine}` }),
      h('span', { text: t('findings.toolLabel', { tool: finding.tool }) }),
      h('span', { text: t('findings.ruleLabel', { rule: finding.rule }) }),
      finding.reachability
        ? h('span', { text: t(`findings.reachability.${finding.reachability}`) })
        : null,
      finding.state !== 'open'
        ? h('span', {
            text:
              finding.state === 'suppressed' && finding.suppressedUntil
                ? t('findings.suppressedUntil', { date: finding.suppressedUntil.slice(0, 10) })
                : finding.state,
          })
        : null,
    );

    const confidence = h(
      'span',
      { class: 'confidence-bar', title: t('findings.confidenceTitle', { confidence: (finding.confidence * 100).toFixed(0) }) },
      h('span', { class: 'confidence-track' },
        h('span', {
          class: 'confidence-fill',
          style: `width:${Math.round(finding.confidence * 100)}%`,
        }),
      ),
      `${(finding.confidence * 100).toFixed(0)}%`,
    );

    return h(
      'li',
      {
        class: `finding-card ${severityClass(finding.severity)}${selected ? ' selected' : ''}`,
        tabindex: '0',
        role: 'button',
        'aria-label': t('findings.cardLabel', { severity: severityLabel(finding.severity), file: finding.file, line: finding.startLine }),
        onclick: () => {
          useFindingsStore.getState().select(finding.id);
          void controller.openFile(finding.file, finding.startLine);
        },
        onkeydown: (event: Event) => {
          if (event.target !== event.currentTarget) return;
          const key = (event as KeyboardEvent).key;
          if (key === 'Enter' || key === ' ') {
            event.preventDefault();
            useFindingsStore.getState().select(finding.id);
            void controller.openFile(finding.file, finding.startLine);
          }
        },
      },
      h(
        'div',
        { class: 'head' },
        h('span', { class: `badge ${severityClass(finding.severity)}`, text: severityLabel(finding.severity) }),
        finding.cwe ? h('span', { class: 'badge neutral', text: finding.cwe }) : null,
        h('span', { class: 'badge neutral', text: finding.tool }),
        confidence,
      ),
      h('div', { class: 'message', text: finding.message }),
      meta,
      callPaths.length ? h('div', { class: 'finding-call-paths' },
        h('div', { text: t('findings.packageAdvisoryCallPaths') }),
        h('ul', {}, ...callPaths.map(({ id, steps }) => h('li', {},
          h('span', { class: 'mono', text: id }),
          h('ol', {}, ...steps.map((step) => h('li', { text: step }))),
        ))),
      ) : null,
      actions,
    );
  }

  const cards = new Map<string, { signature: string; element: HTMLElement }>();
  let listMode: 'none' | 'filtered' | 'list' | '' = '';

  const render = (): void => {
    const state = useFindingsStore.getState();
    const findings = visibleFindings();

    // Filter dropdown options reflect what is actually present.
    const cwes = Array.from(new Set(state.findings.map((f) => f.cwe).filter((c): c is string => !!c)));
    const tools = Array.from(new Set(state.findings.map((f) => f.tool)));
    const packages = Array.from(new Set(state.findings.flatMap((f) => f.package ? [f.package] : [])));
    syncOptions(cweSelect, cwes, t('findings.allCwes'));
    syncOptions(toolSelect, tools, t('findings.allTools'));
    syncOptions(packageSelect, packages, t('findings.allPackages'));
    const graph = useGraphStore.getState();
    const scopedPackage = graph.nodes.find((node) => node.id === graph.selectedId);
    const addChip = (label: string, remove: () => void): HTMLElement => h('button', {
      class: 'chip', type: 'button', 'aria-pressed': 'true',
      'aria-label': t('findings.removeFilter', { label }),
      onclick: () => { remove(); searchInput.focus(); },
    }, label, ' ×');
    const chips = [
      ...state.cwes.map((value) => addChip(value, () => state.toggleCwe(value))),
      ...state.tools.map((value) => addChip(value, () => state.toggleTool(value))),
      ...state.states.map((value) => addChip(value, () => state.toggleState(value))),
      ...state.packages.map((value) => addChip(value, () => state.togglePackage(value))),
    ];
    if (scopedPackage) {
      chips.unshift(addChip(t('files.clearPackage', { package: scopedPackage.name }), () => graph.select(null)));
    }
    activeFilters.hidden = !chips.length;
    activeFilters.replaceChildren(...chips);

    for (const chip of severityChips) {
      const severity = chip.dataset.severity as Severity | undefined;
      chip.setAttribute(
        'aria-pressed',
        String(severity ? state.severities.includes(severity) : false),
      );
    }
    for (const button of Array.from(sortRow.querySelectorAll<HTMLButtonElement>('button'))) {
      const key = button.dataset.sort as FindingSortKey | undefined;
      const active = key === state.sortKey;
      button.setAttribute('aria-pressed', String(active));
      // Only the active key shows its direction; the arrow is redrawn only
      // when the direction changes.
      const slot = button.querySelector<HTMLElement>('.sort-dir');
      const want = active ? (state.sortDir === 'asc' ? 'up' : 'down') : '';
      if (slot && slot.dataset.dir !== want) {
        slot.dataset.dir = want;
        slot.replaceChildren(
          want ? icon(want === 'up' ? 'arrow-up' : 'arrow-down', want === 'up' ? t('findings.sortAscending') : t('findings.sortDescending')) : '',
        );
      }
    }

    if (!state.findings.length) {
      if (listMode === 'none') return;
      listMode = 'none';
      cards.clear();
      list.replaceChildren(
        h(
          'li',
          { class: 'empty-state' },
          h('h3', { text: t('findings.emptyTitle') }),
          h('p', { text: t('findings.emptyDescription') }),
        ),
      );
      return;
    }

    if (!findings.length) {
      if (listMode === 'filtered') return;
      listMode = 'filtered';
      cards.clear();
      list.replaceChildren(
        h(
          'li',
          { class: 'empty-state' },
          h('h3', { text: t('findings.filteredTitle') }),
          h('p', { text: t('findings.filteredDescription') }),
        ),
      );
      return;
    }

    if (listMode !== 'list') {
      list.replaceChildren();
      listMode = 'list';
    }
    // Reconcile by finding id: a card is rebuilt only when what it shows
    // changed, and the rest keep their element, hover and focus.
    const live = new Set<string>();
    const advisories = useAdvisoryStore.getState().list;
    findings.forEach((finding, index) => {
      live.add(finding.id);
      const selected = state.selectedId === finding.id;
      const callPaths = selected && finding.package
        ? advisories.flatMap((advisory) => {
          const reach = advisory.reach;
          return advisory.package === finding.package && !advisory.withdrawn && !isMaliciousAdvisory(advisory) &&
            reach?.level === 'call' && reach.status === 'reachable' && reach.callPath?.length
            ? [{ id: advisory.id, steps: reach.callPath }]
            : [];
        })
        : [];
      const signature = JSON.stringify([
        finding.severity, finding.state, finding.message, finding.confidence, finding.cwe,
        finding.tool, finding.rule, finding.reachability, finding.suppressedUntil,
        finding.file, finding.startLine, selected, callPaths,
      ]);
      let entry = cards.get(finding.id);
      if (!entry || entry.signature !== signature) {
        const element = findingCard(finding, callPaths);
        if (entry) entry.element.replaceWith(element);
        entry = { signature, element };
        cards.set(finding.id, entry);
      }
      if (list.children[index] !== entry.element) {
        list.insertBefore(entry.element, list.children[index] ?? null);
      }
    });
    for (const [id, entry] of cards) {
      if (!live.has(id)) {
        entry.element.remove();
        cards.delete(id);
      }
    }
  };

  function syncOptions(select: HTMLSelectElement, values: string[], placeholder: string): void {
    const current = Array.from(select.options).map((option) => option.value);
    const wanted = ['', ...values];
    if (current.length === wanted.length && current.every((value, index) => value === wanted[index])) {
      return;
    }
    const selected = select.value;
    select.replaceChildren(
      h('option', { value: '' }, placeholder),
      ...values.map((value) => h('option', { value }, value)),
    );
    select.value = selected;
  }

  searchInput.addEventListener('input', () => {
    useFindingsStore.getState().setSearch(searchInput.value);
  });

  const unsubscribe = useFindingsStore.subscribe(() => render());
  const unsubscribeAdvisories = useAdvisoryStore.subscribe((state, previous) => {
    if (state.list !== previous.list && useFindingsStore.getState().selectedId) render();
  });
  const unsubscribeGraph = useGraphStore.subscribe((state, previous) => {
    if (state.selectedId !== previous.selectedId) render();
  });
  const unsubscribeAudit = useAuditStore.subscribe((state, previous) => {
    if (state.current?.id !== previous.current?.id || state.current?.status !== previous.current?.status ||
      state.current?.sourcesDeleted !== previous.current?.sourcesDeleted) void refreshScanner();
  });

  render();
  void refreshScanner();

  return {
    element: container,
    dispose: () => { scannerRequest++; unsubscribe(); unsubscribeGraph(); unsubscribeAudit(); unsubscribeAdvisories(); },
  };
}
