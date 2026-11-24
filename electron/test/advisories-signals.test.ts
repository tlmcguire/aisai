/**
 * Unit tests for W11 reachability filtering, W12 MAL- sorting, W15 withdrawn
 * advisory toggling, and W17 opt-in autoCheckLocalDeps preference.
 */

import { describe, expect, it } from 'vitest';

import type { Advisory } from '../src/api/types';
import { filterAdvisories, isMaliciousAdvisory, isReachableAdvisory, sortAdvisories } from '../src/state/advisories';
import { usePrefsStore } from '../src/state/prefs';

describe('W11/W12/W15 advisory sorting and filtering', () => {
  const sample: Advisory[] = [
    {
      id: 'CVE-2026-1001',
      source: 'osv',
      summary: 'Critical reachable CVE',
      severity: 'critical',
      package: 'pkg:pypi/demo@1.0.0',
      reach: { level: 'call', status: 'reachable' },
    },
    {
      id: 'CVE-2026-1002',
      source: 'osv',
      summary: 'High unreachable CVE',
      severity: 'high',
      package: 'pkg:pypi/demo@1.0.0',
      reach: { level: 'call', status: 'unreachable', reason: 'not called' },
    },
    {
      id: 'MAL-2026-9001',
      source: 'osv',
      summary: 'Malicious install script',
      severity: 'medium',
      kind: 'malicious',
      package: 'pkg:npm/evil@0.1.0',
    },
    {
      id: 'CVE-2026-1003',
      source: 'osv',
      summary: 'Withdrawn CVE',
      severity: 'low',
      withdrawn: true,
    },
  ];

  it('sorts MAL- and malicious-kind advisories above CVEs (W12)', () => {
    const sorted = sortAdvisories(sample);
    expect(isMaliciousAdvisory(sorted[0])).toBe(true);
    expect(sorted[0].id).toBe('MAL-2026-9001');
    expect(sorted[1].id).toBe('CVE-2026-1001');
  });

  it('hides withdrawn advisories by default and shows them when toggled (W15)', () => {
    const hidden = filterAdvisories(sample, { showWithdrawn: false });
    expect(hidden.some((a) => a.id === 'CVE-2026-1003')).toBe(false);

    const shown = filterAdvisories(sample, { showWithdrawn: true });
    expect(shown.some((a) => a.id === 'CVE-2026-1003')).toBe(true);
  });

  it('filters out unreachable advisories when onlyReachable is enabled (W11)', () => {
    expect(isReachableAdvisory(sample[0])).toBe(true);
    expect(isReachableAdvisory(sample[1])).toBe(false);

    const reachableOnly = filterAdvisories(sample, { onlyReachable: true });
    expect(reachableOnly.map((a) => a.id)).toEqual(['MAL-2026-9001', 'CVE-2026-1001']);
  });
});

describe('W17 autoCheckLocalDeps preference', () => {
  it('defaults to false so local dependency names are never sent without opt-in', () => {
    expect(usePrefsStore.getState().autoCheckLocalDeps).toBe(false);
  });
});
