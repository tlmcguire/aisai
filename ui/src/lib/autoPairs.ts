/**
 * Auto-pairing for brackets and quotes in CodeMirror 6.
 *
 * Pairs (), [], {}, "", '' and `` when typing, wraps non-empty selections,
 * skips over an existing closing delimiter, and removes an empty pair on
 * Backspace. Controlled by the `autoClosePairs` editor preference so users
 * can toggle it on or off in Settings.
 */

import { Prec, type Extension } from '@codemirror/state';
import { EditorView, keymap } from '@codemirror/view';

/** Opening delimiter -> matching closing delimiter. */
export const AUTO_PAIRS: Record<string, string> = {
  '(': ')',
  '[': ']',
  '{': '}',
  '"': '"',
  "'": "'",
  '`': '`',
};

const CLOSERS = new Set([')', ']', '}']);
const QUOTES = new Set(['"', "'", '`']);
const WORD_CHAR = /[A-Za-z0-9_]/;

/**
 * Returns a CodeMirror extension that auto-closes paired delimiters when
 * enabled, or an empty extension when disabled.
 */
export function autoPairsExtension(enabled: boolean): Extension {
  if (!enabled) return [];

  const inputHandler = EditorView.inputHandler.of((view, from, to, text) => {
    if (view.state.readOnly || text.length !== 1) return false;
    const ch = text;
    const doc = view.state.doc;
    const nextChar = to < doc.length ? doc.sliceString(to, to + 1) : '';
    const prevChar = from > 0 ? doc.sliceString(from - 1, from) : '';

    // Wrap a non-empty selection in the matching pair.
    if (from !== to && ch in AUTO_PAIRS) {
      const close = AUTO_PAIRS[ch];
      const selected = doc.sliceString(from, to);
      view.dispatch({
        changes: { from, to, insert: `${ch}${selected}${close}` },
        selection: { anchor: from + 1, head: to + 1 },
        userEvent: 'input.type',
      });
      return true;
    }

    // Typing a closing bracket/quote that is already immediately ahead skips over it.
    if (from === to && (CLOSERS.has(ch) || QUOTES.has(ch)) && nextChar === ch) {
      view.dispatch({
        selection: { anchor: from + 1 },
        userEvent: 'input.type',
      });
      return true;
    }

    // Auto-pair quotes only when not continuing an identifier/word (avoids doubling apostrophes).
    if (QUOTES.has(ch)) {
      if (WORD_CHAR.test(prevChar) || prevChar === '\\') return false;
      view.dispatch({
        changes: { from, to, insert: `${ch}${ch}` },
        selection: { anchor: from + 1 },
        userEvent: 'input.type',
      });
      return true;
    }

    // Auto-pair opening brackets.
    if (ch in AUTO_PAIRS) {
      const close = AUTO_PAIRS[ch];
      // Only auto-close before whitespace, end-of-line, or another closing delimiter.
      if (nextChar !== '' && !/[\s)\]},;:.]/.test(nextChar)) return false;
      view.dispatch({
        changes: { from, to, insert: `${ch}${close}` },
        selection: { anchor: from + 1 },
        userEvent: 'input.type',
      });
      return true;
    }

    return false;
  });

  const backspacePair = Prec.high(
    keymap.of([
      {
        key: 'Backspace',
        run: (view) => {
          if (view.state.readOnly) return false;
          const sel = view.state.selection.main;
          if (!sel.empty || sel.from === 0 || sel.from >= view.state.doc.length) return false;
          const prev = view.state.doc.sliceString(sel.from - 1, sel.from);
          const next = view.state.doc.sliceString(sel.from, sel.from + 1);
          if (AUTO_PAIRS[prev] && AUTO_PAIRS[prev] === next) {
            view.dispatch({
              changes: { from: sel.from - 1, to: sel.from + 1, insert: '' },
              selection: { anchor: sel.from - 1 },
              userEvent: 'delete.backward',
            });
            return true;
          }
          return false;
        },
      },
    ]),
  );

  return [inputHandler, backspacePair];
}
