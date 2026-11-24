// @vitest-environment jsdom
/**
 * Auto-pairing brackets and quotes (W18).
 */

import { describe, expect, it } from 'vitest';
import { EditorState } from '@codemirror/state';
import { EditorView } from '@codemirror/view';

import { autoPairsExtension } from '../src/lib/autoPairs';

function makeView(doc: string, enabled: boolean, anchor = doc.length, head = anchor): EditorView {
  const host = document.createElement('div');
  return new EditorView({
    parent: host,
    state: EditorState.create({
      doc,
      selection: { anchor, head },
      extensions: [autoPairsExtension(enabled)],
    }),
  });
}

function typeChar(view: EditorView, ch: string): void {
  const { from, to } = view.state.selection.main;
  const handlers = view.state.facet(EditorView.inputHandler);
  for (const h of handlers) {
    if (h(view, from, to, ch, () => view.state.update({ changes: { from, to, insert: ch } }))) {
      return;
    }
  }
  view.dispatch({ changes: { from, to, insert: ch }, selection: { anchor: from + ch.length } });
}

describe('autoPairsExtension', () => {
  it('pairs (), [], {}, "", \'\', and `` when enabled', () => {
    for (const [open, close] of [['(', ')'], ['[', ']'], ['{', '}'], ['"', '"'], ["'", "'"], ['`', '`']]) {
      const view = makeView('', true);
      typeChar(view, open);
      expect(view.state.doc.toString()).toBe(open + close);
      expect(view.state.selection.main.head).toBe(1);
      view.destroy();
    }
  });

  it('wraps a non-empty selection in the matching pair', () => {
    const view = makeView('hello', true, 0, 5);
    typeChar(view, '(');
    expect(view.state.doc.toString()).toBe('(hello)');
    expect(view.state.selection.main.from).toBe(1);
    expect(view.state.selection.main.to).toBe(6);
    view.destroy();
  });

  it('skips over an existing closing delimiter instead of duplicating it', () => {
    const view = makeView('()', true, 1, 1);
    typeChar(view, ')');
    expect(view.state.doc.toString()).toBe('()');
    expect(view.state.selection.main.head).toBe(2);
    view.destroy();
  });

  it('does not auto-pair when disabled', () => {
    const view = makeView('', false);
    typeChar(view, '(');
    expect(view.state.doc.toString()).toBe('(');
    view.destroy();
  });
});
