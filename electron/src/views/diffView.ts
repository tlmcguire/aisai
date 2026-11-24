/**
 * The Diff tab: a proposed patch shown side by side, from the unified diff
 * the backend returns (parsed in lib/diff.ts), with Apply to write it to the
 * copy of the code and Save to export it as a .patch file for git apply.
 */

import type { AppController } from '../app';
import type { Finding } from '../api/types';
import { diffStats, parseUnifiedDiff, toSideBySide, type DiffHunk } from '../lib/diff';
import { h, type Child } from '../lib/dom';
import { t } from '../lib/i18n';
import { severityClass, severityLabel } from '../lib/severity';
import { useAuditStore } from '../state/audit';
import { useFindingsStore } from '../state/findings';
import { useWorkspaceStore } from '../state/workspace';
import { setBusy } from './toolbar';
import { highlightCode } from '../lib/highlight';
import { languageForFile } from '../lib/langicons';

type DiffMode = 'split' | 'unified';

export interface DiffView {
  element: HTMLElement;
  dispose: () => void;
}

export function createDiffView(controller: AppController, container: HTMLElement): DiffView {
  const toolbar = h('div', { class: 'diff-toolbar patch-toolbar' });
  const body = h('div', { class: 'diff-body' });
  container.append(toolbar, body);

  let mode: DiffMode = 'split';

  const splitButton = h('button', { class: 'tiny', type: 'button' }, t('diff.sideBySide'));
  const unifiedButton = h('button', { class: 'tiny', type: 'button' }, t('diff.unified'));
  const applyButton = h('button', { class: 'primary', type: 'button' }, t('diff.apply'));
  const rejectButton = h('button', { class: 'tiny', type: 'button' }, t('diff.reject'));
  const copyButton = h('button', { class: 'tiny', type: 'button' }, t('diff.copy'));
  const saveButton = h('button', { class: 'tiny', type: 'button' }, t('diff.savePatch'));
  const summary = h('span', { class: 'legend-item', text: '' });

  splitButton.addEventListener('click', () => {
    mode = 'split';
    render();
  });
  unifiedButton.addEventListener('click', () => {
    mode = 'unified';
    render();
  });

  applyButton.addEventListener('click', () => {
    const state = useWorkspaceStore.getState();
    const patch = state.patch;
    if (!patch) return;
    const finding = useFindingsStore
      .getState()
      .findings.find((f) => f.id === patch.findingId);
    const path = finding?.file ?? state.file?.path ?? '';
    if (!path) return;
    setBusy(applyButton, true);
    void controller.applyPatch(path).then((result) => {
      setBusy(applyButton, false);
      if (result?.applied) {
        summary.textContent = t('diff.applied', { resolved: result.rescan.resolved.length, unchanged: result.rescan.unchanged });
      }
    });
  });

  rejectButton.addEventListener('click', () => {
    useWorkspaceStore.getState().setPatch(null);
    summary.textContent = t('diff.rejected');
    render();
  });

  copyButton.addEventListener('click', () => {
    const patch = useWorkspaceStore.getState().patch;
    if (!patch) return;
    void navigator.clipboard
      ?.writeText(patch.unified)
      .then(() => {
        summary.textContent = t('diff.copied');
      })
      .catch(() => {
        summary.textContent = t('diff.copyFailed');
      });
  });

  saveButton.addEventListener('click', () => {
    const patch = useWorkspaceStore.getState().patch;
    if (!patch) return;
    const blob = new Blob([patch.unified], { type: 'text/x-patch' });
    const url = URL.createObjectURL(blob);
    const anchor = document.createElement('a');
    anchor.href = url;
    anchor.download = 'aisai-fix.patch';
    document.body.appendChild(anchor);
    anchor.click();
    anchor.remove();
    setTimeout(() => URL.revokeObjectURL(url), 5000);
  });

  toolbar.append(splitButton, unifiedButton, h('span', { class: 'grow' }), summary, copyButton, saveButton, rejectButton, applyButton);

  function hunkHeader(hunk: DiffHunk, finding: Finding | undefined): HTMLElement {
    const children: Child[] = [h('span', { class: 'finding-id', text: hunk.header || t('diff.patch') })];
    if (finding) {
      children.push(
        h('span', { class: 'badge neutral', text: finding.id }),
        h('span', { class: `badge ${severityClass(finding.severity)}`, text: severityLabel(finding.severity) }),
        finding.cwe ? h('span', { class: 'badge neutral', text: finding.cwe }) : null,
        h('span', {
          class: 'legend-item',
          text: t('diff.confidence', { value: (finding.confidence * 100).toFixed(0) }),
        }),
        h('span', { class: 'legend-item', text: finding.tool }),
      );
    } else {
      children.push(h('span', { class: 'legend-item', text: t('diff.noMatchingFinding') }));
    }
    return h('div', { class: 'hunk-header' }, ...children);
  }

  const render = async (): Promise<void> => {
    const patch = useWorkspaceStore.getState().patch;
    toolbar.hidden = !patch;
    splitButton.setAttribute('aria-pressed', String(mode === 'split'));
    unifiedButton.setAttribute('aria-pressed', String(mode === 'unified'));

    if (!patch) {
      body.replaceChildren(
        h(
          'div',
          { class: 'empty-state' },
          h('h3', { text: t('diff.noFix') }),
          h('p', { text: t('diff.noFixHint') }),
          h('ol', {},
            h('li', { text: t('diff.stepSelect') }),
            h('li', { text: t('diff.stepPropose') }),
            h('li', { text: t('diff.stepReview') }),
          ),
        ),
      );
      return;
    }

    const finding = useFindingsStore.getState().findings.find((f) => f.id === patch.findingId);
    const hunks = parseUnifiedDiff(patch.unified);
    const stats = diffStats(hunks);

    // The language the diff lines are highlighted with, from the file the
    // patch is applied to. The finding's file path is the best guess, and the
    // path is passed to the highlighter so a file like go.mod resolves its
    // module grammar, not the source grammar of the language.
    const diffPath = finding?.file ?? useWorkspaceStore.getState().file?.path ?? '';
    const diffLanguage = languageForFile(diffPath, '');

    // Collect the highlight promises so the DOM is replaced only once all
    // the lines have their spans, avoiding a flash of plain text.
    const pending: Array<Promise<void>> = [];
    const highlight = (textEl: HTMLElement, text: string, kind: string): void => {
      if (diffLanguage && kind !== 'meta') {
        pending.push(
          highlightCode(text, diffLanguage, diffPath).then((lines) => {
            textEl.innerHTML = lines.join('');
          }),
        );
      } else {
        textEl.textContent = text;
      }
    };

    const fragment = document.createDocumentFragment();
    fragment.append(
      h('div', { class: 'hunk-header' },
        h('span', { class: 'finding-id', text: patch.summary || t('diff.proposedFix') }),
        h('span', { class: 'badge ok', text: `+${stats.added}` }),
        h('span', { class: 'badge bad', text: `-${stats.removed}` }),
        patch.valid
          ? h('span', { class: 'badge ok', text: t('diff.validPatch') })
          : h('span', { class: 'badge bad', text: t('diff.invalidPatch', { error: patch.error }) }),
      ),
    );

    for (const hunk of hunks) {
      const section = h('div', { class: 'hunk' }, hunkHeader(hunk, finding));
      if (mode === 'unified') {
        for (const line of hunk.lines) {
          const textEl = h('span', { class: 'text' });
          highlight(textEl, line.text, line.kind);
          section.appendChild(
            h(
              'div',
              { class: `diff-line ${line.kind}` },
              h('span', { class: 'no', text: line.newNo ? String(line.newNo) : '' }),
              h('span', { class: 'sign', text: signFor(line.kind) }),
              textEl,
            ),
          );
        }
      } else {
        const sides = h('div', { class: 'diff-side' });
        const left = h('div', {});
        const right = h('div', {});
        for (const row of toSideBySide(hunk)) {
          const leftText = h('span', { class: 'text' });
          highlight(leftText, row.left?.text ?? '', row.left?.kind ?? 'meta');
          left.appendChild(
            h(
              'div',
              { class: `diff-line ${row.left?.kind ?? 'meta'}` },
              h('span', { class: 'no', text: row.left?.oldNo ? String(row.left.oldNo) : '' }),
              h('span', { class: 'sign', text: row.left ? signFor(row.left.kind) : '' }),
              leftText,
            ),
          );
          const rightText = h('span', { class: 'text' });
          highlight(rightText, row.right?.text ?? '', row.right?.kind ?? 'meta');
          right.appendChild(
            h(
              'div',
              { class: `diff-line ${row.right?.kind ?? 'meta'}` },
              h('span', { class: 'no', text: row.right?.newNo ? String(row.right.newNo) : '' }),
              h('span', { class: 'sign', text: row.right ? signFor(row.right.kind) : '' }),
              rightText,
            ),
          );
        }
        sides.append(left, right);
        section.appendChild(sides);
      }
      fragment.appendChild(section);
    }

    // Wait for all the highlights to finish before swapping the DOM, so
    // the user never sees a flash of plain text.
    await Promise.all(pending);
    body.replaceChildren(fragment);
  };

  function signFor(kind: string): string {
    if (kind === 'add') return '+';
    if (kind === 'remove') return '-';
    return ' ';
  }

  const unsubscribe = useWorkspaceStore.subscribe((state, previous) => {
    if (state.patch !== previous.patch) {
      void render();
    }
  });

  const unsubscribeFindings = useFindingsStore.subscribe((state, previous) => {
    if (state.findings !== previous.findings) {
      void render();
    }
  });

  // Progress ticks arrive many times a second; only a change of job matters.
  const unsubscribeAudit = useAuditStore.subscribe((state, previous) => {
    if (state.busy !== previous.busy || state.current !== previous.current) void render();
  });

  void render();

  return {
    element: container,
    dispose: () => {
      unsubscribe();
      unsubscribeFindings();
      unsubscribeAudit();
    },
  };
}
