// @vitest-environment jsdom
import { expect, it, vi } from 'vitest';

import type { AppController } from '../src/app';
import { isMac } from '../src/lib/shortcuts';
import { useUiStore } from '../src/state/ui';
import { useWorkspaceStore } from '../src/state/workspace';
import { createAstView } from '../src/views/astView';
import { installShortcuts } from '../src/views/shortcuts';

it('routes keyboard commands to the findings field, file tree and syntax tree', () => {
  const root = document.createElement('main');
  root.innerHTML = '<input data-findings-search><button class="tree-row" tabindex="0">File</button>';
  document.body.append(root);
  vi.stubGlobal('aisai', { onMenuCommand: () => () => {} });
  const oldShow = HTMLDialogElement.prototype.showModal;
  const oldClose = HTMLDialogElement.prototype.close;
  HTMLDialogElement.prototype.showModal ??= function () { this.setAttribute('open', ''); };
  HTMLDialogElement.prototype.close ??= function () { this.removeAttribute('open'); };
  const dispose = installShortcuts({} as AppController, root);
  const modifiers = isMac() ? { metaKey: true } : { ctrlKey: true };
  const press = (target: EventTarget, code: string, options: KeyboardEventInit = {}): void => {
    target.dispatchEvent(new KeyboardEvent('keydown', { key: code, bubbles: true, cancelable: true, ...options }));
  };
  try {
    useUiStore.getState().setPaneHidden('findings', true);
    press(root, 'f', modifiers);
    const findings = root.querySelector('[data-findings-search]');
    expect(document.activeElement).toBe(findings);
    expect(useUiStore.getState().hiddenPanes).not.toContain('findings');
    press(findings!, 'g');
    press(findings!, 'f');
    expect(document.activeElement).toBe(findings);

    useUiStore.getState().setPaneHidden('deps', true);
    const file = root.querySelector('.tree-row');
    press(root, 'g');
    press(root, 'f');
    expect(document.activeElement).toBe(file);
    expect(useUiStore.getState().hiddenPanes).not.toContain('deps');

    press(file!, 'P', { ...modifiers, shiftKey: true });
    const search = root.querySelector<HTMLInputElement>('dialog[open] input')!;
    expect(document.activeElement).toBe(search);
    search.value = 'AST';
    search.dispatchEvent(new Event('input', { bubbles: true }));
    press(search, 'Enter');
    expect(useUiStore.getState().activeTab).toBe('ast');
    expect(root.querySelector('dialog[open]')).toBeNull();
  } finally {
    dispose();
    HTMLDialogElement.prototype.showModal = oldShow;
    HTMLDialogElement.prototype.close = oldClose;
    vi.unstubAllGlobals();
    root.remove();
  }
});

it('moves between AST parents and children and opens a node with the keyboard', () => {
  vi.stubGlobal('ResizeObserver', class { observe() {} disconnect() {} });
  vi.stubGlobal('CSS', { escape: (value: string) => value });
  const workspace = useWorkspaceStore.getState();
  workspace.setFile({ path: 'sample.py', language: 'python', lines: ['start()', 'stop()'] });
  workspace.setAst({
    path: 'sample.py',
    edges: [],
    nodes: [
      { id: 'root', type: 'module', label: 'module', startLine: 1, endLine: 2, depth: 1 },
      { id: 'start', parentId: 'root', type: 'call', label: 'start', startLine: 1, endLine: 1, depth: 2 },
      { id: 'stop', parentId: 'root', type: 'call', label: 'stop', startLine: 2, endLine: 2, depth: 2 },
    ],
  });
  const openFile = vi.fn();
  const container = document.createElement('div');
  document.body.append(container);
  const view = createAstView({ openFile } as unknown as AppController, container);
  const focusedId = () => (document.activeElement as HTMLElement).dataset.id;
  const press = (key: string) => document.activeElement?.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true }));
  try {
    container.querySelector<HTMLElement>('[role="treeitem"][tabindex="0"]')?.focus();
    expect(focusedId()).toBe('root');
    press('ArrowRight');
    expect(focusedId()).toBe('start');
    press('ArrowRight');
    expect(focusedId()).toBe('start');
    press('ArrowLeft');
    expect(focusedId()).toBe('root');
    press('ArrowLeft');
    expect(focusedId()).toBe('root');
    expect(container.querySelectorAll('[role="treeitem"]')).toHaveLength(1);
    press('ArrowRight');
    expect(focusedId()).toBe('root');
    press('End');
    expect(focusedId()).toBe('stop');
    press('Enter');
    expect(openFile).toHaveBeenCalledWith('sample.py', 2);
  } finally {
    view.dispose();
    container.remove();
    workspace.setFile(null);
    workspace.setAst(null);
    vi.unstubAllGlobals();
  }
});
