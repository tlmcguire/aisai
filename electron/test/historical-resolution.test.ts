/**
 * W13 frontend unit tests: historical cutoff advisory timing split and
 * afterCutoffOnly filtering.
 */

import { describe, expect, it } from 'vitest';

import type { Advisory } from '../src/api/types';
import { filterAdvisories, splitAdvisoriesByCutoff } from '../src/state/advisories';

describe('W13 historical cutoff advisory timing', () => {
  const cutoff = '2021-05-11T18:00:00Z';
  const advs: Advisory[] = [
    {
      id: 'CVE-2020-1111',
      source: 'osv',
      summary: 'Known before release cutoff',
      severity: 'high',
      published: '2020-08-01T00:00:00Z',
    },
    {
      id: 'CVE-2023-2222',
      source: 'osv',
      summary: 'Disclosed years after release cutoff',
      severity: 'critical',
      published: '2023-06-15T00:00:00Z',
    },
  ];

  it('splits advisories into known at cutoff vs published after cutoff', () => {
    const { atCutoff, afterCutoff } = splitAdvisoriesByCutoff(advs, cutoff);
    expect(atCutoff.map((a) => a.id)).toEqual(['CVE-2020-1111']);
    expect(afterCutoff.map((a) => a.id)).toEqual(['CVE-2023-2222']);
  });

  it('filters to only post-cutoff advisories when afterCutoffOnly is enabled', () => {
    const post = filterAdvisories(advs, { afterCutoffOnly: true, cutoffIso: cutoff });
    expect(post.map((a) => a.id)).toEqual(['CVE-2023-2222']);
  });
});
