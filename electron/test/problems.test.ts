/**
 * W19 frontend unit tests:
 *  - Problem matchers (Go, TypeScript/ESLint, Python tracebacks/ruff, Rust/Cargo, GCC/Clang)
 *  - Clickable file:line link extraction
 *  - Problems panel filtering, sorting, and jump-to-line navigation
 *  - Local-only enforcement in Problems panel UI
 */

// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { EditorView } from '@codemirror/view';

import type { ApiClient } from '../src/api/client';
import type { Audit, Event as ApiEvent } from '../src/api/types';
import { AppController } from '../src/app';
import { findFileLinks, parseDiagnosticsOutput } from '../src/lib/problemMatcher';
import { useAuditStore } from '../src/state/audit';
import { usePrefsStore } from '../src/state/prefs';
import { selectProblemCounts, useProblemsStore, type CheckCommand, type CheckRunReport } from '../src/state/problems';
import { useWorkspaceStore } from '../src/state/workspace';
import { createCodeView } from '../src/views/codeView';
import { createProblemsPanel } from '../src/views/problemsPanel';

describe('problemMatcher', () => {
  it('parses Go compiler errors and panics', () => {
    const out = [
      'vet: ./cmd/main.go:14:9: undefined: missingFunc',
      'panic: runtime error: index out of range',
      'goroutine 1 [running]:',
      '\t/repo/cmd/main.go:42 +0x1a',
    ].join('\n');
    const diags = parseDiagnosticsOutput(out, 'check', '/repo');
    expect(diags).toHaveLength(2);
    expect(diags[0]).toMatchObject({ file: 'cmd/main.go', line: 14, col: 9, source: 'go', severity: 'error' });
    expect(diags[1]).toMatchObject({ file: 'cmd/main.go', line: 42, source: 'go-runtime', severity: 'error' });
  });

  it('parses TypeScript tsc and ESLint stylish output', () => {
    const out = [
      "src/app.ts(18,12): error TS2322: Type 'number' is not assignable to type 'string'.",
      '/repo/src/view.ts',
      '  24:7  error    Unexpected any  @typescript-eslint/no-explicit-any',
      '  30:1  warning  No console      no-console',
    ].join('\n');
    const diags = parseDiagnosticsOutput(out, 'check', '/repo');
    expect(diags).toHaveLength(3);
    expect(diags[0]).toMatchObject({ file: 'src/app.ts', line: 18, col: 12, code: 'TS2322', source: 'tsc' });
    expect(diags[1]).toMatchObject({ file: 'src/view.ts', line: 24, col: 7, source: 'eslint', severity: 'error' });
    expect(diags[2]).toMatchObject({ file: 'src/view.ts', line: 30, col: 1, source: 'eslint', severity: 'warning' });
  });

  it('parses Python tracebacks and ruff diagnostics', () => {
    const out = [
      'Traceback (most recent call last):',
      '  File "/proj/app/worker.py", line 27, in run',
      '    return 1 / 0',
      'ZeroDivisionError: division by zero',
      'app/worker.py:5:1: F401 unused import',
    ].join('\n');
    const diags = parseDiagnosticsOutput(out, 'debug', '/proj');
    expect(diags).toHaveLength(2);
    expect(diags[0]).toMatchObject({ file: 'app/worker.py', line: 27, source: 'python', severity: 'error' });
    expect(diags[1]).toMatchObject({ file: 'app/worker.py', line: 5, code: 'F401', source: 'ruff' });
  });

  it('parses Rust/Cargo and GCC/Clang diagnostics', () => {
    const out = [
      'error[E0308]: mismatched types',
      '  --> src/lib.rs:15:12',
      'native/helper.c:7:14: warning: unused variable',
    ].join('\n');
    const diags = parseDiagnosticsOutput(out, 'check');
    expect(diags).toHaveLength(2);
    expect(diags[0]).toMatchObject({ file: 'src/lib.rs', line: 15, col: 12, code: 'E0308', source: 'cargo' });
    expect(diags[1]).toMatchObject({ file: 'native/helper.c', line: 7, col: 14, source: 'clang', severity: 'warning' });
  });

  it('extracts clickable file:line links from terminal and traceback lines', () => {
    const links1 = findFileLinks('FAIL src/app.ts:42:9 error here');
    expect(links1).toHaveLength(1);
    expect(links1[0]).toMatchObject({ file: 'src/app.ts', line: 42, col: 9 });

    const links2 = findFileLinks('  File "pkg/mod.py", line 19, in main');
    expect(links2).toHaveLength(1);
    expect(links2[0]).toMatchObject({ file: 'pkg/mod.py', line: 19 });
  });
});

describe('ProblemsPanel', () => {
  beforeEach(() => {
    useProblemsStore.getState().reset();
    useProblemsStore.getState().setFilterSeverity('all');
    useAuditStore.setState({ current: null });
  });

  it('filters by severity, sorts, and jumps to line on click', () => {
    useProblemsStore.getState().addRuntimeProblems([
      { id: 'p1', file: 'b.go', line: 20, severity: 'warning', source: 'go', message: 'warn msg', origin: 'terminal' },
      { id: 'p2', file: 'a.go', line: 5, col: 3, severity: 'error', source: 'go', message: 'err msg', origin: 'terminal' },
    ]);

    const openFile = vi.fn();
    const runPreProdCheck = vi.fn();
    const panel = createProblemsPanel({
      openFile,
      runPreProdCheck,
      canRunChecks: () => true,
    });
    document.body.append(panel.element);

    expect(selectProblemCounts(useProblemsStore.getState())).toMatchObject({ errors: 1, warnings: 1, total: 2 });
    const items = panel.element.querySelectorAll<HTMLButtonElement>('.problems-item');
    expect(items).toHaveLength(2);
    // Default sort by file puts a.go before b.go.
    expect(items[0].textContent).toContain('err msg');

    // Click jumps to file and line.
    items[0].click();
    expect(openFile).toHaveBeenCalledWith('a.go', 5);

    // Filter to Warnings only.
    const warnChip = panel.element.querySelector<HTMLButtonElement>('.problems-filter-chip.is-warning');
    warnChip?.click();
    const filtered = panel.element.querySelectorAll<HTMLButtonElement>('.problems-item');
    expect(filtered).toHaveLength(1);
    expect(filtered[0].textContent).toContain('warn msg');

    panel.dispose();
    panel.element.remove();
  });

  it('disables Pre-prod check and shows explanation for downloaded packages', () => {
    useAuditStore.setState({
      current: {
        id: 'a1',
        package: 'flask',
        source: 'pypi',
        status: 'ready',
        progress: 1,
        createdAt: '',
        updatedAt: '',
        root: '/tmp/flask',
        fileCount: 1,
        chunkCount: 1,
        findingCount: 0,
        sandboxBytes: 0,
        sourcesDeleted: false,
      },
    });
    const panel = createProblemsPanel({
      openFile: vi.fn(),
      runPreProdCheck: vi.fn(),
      canRunChecks: () => false,
    });
    const runBtn = panel.element.querySelector<HTMLButtonElement>('.problems-run-btn');
    const notice = panel.element.querySelector<HTMLElement>('.problems-notice');
    expect(runBtn?.disabled).toBe(true);
    expect(notice?.hidden).toBe(false);
    expect(notice?.textContent).toContain('flask');
    panel.dispose();
  });

  it('shows a failed check at the source line and clears it after a saved fix passes', async () => {
    // CodeMirror measures text during reveal; jsdom has no range geometry.
    const rangeRects = Range.prototype.getClientRects;
    const rangeBounds = Range.prototype.getBoundingClientRect;
    Range.prototype.getClientRects ??= () => [] as unknown as DOMRectList;
    Range.prototype.getBoundingClientRect ??= () => new DOMRect();
    const autoCheckLocalDeps = usePrefsStore.getState().autoCheckLocalDeps;
    usePrefsStore.setState({ autoCheckLocalDeps: false });
    const path = 'pkgs/project/main.go';
    let content = 'package main\nfunc main() { _ = missingVariable }\n';
    const fixed = 'package main\nfunc main() {}\n';
    const audit: Audit = {
      id: 'local', package: 'project', source: 'local', status: 'ready', progress: 1,
      createdAt: '', updatedAt: '', root: '/project', fileCount: 1, chunkCount: 0,
      findingCount: 0, sandboxBytes: 0, sourcesDeleted: false,
    };
    const command: CheckCommand = { id: 'go-test', label: 'go test', kind: 'test', command: 'go' };
    const report = (): CheckRunReport => {
      const passed = content === fixed;
      return {
        id: passed ? 'fixed' : 'broken', auditId: audit.id, timestamp: '', passed,
        steps: [{
          command, status: passed ? 'pass' : 'fail', exitCode: passed ? 0 : 1, durationMs: 1,
          stderr: passed ? undefined : 'undefined: missingVariable',
        }],
        diagnostics: passed ? [] : [{
          id: 'missing', file: path, line: 2, col: 19, severity: 'error', source: 'go',
          message: 'undefined: missingVariable',
        }],
        errorCount: passed ? 0 : 1, warningCount: 0, infoCount: 0,
      };
    };
    let emit: ((event: ApiEvent) => void) | undefined;
    let releaseFailedCheck: (() => void) | undefined;
    const failedCheck = new Promise<void>((resolve) => { releaseFailedCheck = resolve; });
    const client = {
      onEvent: (handler: typeof emit) => { emit = handler; return () => { emit = undefined; }; },
      request: async (method: string, url: string, body?: { path: string; content: string }): Promise<unknown> => {
        if (url === '/api/audits') return { audits: [audit] };
        switch (url.replace('/api/audits/local', '')) {
          case '': return { audit };
          case '/graph': return { graph: { nodes: [], edges: [] } };
          case '/files': return { tree: { name: 'project', path, type: 'file' } };
          case '/findings': return { findings: [], total: 0 };
          case '/advisories': return { advisories: [] };
          case '/checks': return { commands: [command] };
          case '/checks/run':
            if (content !== fixed) await failedCheck;
            return { report: report() };
          case `/file?path=${encodeURIComponent(path)}`:
            return { file: { path, lines: content.split('\n'), language: 'go' } };
          case `/ast?path=${encodeURIComponent(path)}`: return { ast: { path, nodes: [], edges: [] } };
          case '/file':
            if (method !== 'PUT' || body?.path !== path) throw new Error('Unexpected save target');
            content = body.content;
            return {};
          default: throw new Error(`Unexpected request: ${method} ${url}`);
        }
      },
    } as unknown as ApiClient;
    const controller = new AppController(client);
    const code = document.createElement('div');
    const codeView = createCodeView(controller, code);
    const problems = createProblemsPanel({
      openFile: (file, line) => controller.openFile(file, line),
      runPreProdCheck: () => controller.runPreProdCheck(),
      canRunChecks: () => controller.canRunChecks(),
    });
    document.body.append(code, problems.element);
    try {
      await controller.bootstrap();
      const run = problems.element.querySelector<HTMLButtonElement>('.problems-run-btn')!;
      expect(run.disabled).toBe(false);
      run.click();
      expect(run.disabled).toBe(true);
      const step = report().steps[0];
      emit?.({ type: 'check.progress', auditId: 'other', data: step });
      expect(problems.element.querySelector('.problems-step-badge')).toBeNull();
      emit?.({ type: 'check.progress', auditId: audit.id, data: step });
      expect(problems.element.querySelector('.problems-step-badge.is-fail')).not.toBeNull();
      expect(problems.element.querySelector('.problems-check-output')?.textContent).toContain('undefined: missingVariable');
      expect(useProblemsStore.getState().report).toBeNull();
      releaseFailedCheck?.();
      const findProblem = () => problems.element.querySelector<HTMLButtonElement>('.problems-item');
      await vi.waitFor(() => {
        expect(useProblemsStore.getState().checkError).toBeNull();
        expect(findProblem()?.textContent ?? '').toContain('undefined: missingVariable');
      });
      findProblem()?.click();
      await vi.waitFor(() => {
        expect(useWorkspaceStore.getState()).toMatchObject({ file: { path }, jumpLine: 2 });
        expect(code.querySelector('.cm-diag-error')?.closest('.cm-line')?.textContent ?? '').toContain('missingVariable');
      });

      const editor = EditorView.findFromDOM(code.querySelector<HTMLElement>('.cm-editor')!)!;
      editor.dispatch({ changes: { from: 0, to: editor.state.doc.length, insert: fixed } });
      const save = () => Array.from(code.querySelectorAll('button')).find((button) => button.textContent === 'Save');
      expect(save()).toBeDefined();
      save()?.click();
      await vi.waitFor(() => expect(save()).toBeUndefined());
      run.click();
      await vi.waitFor(() => expect(problems.element.querySelector('.problems-step-badge.is-pass')).not.toBeNull());
      expect(findProblem()).toBeNull();
      expect(code.querySelector('.cm-diag-error')).toBeNull();
      expect(problems.element.querySelector('.problems-check-output')?.textContent).toBe('');
    } finally {
      releaseFailedCheck?.();
      problems.dispose();
      codeView.dispose();
      problems.element.remove();
      code.remove();
      controller.dispose();
      usePrefsStore.setState({ autoCheckLocalDeps });
      Range.prototype.getClientRects = rangeRects;
      Range.prototype.getBoundingClientRect = rangeBounds;
    }
  });
});
