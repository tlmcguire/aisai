// @vitest-environment jsdom
import { expect, it } from 'vitest';

import type { ApiClient } from '../src/api/client';
import { AppController } from '../src/app';
import { useWorkspaceStore } from '../src/state/workspace';

it('keeps a slower source response from replacing the latest file and AST', async () => {
  let releaseFirst: ((value: unknown) => void) | undefined;
  const firstResponse = new Promise((resolve) => { releaseFirst = resolve; });
  const client = {
    request: async (_method: string, url: string): Promise<unknown> => {
      if (url.endsWith('file?path=first.py')) return firstResponse;
      if (url.endsWith('file?path=latest.py')) {
        return { file: { path: 'latest.py', language: 'python', lines: ['latest = True'] } };
      }
      if (url.endsWith('ast?path=latest.py')) return { ast: { path: 'latest.py', language: 'python', nodes: [], edges: [] } };
      if (url.endsWith('/graph')) return { graph: { nodes: [], edges: [] } };
      if (url.endsWith('/findings')) return { findings: [], total: 0 };
      if (url.endsWith('/advisories')) return { advisories: [] };
      if (url.endsWith('/files')) return { tree: { name: 'demo', path: '', type: 'dir' } };
      return { audit: { id: 'demo', status: 'ready', source: 'registry' } };
    },
  } as unknown as ApiClient;
  const controller = new AppController(client);
  await controller.selectAudit('demo');
  const first = controller.openFile('first.py', 7);
  await controller.openFile('latest.py', 2);
  releaseFirst?.({ file: { path: 'first.py', language: 'python', lines: [] } });
  await first;

  const workspace = useWorkspaceStore.getState();
  expect(workspace.file?.path).toBe('latest.py');
  expect(workspace.ast?.path).toBe('latest.py');
  expect(workspace.jumpLine).toBe(2);
  expect(workspace.loading).toBe(false);
});
