/**
 * Bottom-panel Problems view (W19).
 *
 * Lists compilation errors, syntax/parse errors, lint warnings, and runtime
 * errors grouped by file, filterable by severity (All / Error / Warning / Info)
 * and sortable by File / Severity / Line. Clicking any problem opens the file
 * at the offending line and column.
 *
 * Also hosts the Pre-prod check summary strip and structured runtime diagnostic
 * log, enforcing the local-only safety boundary for downloaded packages and
 * cloned repositories.
 */

import { h } from '../lib/dom';
import { t } from '../lib/i18n';
import type { ProblemItem } from '../lib/problemMatcher';
import { useAuditStore } from '../state/audit';
import {
  selectFilteredProblems,
  selectProblemCounts,
  useProblemsStore,
  type ProblemFilterSeverity,
  type ProblemSortBy,
} from '../state/problems';

export interface ProblemsPanelController {
  openFile: (path: string, line?: number) => Promise<void> | void;
  runPreProdCheck: () => Promise<void> | void;
  canRunChecks: () => boolean;
}

export interface ProblemsPanel {
  element: HTMLElement;
  dispose: () => void;
}

export function createProblemsPanel(controller: ProblemsPanelController): ProblemsPanel {
  const runBtn = h('button', { class: 'primary tiny problems-run-btn', type: 'button' }, t('problems.runPreProd'));
  runBtn.addEventListener('click', () => void controller.runPreProdCheck());

  const clearBtn = h('button', { class: 'ghost tiny', type: 'button', title: t('problems.clearTitle') }, t('problems.clear'));
  clearBtn.addEventListener('click', () => useProblemsStore.getState().clearRuntimeProblems());

  const filterBar = h('div', { class: 'problems-filters', role: 'group', 'aria-label': t('problems.filterLabel') });
  const sortSelect = h(
    'select',
    { class: 'problems-sort', 'aria-label': t('problems.sortLabel') },
    h('option', { value: 'file', text: t('problems.sortFile') }),
    h('option', { value: 'severity', text: t('problems.sortSeverity') }),
    h('option', { value: 'line', text: t('problems.sortLine') }),
  );
  sortSelect.addEventListener('change', () => {
    useProblemsStore.getState().setSortBy(sortSelect.value as ProblemSortBy);
  });

  const bar = h(
    'div',
    { class: 'problems-bar' },
    runBtn,
    filterBar,
    h('span', { class: 'grow' }),
    sortSelect,
    clearBtn,
  );

  const notice = h('div', { class: 'problems-notice', hidden: true, role: 'status' });
  const stepsBar = h('div', { class: 'problems-steps', hidden: true, 'aria-live': 'polite' });
  const output = h('pre', { class: 'problems-check-output' });
  const outputBox = h('details', { class: 'problems-log', hidden: true }, h('summary', {}, t('problems.checkOutput')), output);
  const list = h('div', { class: 'problems-list', role: 'list', 'aria-label': t('problems.listLabel') });
  const logBox = h('details', { class: 'problems-log', hidden: true });

  const element = h('div', { class: 'problems-panel' }, bar, notice, stepsBar, outputBox, list, logBox);

  const renderFilters = (
    active: ProblemFilterSeverity,
    counts: { errors: number; warnings: number; infos: number; total: number },
  ): void => {
    const defs: Array<{ id: ProblemFilterSeverity; label: string; count: number }> = [
      { id: 'all', label: t('problems.filterAll'), count: counts.total },
      { id: 'error', label: t('problems.filterError'), count: counts.errors },
      { id: 'warning', label: t('problems.filterWarning'), count: counts.warnings },
      { id: 'info', label: t('problems.filterInfo'), count: counts.infos },
    ];
    filterBar.replaceChildren(
      ...defs.map((d) => {
        const btn = h(
          'button',
          {
            class: `tiny ghost problems-filter-chip is-${d.id}${active === d.id ? ' is-active' : ''}`,
            type: 'button',
            'aria-pressed': String(active === d.id),
          },
          h('span', { text: d.label }),
          h('span', { class: 'problems-chip-count', text: String(d.count) }),
        );
        btn.addEventListener('click', () => useProblemsStore.getState().setFilterSeverity(d.id));
        return btn;
      }),
    );
  };

  const render = (): void => {
    const state = useProblemsStore.getState();
    const audit = useAuditStore.getState().current;
    const local = controller.canRunChecks();
    const counts = selectProblemCounts(state);
    const items = selectFilteredProblems(state);

    runBtn.disabled = !local || state.checking;
    runBtn.textContent = state.checking ? t('problems.runningPreProd') : t('problems.runPreProd');
    runBtn.title = local ? t('problems.runPreProdTitle') : t('problems.localOnlyTitle');
    clearBtn.disabled = state.runtimeProblems.length === 0;
    sortSelect.value = state.sortBy;

    renderFilters(state.filterSeverity, counts);

    // Local-only safety explanation or error notice.
    if (state.checkError) {
      notice.hidden = false;
      notice.className = 'problems-notice is-error';
      notice.textContent = state.checkError;
    } else if (audit && !local) {
      notice.hidden = false;
      notice.className = 'problems-notice is-info';
      notice.textContent = t('problems.localOnlyNotice', { package: audit.package });
    } else {
      notice.hidden = true;
      notice.textContent = '';
    }

    const report = state.checking ? null : state.report;
    const steps = report?.steps ?? state.checkSteps;
    if (steps.length > 0) {
      stepsBar.hidden = false;
      stepsBar.replaceChildren(
        ...(report ? [h('span', {
          class: `problems-run-pill ${report.passed ? 'is-pass' : 'is-fail'}`,
          text: report.passed ? t('problems.runPassed') : t('problems.runFailed'),
        })] : []),
        ...steps.map((step) =>
          h('span', {
            class: `problems-step-badge is-${step.status}`,
            title: `${step.command.label} (exit ${step.exitCode}, ${step.durationMs}ms)`,
            text: `${step.status === 'pass' ? '✓' : '✕'} ${step.command.label}`,
          }),
        ),
      );
    } else {
      stepsBar.hidden = true;
      stepsBar.replaceChildren();
    }
    const checkOutput = steps.flatMap(({ command, stdout, stderr }) => {
      const text = [stdout?.trimEnd(), stderr?.trimEnd()].filter(Boolean).join('\n');
      return text ? [`${command.label}\n${text}`] : [];
    }).join('\n\n');
    outputBox.hidden = !checkOutput;
    if (output.textContent !== checkOutput) output.textContent = checkOutput;

    // Group items by file (preserving sort order).
    if (!items.length) {
      list.replaceChildren(
        h('p', { class: 'muted problems-empty', text: t('problems.empty') }),
      );
    } else {
      const groups = new Map<string, ProblemItem[]>();
      for (const item of items) {
        const arr = groups.get(item.file) ?? [];
        arr.push(item);
        groups.set(item.file, arr);
      }
      const nodes: HTMLElement[] = [];
      for (const [file, group] of groups) {
        nodes.push(
          h(
            'div',
            { class: 'problems-file-group', 'data-file': file },
            h(
              'div',
              { class: 'problems-file-head' },
              h('span', { class: 'problems-file-name', text: file }),
              h('span', { class: 'problems-file-count', text: String(group.length) }),
            ),
            ...group.map((p) =>
              h(
                'button',
                {
                  class: `problems-item is-${p.severity}`,
                  type: 'button',
                  role: 'listitem',
                  title: `${p.file}:${p.line}${p.col ? `:${p.col}` : ''} — ${p.message}`,
                  onclick: () => void controller.openFile(p.file, p.line),
                },
                h('span', {
                  class: `problems-sev-dot is-${p.severity}`,
                  'aria-label': p.severity,
                }),
                h('span', { class: 'problems-msg', text: p.message }),
                p.code ? h('span', { class: 'problems-code', text: p.code }) : null,
                h('span', { class: 'problems-source', text: p.source }),
                h('span', {
                  class: 'problems-loc',
                  text: p.col ? `Ln ${p.line}, Col ${p.col}` : `Ln ${p.line}`,
                }),
              ),
            ),
          ),
        );
      }
      list.replaceChildren(...nodes);
    }

    // Structured runtime diagnostic log.
    if (state.runtimeLog.length > 0) {
      logBox.hidden = false;
      logBox.replaceChildren(
        h('summary', { text: t('problems.runtimeLogTitle', { n: state.runtimeLog.length }) }),
        h(
          'ul',
          { class: 'problems-log-list' },
          ...[...state.runtimeLog].reverse().map((entry) =>
            h(
              'li',
              { class: `problems-log-item ${entry.exitCode === 0 ? 'is-pass' : 'is-fail'}` },
              h('span', { class: 'problems-log-time', text: entry.timestamp.replace('T', ' ').slice(0, 19) }),
              h('span', { class: 'problems-log-cmd', text: entry.command }),
              h('span', {
                class: 'problems-log-meta',
                text: `exit ${entry.exitCode} · ${entry.errorCount}E / ${entry.warningCount}W`,
              }),
            ),
          ),
        ),
      );
    } else {
      logBox.hidden = true;
    }
  };

  const offProblems = useProblemsStore.subscribe(render);
  const offAudit = useAuditStore.subscribe((s, prev) => {
    if (s.current !== prev.current) render();
  });
  render();

  return {
    element,
    dispose: () => {
      offProblems();
      offAudit();
    },
  };
}
