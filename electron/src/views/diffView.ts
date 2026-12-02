/**
 * The Diff tab: a proposed patch shown side by side, from the unified diff
 * the backend returns (parsed in lib/diff.ts), with Apply to write it to the
 * copy of the code and Save to export it as a .patch file for git apply.
 */

import type { AppController } from '../app';
import type { ApplyPatchResponse, Finding, Patch } from '../api/types';
import { diffStats, parseUnifiedDiff, toSideBySide, type DiffHunk } from '../lib/diff';
import { h, type Child } from '../lib/dom';
import { joinMessages, t } from '../lib/i18n';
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
  let review: { patch: Patch; path: string; before: Finding[]; after: Finding[]; result: ApplyPatchResponse } | null = null;
  let renderVersion = 0;

  const splitButton = h('button', { class: 'tiny', type: 'button' }, t('diff.sideBySide'));
  const unifiedButton = h('button', { class: 'tiny', type: 'button' }, t('diff.unified'));
  const applyButton = h('button', { class: 'primary', type: 'button' }, t('diff.apply'));
  const rejectButton = h('button', { class: 'tiny', type: 'button' }, t('diff.reject'));
  const copyButton = h('button', { class: 'tiny', type: 'button' }, t('diff.copy'));
  const saveButton = h('button', { class: 'tiny', type: 'button' }, t('diff.savePatch'));
  const savePrButton = h('button', { class: 'tiny', type: 'button' }, t('diff.savePr'));
  const verifyModel = h('input', { type: 'checkbox' });
  const verifyOption = h('label', {}, verifyModel, ' ', t('diff.verifyModel'));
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
    const before = useFindingsStore.getState().findings.filter((f) => f.file === path && f.state !== 'fixed');
    setBusy(applyButton, true);
    void controller.applyPatch(path, verifyModel.checked).then((result) => {
      setBusy(applyButton, false);
      if (!result?.applied || useWorkspaceStore.getState().patch !== patch) return;
      const after = useFindingsStore.getState().findings.filter((f) => f.file === path && f.state !== 'fixed');
      review = { patch, path, before, after, result };
      summary.textContent = result.rescan
        ? t('diff.applied', { resolved: result.rescan.resolved.length, unchanged: result.rescan.unchanged })
        : t('diff.appliedUnverified', { error: result.error ?? t('diff.noVerificationResult') });
      if (result.rescan?.llmError) {
        summary.textContent = joinMessages([summary.textContent, t('diff.modelVerificationFailed', { error: result.rescan.llmError })], ' ');
      }
      void render();
    });
  });

  rejectButton.addEventListener('click', () => {
    const state = useWorkspaceStore.getState();
    const patch = state.patch;
    if (!patch) return;
    const path = useFindingsStore.getState().findings.find((f) => f.id === patch.findingId)?.file ?? state.file?.path;
    if (!path) return;
    setBusy(rejectButton, true);
    void controller.rejectPatch(path).then((rejected) => {
      setBusy(rejectButton, false);
      if (rejected && useWorkspaceStore.getState().patch === patch) {
        useWorkspaceStore.getState().setPatch(null);
      }
    });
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
    download(patch.unified, 'text/x-patch', 'aisai-fix.patch');
  });

  savePrButton.addEventListener('click', () => {
    if (!review) return;
    const md = (value: string): string => value.replace(/\s+/g, ' ').replace(/[<>&]/g, (char) =>
      char === '<' ? '&lt;' : char === '>' ? '&gt;' : '&amp;',
    ).replace(/[!#*()[\]_`\\]/g, '\\$&');
    const format = (items: Finding[]): string => items.length
      ? items.map((f) => `- ${md(f.rule)} · ${md(f.tool)} · line ${f.startLine} · ${md(f.message)}`).join('\n')
      : '- None';
    const verification = review.result.rescan;
    const text = [
      '## Summary', `Update ${md(review.path)}.`,
      '## Rationale', md(review.patch.summary || 'Address the finding identified during the AISAI audit.'),
      '## Findings before', format(review.before),
      '## Findings after', verification ? format(review.after) : 'Verification was unavailable.',
      '## Verification', verification
        ? `${verification.resolved.length} resolved, ${verification.introduced.length} introduced, ${verification.unchanged} unchanged in the rescan.`
        : `The patch applied. ${md(review.result.error ?? 'The rescan did not return a result.')}`,
      ...(verification?.llmError ? [`Model verification was incomplete. ${md(verification.llmError)}`] : []),
    ].join('\n\n');
    download(text + '\n', 'text/markdown', 'aisai-pull-request.md');
  });

  function download(content: string, type: string, filename: string): void {
    const blob = new Blob([content], { type });
    const url = URL.createObjectURL(blob);
    const anchor = document.createElement('a');
    anchor.href = url;
    anchor.download = filename;
    document.body.appendChild(anchor);
    anchor.click();
    anchor.remove();
    setTimeout(() => URL.revokeObjectURL(url), 5000);
  }

  toolbar.append(splitButton, unifiedButton, h('span', { class: 'grow' }), summary, copyButton, saveButton, savePrButton, rejectButton, verifyOption, applyButton);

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
    const version = ++renderVersion;
    const patch = useWorkspaceStore.getState().patch;
    const applied = review?.patch === patch ? review : null;
    toolbar.hidden = !patch;
    savePrButton.hidden = !applied;
    applyButton.hidden = !!applied;
    applyButton.disabled = !patch?.valid || useAuditStore.getState().busy === 'apply';
    verifyModel.disabled = applyButton.disabled;
    verifyOption.hidden = !!applied;
    rejectButton.hidden = !!applied;
    if (!applied) summary.textContent = '';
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

    if (applied) {
      const list = (heading: string, findings: Finding[]): HTMLElement => h(
        'section', {},
        h('h3', { text: heading }),
        findings.length
          ? h('ul', {}, ...findings.map((f) => h('li', { text: `${f.tool} · ${f.message} (L${f.startLine})` })))
          : h('p', { text: t('diff.noFindings') }),
      );
      fragment.append(h('div', { class: 'diff-side' },
        list(t('diff.findingsBefore'), applied.before),
        applied.result.rescan ? list(t('diff.findingsAfter'), applied.after) : null,
      ));
    }

    // Wait for all the highlights to finish before swapping the DOM, so
    // the user never sees a flash of plain text.
    await Promise.all(pending);
    if (version === renderVersion) body.replaceChildren(fragment);
  };

  function signFor(kind: string): string {
    if (kind === 'add') return '+';
    if (kind === 'remove') return '-';
    return ' ';
  }

  const unsubscribe = useWorkspaceStore.subscribe((state, previous) => {
    if (state.patch !== previous.patch) {
      review = null;
      verifyModel.checked = false;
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
      renderVersion++;
      unsubscribe();
      unsubscribeFindings();
      unsubscribeAudit();
    },
  };
}
