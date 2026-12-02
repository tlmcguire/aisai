/**
 * Unified Problems / Diagnostics state for W19.
 *
 * Merges:
 *  - Inline editor diagnostics from W18 (`codeEditor.ts`)
 *  - Pre-prod check results (compile / typecheck / lint / test)
 *  - Runtime diagnostics parsed from terminal output and debug console
 *
 * Kept strictly separate from security audit findings (`state/findings.ts`)
 * so fixing a compile error never hides or overwrites security findings.
 */

import { create } from 'zustand';

import type { ProblemItem, ProblemSeverity } from '../lib/problemMatcher';

export interface CheckCommand {
  id: string;
  label: string;
  kind: 'compile' | 'typecheck' | 'lint' | 'test';
  command: string;
  args?: string[];
  dir?: string;
}

export interface CheckStepResult {
  command: CheckCommand;
  status: 'pass' | 'fail' | 'error';
  exitCode: number;
  stdout?: string;
  stderr?: string;
  durationMs: number;
  diagnostics?: Array<{
    id: string;
    file: string;
    line: number;
    col?: number;
    severity: ProblemSeverity;
    source: string;
    code?: string;
    message: string;
  }>;
}

export interface CheckRunReport {
  id: string;
  auditId: string;
  timestamp: string;
  passed: boolean;
  steps: CheckStepResult[];
  diagnostics: Array<{
    id: string;
    file: string;
    line: number;
    col?: number;
    severity: ProblemSeverity;
    source: string;
    code?: string;
    message: string;
  }>;
  errorCount: number;
  warningCount: number;
  infoCount: number;
}

export interface RuntimeLogEntry {
  timestamp: string;
  command: string;
  kind: 'preprod' | 'debug' | 'terminal';
  exitCode: number;
  errorCount: number;
  warningCount: number;
}

export type ProblemSortBy = 'file' | 'severity' | 'line';
export type ProblemFilterSeverity = 'all' | ProblemSeverity;

const SEV_ORDER: Record<ProblemSeverity, number> = {
  error: 0,
  warning: 1,
  info: 2,
};

export interface ProblemsState {
  /** W18 inline editor diagnostics keyed by workspace-relative file path. */
  inlineByFile: Record<string, ProblemItem[]>;
  /** Diagnostics from the latest pre-prod check run. */
  checkProblems: ProblemItem[];
  /** Diagnostics parsed from terminal output or debug console / exceptions. */
  runtimeProblems: ProblemItem[];
  /** Auto-detected pre-prod check commands for the active local project. */
  detectedCommands: CheckCommand[];
  /** Latest persisted pre-prod check report. */
  report: CheckRunReport | null;
  /** Steps that have finished in the current run while its report is pending. */
  checkSteps: CheckStepResult[];
  /** Structured runtime diagnostic log for fix-and-rerun comparisons. */
  runtimeLog: RuntimeLogEntry[];
  /** Whether a pre-prod check is currently executing. */
  checking: boolean;
  /** Error message if pre-prod checks could not run or were refused. */
  checkError: string | null;
  /** Active severity filter in the Problems panel. */
  filterSeverity: ProblemFilterSeverity;
  /** Active sort order in the Problems panel. */
  sortBy: ProblemSortBy;
  /** Latest uncaught exception banner info when debugging pauses on an exception. */
  activeException: { message: string; file?: string; line?: number } | null;

  setInlineForFile: (file: string, items: ProblemItem[]) => void;
  setCheckState: (commands: CheckCommand[], report: CheckRunReport | null, log: RuntimeLogEntry[]) => void;
  recordCheckStep: (step: CheckStepResult) => void;
  setChecking: (checking: boolean) => void;
  setCheckError: (error: string | null) => void;
  addRuntimeProblems: (items: ProblemItem[]) => void;
  recordRuntimeLog: (entry: RuntimeLogEntry) => void;
  clearRuntimeProblems: () => void;
  setActiveException: (exc: { message: string; file?: string; line?: number } | null) => void;
  setFilterSeverity: (sev: ProblemFilterSeverity) => void;
  setSortBy: (sort: ProblemSortBy) => void;
  reset: () => void;
}

function reportToProblems(report: CheckRunReport | null): ProblemItem[] {
  if (!report?.diagnostics?.length) return [];
  return report.diagnostics.map((d) => ({
    id: d.id,
    file: d.file,
    line: d.line,
    col: d.col,
    severity: d.severity,
    source: d.source,
    code: d.code,
    message: d.message,
    origin: 'check' as const,
  }));
}

export const useProblemsStore = create<ProblemsState>((set) => ({
  inlineByFile: {},
  checkProblems: [],
  runtimeProblems: [],
  detectedCommands: [],
  report: null,
  checkSteps: [],
  runtimeLog: [],
  checking: false,
  checkError: null,
  filterSeverity: 'all',
  sortBy: 'file',
  activeException: null,

  setInlineForFile: (file, items) =>
    set((state) => ({
      inlineByFile: { ...state.inlineByFile, [file]: items },
    })),

  setCheckState: (commands, report, log) =>
    set({
      detectedCommands: commands,
      report,
      checkProblems: reportToProblems(report),
      runtimeLog: log,
      checkError: null,
    }),

  recordCheckStep: (step) => set((state) => ({ checkSteps: [...state.checkSteps, step] })),

  setChecking: (checking) => set({ checking, checkSteps: [] }),
  setCheckError: (checkError) => set({ checkError }),

  addRuntimeProblems: (items) =>
    set((state) => {
      if (!items.length) return state;
      const byId = new Map<string, ProblemItem>();
      for (const existing of state.runtimeProblems) byId.set(existing.id, existing);
      for (const next of items) byId.set(next.id, next);
      return { runtimeProblems: Array.from(byId.values()).slice(-200) };
    }),

  recordRuntimeLog: (entry) =>
    set((state) => ({
      runtimeLog: [...state.runtimeLog, entry].slice(-30),
    })),

  clearRuntimeProblems: () => set({ runtimeProblems: [], activeException: null }),
  setActiveException: (activeException) => set({ activeException }),
  setFilterSeverity: (filterSeverity) => set({ filterSeverity }),
  setSortBy: (sortBy) => set({ sortBy }),

  reset: () =>
    set({
      inlineByFile: {},
      checkProblems: [],
      runtimeProblems: [],
      detectedCommands: [],
      report: null,
      checkSteps: [],
      runtimeLog: [],
      checking: false,
      checkError: null,
      activeException: null,
    }),
}));

/** Returns all merged, deduplicated problems across inline, check, and runtime sources. */
export function selectAllProblems(state: ProblemsState): ProblemItem[] {
  const byKey = new Map<string, ProblemItem>();
  const add = (p: ProblemItem): void => {
    const key = `${p.file}:${p.line}:${p.col ?? 0}:${p.severity}:${p.message}`;
    if (!byKey.has(key)) byKey.set(key, p);
  };
  for (const p of state.checkProblems) add(p);
  for (const p of state.runtimeProblems) add(p);
  for (const list of Object.values(state.inlineByFile)) {
    for (const p of list) add(p);
  }
  return Array.from(byKey.values());
}

/** Returns filtered and sorted problems for the Problems panel. */
export function selectFilteredProblems(state: ProblemsState): ProblemItem[] {
  const all = selectAllProblems(state);
  const filtered =
    state.filterSeverity === 'all' ? all : all.filter((p) => p.severity === state.filterSeverity);
  return filtered.sort((a, b) => {
    if (state.sortBy === 'severity') {
      return SEV_ORDER[a.severity] - SEV_ORDER[b.severity] || a.file.localeCompare(b.file) || a.line - b.line;
    }
    if (state.sortBy === 'line') {
      return a.line - b.line || a.file.localeCompare(b.file);
    }
    return a.file.localeCompare(b.file) || a.line - b.line || SEV_ORDER[a.severity] - SEV_ORDER[b.severity];
  });
}

/** Returns external (check + runtime) problems for one file, for syncing into CodeMirror squiggles. */
export function selectExternalProblemsForFile(state: ProblemsState, file: string): ProblemItem[] {
  const out: ProblemItem[] = [];
  const seen = new Set<string>();
  for (const p of [...state.checkProblems, ...state.runtimeProblems]) {
    if (p.file !== file) continue;
    const key = `${p.line}:${p.col ?? 0}:${p.severity}:${p.message}`;
    if (seen.has(key)) continue;
    seen.add(key);
    out.push(p);
  }
  return out;
}

/** Counts total errors, warnings, and info items across all sources. */
export function selectProblemCounts(state: ProblemsState): { errors: number; warnings: number; infos: number; total: number } {
  const all = selectAllProblems(state);
  let errors = 0;
  let warnings = 0;
  let infos = 0;
  for (const p of all) {
    if (p.severity === 'error') errors++;
    else if (p.severity === 'warning') warnings++;
    else infos++;
  }
  return { errors, warnings, infos, total: all.length };
}

/** Counts errors and warnings per file path for file-tree badges. */
export function selectProblemCountsByFile(state: ProblemsState): Map<string, { errors: number; warnings: number }> {
  const map = new Map<string, { errors: number; warnings: number }>();
  for (const p of selectAllProblems(state)) {
    const entry = map.get(p.file) ?? { errors: 0, warnings: 0 };
    if (p.severity === 'error') entry.errors++;
    else if (p.severity === 'warning') entry.warnings++;
    map.set(p.file, entry);
  }
  return map;
}
