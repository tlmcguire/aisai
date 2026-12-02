// @vitest-environment jsdom
import { expect, it } from 'vitest';

import type { Finding, GraphNode } from '../src/api/types';
import type { AppController } from '../src/app';
import { useFindingsStore } from '../src/state/findings';
import { useAdvisoryStore } from '../src/state/advisories';
import { useGraphStore } from '../src/state/graph';
import { useWorkspaceStore } from '../src/state/workspace';
import { createFileTree } from '../src/views/fileTree';
import { createFindingsRail } from '../src/views/findingsRail';

it('scopes the file tree and findings to the selected dependency and restores both when cleared', () => {
  const packages: GraphNode[] = ['alpha', 'beta'].map((name) => ({
    id: `pkg:pypi/${name}@1`, label: name, name, version: '1',
    direct: true, maxSeverity: 'medium', findingCount: 1, vulnCount: 0,
  }));
  useGraphStore.getState().setGraph({ nodes: packages, edges: [] });
  useWorkspaceStore.getState().setTree({
    type: 'dir', name: 'audit', path: '', children: packages.map((pkg) => ({
      type: 'dir', name: pkg.name, path: pkg.name, package: pkg.id, children: [{
        type: 'file', name: `${pkg.name}.py`, path: `${pkg.name}/${pkg.name}.py`, package: pkg.id,
      }],
    })),
  });
  useWorkspaceStore.getState().expand(packages.map((pkg) => pkg.name));
  const findings: Finding[] = packages.map((pkg) => ({
    id: pkg.name, rule: 'rule', tool: 'aisai', severity: 'medium', confidence: 1,
    file: `${pkg.name}/${pkg.name}.py`, startLine: 1, endLine: 1, package: pkg.id,
    message: `Finding in ${pkg.name}`, evidence: {}, state: 'open', verified: true,
  }));
  useFindingsStore.getState().setFindings(findings, findings.length);
  const controller = {} as AppController;
  const files = createFileTree(controller, document.createElement('div'));
  const rail = createFindingsRail(controller, document.createElement('div'));
  try {
    useGraphStore.getState().select(packages[1].id);
    expect(files.element.querySelector('.tree')?.textContent).toContain('beta.py');
    expect(files.element.querySelector('.tree')?.textContent).not.toContain('alpha.py');
    expect(rail.element.querySelectorAll('.finding-card')).toHaveLength(1);
    expect(rail.element.querySelector('.finding-card')?.textContent).toContain('Finding in beta');
    useFindingsStore.getState().select('beta');
    useAdvisoryStore.getState().setList(packages.map((pkg) => ({
      id: `CVE-${pkg.name}`, package: pkg.id, severity: 'medium', summary: '', source: 'OSV',
      reach: { level: 'call', status: 'reachable', callPath: [`main (${pkg.name}.py:1)`, 'handle (app.py:5)'] },
    })), packages.length, true);
    const paths = rail.element.querySelector('.finding-call-paths');
    expect(paths?.textContent).toContain('CVE-beta');
    expect(paths?.textContent).not.toContain('CVE-alpha');
    expect([...paths!.querySelectorAll('ol li')].map((entry) => entry.textContent)).toEqual([
      'main (beta.py:1)', 'handle (app.py:5)',
    ]);
    useAdvisoryStore.getState().reset();
    expect(rail.element.querySelector('.finding-call-paths')).toBeNull();
    useWorkspaceStore.getState().toggleExpanded('beta');
    expect(files.element.querySelector('.tree')?.textContent).not.toContain('beta.py');
    useWorkspaceStore.getState().toggleExpanded('beta');
    files.element.querySelector<HTMLButtonElement>('button:not([hidden]):last-child')?.click();
    expect(useGraphStore.getState().selectedId).toBeNull();
    expect(files.element.querySelector('.tree')?.textContent).toContain('alpha.py');
    expect(rail.element.querySelectorAll('.finding-card')).toHaveLength(2);
  } finally {
    useAdvisoryStore.getState().reset();
    files.dispose();
    rail.dispose();
  }
});
