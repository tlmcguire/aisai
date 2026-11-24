/**
 * The vulnerabilities of the open audit's dependencies, from the advisory
 * database (OSV, GHSA, EPSS/KEV, and W12 malicious-package signals).
 *
 * "Nothing found" and "not checked yet" are different answers, so the store
 * keeps both: a local project is only checked when the person asks (or opts in
 * via Settings -> autoCheckLocalDeps), because checking sends dependency names
 * and versions to osv.dev.
 */

import { create } from 'zustand';

import type { Advisory } from '../api/types';

export type AdvisoryStatus = 'unknown' | 'checking' | 'ready' | 'error';

export interface AdvisoryState {
  list: Advisory[];
  status: AdvisoryStatus;
  /** How many packages the last check looked up. */
  checked: number;
  error: string | null;
  /** W15: withdrawn advisories are hidden by default. */
  showWithdrawn: boolean;
  /** W11: filter to only reachable/imported/referenced vulnerable dependencies. */
  onlyReachable: boolean;
  /** W13: show only advisories published after the audit's historical cutoff. */
  afterCutoffOnly: boolean;
  setList: (list: Advisory[], checked: number, fetched: boolean) => void;
  setChecking: () => void;
  setError: (error: string) => void;
  setShowWithdrawn: (show: boolean) => void;
  setOnlyReachable: (only: boolean) => void;
  setAfterCutoffOnly: (after: boolean) => void;
  reset: () => void;
}

export const useAdvisoryStore = create<AdvisoryState>((set) => ({
  list: [],
  status: 'unknown',
  checked: 0,
  error: null,
  showWithdrawn: false,
  onlyReachable: false,
  afterCutoffOnly: false,
  setList: (list, checked, fetched) => set({ list, checked, status: fetched ? 'ready' : 'unknown', error: null }),
  setChecking: () => set({ status: 'checking', error: null }),
  setError: (error) => set({ status: 'error', error }),
  setShowWithdrawn: (showWithdrawn) => set({ showWithdrawn }),
  setOnlyReachable: (onlyReachable) => set({ onlyReachable }),
  setAfterCutoffOnly: (afterCutoffOnly) => set({ afterCutoffOnly }),
  reset: () => set({ list: [], status: 'unknown', checked: 0, error: null, afterCutoffOnly: false }),
}));

const SEVERITY_ORDER = ['critical', 'high', 'medium', 'low', 'info'];

/** Whether an advisory is a malicious-package signal (W12). */
export function isMaliciousAdvisory(a: Advisory): boolean {
  return a.kind === 'malicious' || a.id.startsWith('MAL-');
}

/** Whether an advisory is considered reachable (or unknown/unanalyzed) for W11 filtering. */
export function isReachableAdvisory(a: Advisory): boolean {
  const status = a.reach?.status;
  if (!status) return true;
  return status !== 'unreachable' && status !== 'not-referenced' && status !== 'not-imported';
}

/**
 * Splits advisories into those published on/before cutoffIso and those
 * published after cutoffIso ("known later, still present then", W13).
 */
export function splitAdvisoriesByCutoff(
  list: Advisory[],
  cutoffIso: string | undefined,
): { atCutoff: Advisory[]; afterCutoff: Advisory[] } {
  if (!cutoffIso) return { atCutoff: list, afterCutoff: [] };
  const cutoffMs = Date.parse(cutoffIso);
  if (Number.isNaN(cutoffMs)) return { atCutoff: list, afterCutoff: [] };
  const atCutoff: Advisory[] = [];
  const afterCutoff: Advisory[] = [];
  for (const a of list) {
    const pubMs = a.published ? Date.parse(a.published) : Number.NaN;
    if (!Number.isNaN(pubMs) && pubMs > cutoffMs) {
      afterCutoff.push(a);
    } else {
      atCutoff.push(a);
    }
  }
  return { atCutoff, afterCutoff };
}

/**
 * Advisories ordered with MAL- / malicious-package signals first (W12),
 * then worst severity first, then by package and ID.
 */
export function sortAdvisories(list: Advisory[]): Advisory[] {
  return [...list].sort((a, b) => {
    const am = isMaliciousAdvisory(a) ? 0 : 1;
    const bm = isMaliciousAdvisory(b) ? 0 : 1;
    if (am !== bm) return am - bm;
    const s = SEVERITY_ORDER.indexOf(a.severity) - SEVERITY_ORDER.indexOf(b.severity);
    if (s !== 0) return s;
    return (a.package ?? '').localeCompare(b.package ?? '') || a.id.localeCompare(b.id);
  });
}

/** Filters advisories according to withdrawn (W15), reachability (W11), and cutoff timing (W13). */
export function filterAdvisories(
  list: Advisory[],
  opts: { showWithdrawn?: boolean; onlyReachable?: boolean; afterCutoffOnly?: boolean; cutoffIso?: string },
): Advisory[] {
  const base = opts.afterCutoffOnly && opts.cutoffIso
    ? splitAdvisoriesByCutoff(list, opts.cutoffIso).afterCutoff
    : list;
  return sortAdvisories(
    base.filter((a) => {
      if (!opts.showWithdrawn && a.withdrawn) return false;
      if (opts.onlyReachable && !isReachableAdvisory(a)) return false;
      return true;
    }),
  );
}

/** A package name and version out of a PURL ("pkg:cargo/time@0.1.43" is "time 0.1.43"). */
export function packageLabel(purl: string | undefined): string {
  if (!purl) return '';
  const body = purl.replace(/^pkg:[^/]+\//, '');
  const at = body.lastIndexOf('@');
  return at > 0 ? `${body.slice(0, at)} ${body.slice(at + 1)}` : body;
}
