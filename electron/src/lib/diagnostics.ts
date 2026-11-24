/**
 * Inline code diagnostics for CodeMirror 6: highlights syntax/parse errors,
 * common typos, and logical errors with wavy underlines and hover tooltips.
 *
 * Diagnostics are purely local and live-debounced as you edit. They use
 * underline decorations (`cm-diag-error`, `cm-diag-warning`) with no line
 * background tint so they stay visually distinct from security-finding line
 * highlights (`cm-finding-line`).
 */

import { syntaxTree } from '@codemirror/language';
import {
  StateEffect,
  StateField,
  type Extension,
  type Range,
} from '@codemirror/state';
import {
  Decoration,
  EditorView,
  ViewPlugin,
  hoverTooltip,
  type ViewUpdate,
} from '@codemirror/view';
import type { Tree } from '@lezer/common';

import { h } from './dom';
import { shouldHighlight } from './highlight';

export type DiagnosticSeverity = 'error' | 'warning';
export type DiagnosticKind = 'syntax' | 'typo' | 'logic';

export interface EditorDiagnostic {
  /** 0-based character offsets in the document. */
  from: number;
  to: number;
  /** 1-based line number for convenience and reporting. */
  line: number;
  severity: DiagnosticSeverity;
  kind: DiagnosticKind;
  message: string;
}

/** Languages where code-level typo and logic checks apply. */
const CODE_LANGUAGES = new Set([
  'python',
  'javascript',
  'typescript',
  'go',
  'rust',
  'java',
  'cpp',
  'c',
  'php',
  'csharp',
  'ruby',
  'scala',
  'bash',
]);

/** Common keyword and identifier typos outside strings and comments. */
const COMMON_TYPOS: Record<string, string> = {
  retrun: 'return',
  retunr: 'return',
  rturn: 'return',
  fucntion: 'function',
  funtion: 'function',
  funciton: 'function',
  improt: 'import',
  imoprt: 'import',
  pritn: 'print',
  lenght: 'length',
  consle: 'console',
  undefiend: 'undefined',
  flase: 'false',
  ture: 'true',
  defualt: 'default',
  conts: 'const',
  whlie: 'while',
  elze: 'else',
  esle: 'else',
  forach: 'forEach',
  recieve: 'receive',
  seperate: 'separate',
  NullPointerExecption: 'NullPointerException',
};

const MAX_DIAGNOSTICS = 100;

/** Computes 1-based line starts for fast offset -> line lookup. */
function buildLineStarts(text: string): number[] {
  const starts = [0];
  for (let i = 0; i < text.length; i++) {
    if (text.charCodeAt(i) === 10) starts.push(i + 1);
  }
  return starts;
}

function lineAtOffset(starts: number[], offset: number): number {
  let lo = 0;
  let hi = starts.length - 1;
  while (lo <= hi) {
    const mid = (lo + hi) >> 1;
    if (starts[mid] <= offset) lo = mid + 1;
    else hi = mid - 1;
  }
  return Math.max(1, hi + 1);
}

/**
 * Strips string literals and comments to spaces of identical length so regex
 * checks keep exact character offsets without false positives inside prose.
 */
function maskStringsAndComments(text: string, language: string | undefined): string {
  const chars = text.split('');
  const hashComments = language === 'python' || language === 'ruby' || language === 'bash' || language === 'yaml' || language === 'toml';
  const slashComments = !hashComments && language !== 'json';
  let i = 0;
  while (i < chars.length) {
    const c = chars[i];
    const next = chars[i + 1] ?? '';

    // Line comments.
    if ((hashComments && c === '#') || (slashComments && c === '/' && next === '/')) {
      while (i < chars.length && chars[i] !== '\n') {
        chars[i] = ' ';
        i++;
      }
      continue;
    }

    // Block comments /* ... */.
    if (slashComments && c === '/' && next === '*') {
      chars[i] = ' ';
      chars[i + 1] = ' ';
      i += 2;
      while (i < chars.length) {
        if (chars[i] === '*' && chars[i + 1] === '/') {
          chars[i] = ' ';
          chars[i + 1] = ' ';
          i += 2;
          break;
        }
        if (chars[i] !== '\n') chars[i] = ' ';
        i++;
      }
      continue;
    }

    // String literals (", ', `).
    if (c === '"' || c === "'" || (c === '`' && language !== 'python')) {
      const quote = c;
      // Triple-quoted Python strings.
      if (language === 'python' && chars[i + 1] === quote && chars[i + 2] === quote) {
        chars[i] = chars[i + 1] = chars[i + 2] = ' ';
        i += 3;
        while (i < chars.length) {
          if (chars[i] === '\\' && i + 1 < chars.length) {
            if (chars[i] !== '\n') chars[i] = ' ';
            if (chars[i + 1] !== '\n') chars[i + 1] = ' ';
            i += 2;
            continue;
          }
          if (chars[i] === quote && chars[i + 1] === quote && chars[i + 2] === quote) {
            chars[i] = chars[i + 1] = chars[i + 2] = ' ';
            i += 3;
            break;
          }
          if (chars[i] !== '\n') chars[i] = ' ';
          i++;
        }
        continue;
      }
      chars[i] = ' ';
      i++;
      while (i < chars.length && chars[i] !== '\n') {
        if (chars[i] === '\\' && i + 1 < chars.length) {
          chars[i] = ' ';
          if (chars[i + 1] !== '\n') chars[i + 1] = ' ';
          i += 2;
          continue;
        }
        const cur = chars[i];
        chars[i] = ' ';
        i++;
        if (cur === quote) break;
      }
      continue;
    }

    i++;
  }
  return chars.join('');
}

/** Checks balanced (), [], {} in masked code. */
function checkDelimiters(masked: string, lineStarts: number[], out: EditorDiagnostic[]): void {
  const stack: Array<{ ch: string; pos: number }> = [];
  const match: Record<string, string> = { ')': '(', ']': '[', '}': '{' };
  const closeFor: Record<string, string> = { '(': ')', '[': ']', '{': '}' };

  for (let i = 0; i < masked.length; i++) {
    const ch = masked[i];
    if (ch === '(' || ch === '[' || ch === '{') {
      stack.push({ ch, pos: i });
    } else if (ch === ')' || ch === ']' || ch === '}') {
      const top = stack[stack.length - 1];
      if (!top) {
        out.push({
          from: i,
          to: i + 1,
          line: lineAtOffset(lineStarts, i),
          severity: 'error',
          kind: 'syntax',
          message: `Unmatched closing '${ch}'`,
        });
      } else if (top.ch !== match[ch]) {
        out.push({
          from: i,
          to: i + 1,
          line: lineAtOffset(lineStarts, i),
          severity: 'error',
          kind: 'syntax',
          message: `Mismatched delimiter '${ch}': expected '${closeFor[top.ch]}' to close '${top.ch}' on line ${lineAtOffset(lineStarts, top.pos)}`,
        });
        stack.pop();
      } else {
        stack.pop();
      }
    }
  }
  for (const unclosed of stack) {
    out.push({
      from: unclosed.pos,
      to: unclosed.pos + 1,
      line: lineAtOffset(lineStarts, unclosed.pos),
      severity: 'error',
      kind: 'syntax',
      message: `Unclosed '${unclosed.ch}' (missing '${closeFor[unclosed.ch]}')`,
    });
  }
}

/** Collects syntax errors from a Lezer SyntaxTree if available. */
function checkLezerTree(tree: Tree | undefined, textLen: number, lineStarts: number[], out: EditorDiagnostic[]): void {
  if (!tree) return;
  const seen = new Set<string>();
  tree.iterate({
    enter(node) {
      if (!node.type.isError) return;
      const from = Math.max(0, Math.min(node.from, textLen));
      const to = Math.max(from + (from < textLen ? 1 : 0), Math.min(node.to, textLen));
      const key = `${from}:${to}`;
      if (seen.has(key)) return;
      seen.add(key);
      out.push({
        from,
        to,
        line: lineAtOffset(lineStarts, from),
        severity: 'error',
        kind: 'syntax',
        message: 'Syntax error: unexpected or incomplete expression',
      });
    },
  });
}

/** Checks JSON syntax and duplicate keys. */
function checkJSON(text: string, lineStarts: number[], out: EditorDiagnostic[]): void {
  try {
    JSON.parse(text);
  } catch (err) {
    const msg = err instanceof Error ? err.message : 'Invalid JSON';
    const posMatch = /position\s+(\d+)/i.exec(msg);
    const pos = posMatch ? Math.min(Number(posMatch[1]), Math.max(0, text.length - 1)) : 0;
    out.push({
      from: pos,
      to: Math.min(pos + 1, text.length),
      line: lineAtOffset(lineStarts, pos),
      severity: 'error',
      kind: 'syntax',
      message: `JSON syntax error: ${msg}`,
    });
  }
}

/** Finds duplicate keys in flat object/dict blocks ("key": ... or 'key': ...). */
function checkDuplicateKeys(text: string, lineStarts: number[], out: EditorDiagnostic[]): void {
  const lines = text.split('\n');
  const scopeKeys: Array<Set<string>> = [];
  const keyRe = /^\s*(['"])([^'"\n]+)\1\s*:/;
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    const trimmed = line.trim();
    if (trimmed.endsWith('{')) {
      scopeKeys.push(new Set());
      continue;
    }
    if (trimmed.startsWith('}') && scopeKeys.length > 0) {
      scopeKeys.pop();
      continue;
    }
    if (scopeKeys.length === 0) continue;
    const m = keyRe.exec(line);
    if (!m) continue;
    const key = m[2];
    const current = scopeKeys[scopeKeys.length - 1];
    if (current.has(key)) {
      const col = line.indexOf(m[0]) + (m[0].length - m[0].trimStart().length);
      const from = lineStarts[i] + col;
      out.push({
        from,
        to: from + m[1].length * 2 + key.length,
        line: i + 1,
        severity: 'warning',
        kind: 'logic',
        message: `Duplicate key "${key}" overwrites an earlier entry in the same object`,
      });
    } else {
      current.add(key);
    }
  }
}

/** Checks common keyword/identifier typos, self-comparisons, constant conditions, and unreachable code. */
function checkTyposAndLogic(masked: string, language: string, lineStarts: number[], out: EditorDiagnostic[]): void {
  // 1. Common keyword/identifier typos.
  const wordRe = /\b([A-Za-z_][A-Za-z0-9_]*)\b/g;
  let m: RegExpExecArray | null;
  while ((m = wordRe.exec(masked)) !== null) {
    const word = m[1];
    const suggestion = COMMON_TYPOS[word];
    if (suggestion) {
      out.push({
        from: m.index,
        to: m.index + word.length,
        line: lineAtOffset(lineStarts, m.index),
        severity: 'warning',
        kind: 'typo',
        message: `Possible typo "${word}" — did you mean "${suggestion}"?`,
      });
    }
  }

  // 2. Self-comparison (x == x, x === x, x != x, x !== x, x < x, x > x).
  const selfCmpRe = /\b([A-Za-z_][A-Za-z0-9_]*)\s*(===|!==|==|!=|<=|>=|<|>)\s*\1\b/g;
  while ((m = selfCmpRe.exec(masked)) !== null) {
    out.push({
      from: m.index,
      to: m.index + m[0].length,
      line: lineAtOffset(lineStarts, m.index),
      severity: 'warning',
      kind: 'logic',
      message: `Comparing "${m[1]}" to itself with "${m[2]}" is always constant`,
    });
  }

  // 3. Constant branch conditions: if (true), if (false), if True:, if False:, while (false), while False:.
  const constCondRe = /\b(if|while)\s*(\(\s*(true|false|True|False)\s*\)|\b(True|False)\s*:)/g;
  while ((m = constCondRe.exec(masked)) !== null) {
    const kw = m[1];
    const lit = (m[3] ?? m[4] ?? '').toLowerCase();
    // `while (true)` / `while True:` is an idiomatic event/server loop, so skip it.
    if (kw === 'while' && lit === 'true') continue;
    out.push({
      from: m.index,
      to: m.index + m[0].length,
      line: lineAtOffset(lineStarts, m.index),
      severity: 'warning',
      kind: 'logic',
      message: `Constant condition in "${kw}" statement is always ${lit}`,
    });
  }

  // 4. Unreachable statement immediately following return / throw / raise / break / continue at same indentation.
  const lines = masked.split('\n');
  const termRe = /^(\s*)(return|throw|raise|break|continue)\b/;
  const blockEndRe = /^\s*(}|\)|\]|else\b|elif\b|except\b|finally\b|catch\b|case\b|default\b|def\b|class\b|func\b|function\b)/;
  for (let i = 0; i < lines.length - 1; i++) {
    const line = lines[i];
    const tm = termRe.exec(line);
    if (!tm) continue;
    // Skip single-line ternary / inline braces like `if (x) return 1;`.
    if (line.trimStart() !== line.slice(tm[1].length)) continue;
    // Skip multi-line return expressions ending with open delimiter or backslash.
    const trimmed = line.trimEnd();
    if (/[([{,\\]$/.test(trimmed)) continue;
    const indent = tm[1].length;
    // Look at the next non-blank line.
    let j = i + 1;
    while (j < lines.length && lines[j].trim() === '') j++;
    if (j >= lines.length) continue;
    const nextLine = lines[j];
    const nextIndent = nextLine.length - nextLine.trimStart().length;
    if (nextIndent === indent && !blockEndRe.test(nextLine)) {
      const from = lineStarts[j] + nextIndent;
      const to = lineStarts[j] + nextLine.trimEnd().length;
      if (to > from) {
        out.push({
          from,
          to,
          line: j + 1,
          severity: 'warning',
          kind: 'logic',
          message: `Unreachable code after "${tm[2]}" on line ${i + 1}`,
        });
      }
    }
  }

  void language;
}

/**
 * Analyzes source text for syntax errors, typos, and logical errors.
 * Returns an empty list for binary, oversized, minified, or unknown files.
 */
export function analyzeDiagnostics(
  text: string,
  language: string | undefined,
  tree?: Tree,
): EditorDiagnostic[] {
  if (!text || !shouldHighlight(text, language)) return [];
  const lineStarts = buildLineStarts(text);
  const out: EditorDiagnostic[] = [];

  if (language === 'json') {
    checkJSON(text, lineStarts, out);
    checkDuplicateKeys(text, lineStarts, out);
    return deduplicateAndCap(out);
  }

  if (!language || !CODE_LANGUAGES.has(language)) {
    return [];
  }

  const masked = maskStringsAndComments(text, language);
  checkDelimiters(masked, lineStarts, out);
  checkLezerTree(tree, text.length, lineStarts, out);
  checkDuplicateKeys(text, lineStarts, out);
  checkTyposAndLogic(masked, language, lineStarts, out);

  return deduplicateAndCap(out);
}

function deduplicateAndCap(items: EditorDiagnostic[]): EditorDiagnostic[] {
  items.sort((a, b) => a.from - b.from || a.to - b.to || (a.severity === 'error' ? -1 : 1));
  const out: EditorDiagnostic[] = [];
  const seen = new Set<string>();
  for (const d of items) {
    const key = `${d.from}:${d.to}:${d.kind}:${d.message}`;
    if (seen.has(key)) continue;
    seen.add(key);
    out.push(d);
    if (out.length >= MAX_DIAGNOSTICS) break;
  }
  return out;
}

/* ---------------- CodeMirror 6 integration ---------------- */

const setDiagnosticsEffect = StateEffect.define<EditorDiagnostic[]>();

export const diagnosticsField = StateField.define<EditorDiagnostic[]>({
  create: () => [],
  update(value, tr) {
    for (const effect of tr.effects) {
      if (effect.is(setDiagnosticsEffect)) return effect.value;
    }
    if (!tr.docChanged) return value;
    // Map existing diagnostic spans through edits until the debounced re-check lands.
    return value
      .map((d) => ({
        ...d,
        from: tr.changes.mapPos(d.from, 1),
        to: tr.changes.mapPos(d.to, -1),
      }))
      .filter((d) => d.to > d.from);
  },
});

const setExternalDiagnosticsEffect = StateEffect.define<EditorDiagnostic[]>();

export const externalDiagnosticsField = StateField.define<EditorDiagnostic[]>({
  create: () => [],
  update(value, tr) {
    for (const effect of tr.effects) {
      if (effect.is(setExternalDiagnosticsEffect)) return effect.value;
    }
    if (!tr.docChanged) return value;
    return value
      .map((d) => ({
        ...d,
        from: tr.changes.mapPos(d.from, 1),
        to: tr.changes.mapPos(d.to, -1),
      }))
      .filter((d) => d.to > d.from);
  },
});

/** Dispatches external (pre-prod check / runtime) diagnostics into a CodeMirror editor view. */
export function setEditorExternalDiagnostics(
  view: EditorView,
  items: Array<{ line: number; col?: number; severity: 'error' | 'warning' | 'info'; message: string; source?: string }>,
): void {
  const doc = view.state.doc;
  const converted: EditorDiagnostic[] = [];
  for (const item of items) {
    if (item.line < 1 || item.line > doc.lines) continue;
    const lineInfo = doc.line(item.line);
    const colOffset = item.col && item.col > 1 ? Math.min(item.col - 1, Math.max(0, lineInfo.length - 1)) : 0;
    const from = lineInfo.from + colOffset;
    const to = Math.max(from + (lineInfo.length > 0 ? 1 : 0), lineInfo.to);
    converted.push({
      from,
      to,
      line: item.line,
      severity: item.severity === 'error' ? 'error' : 'warning',
      kind: 'syntax',
      message: item.source ? `[${item.source}] ${item.message}` : item.message,
    });
  }
  view.dispatch({ effects: setExternalDiagnosticsEffect.of(converted) });
}

const errorMark = Decoration.mark({ class: 'cm-diag-error' });
const warningMark = Decoration.mark({ class: 'cm-diag-warning' });

const diagnosticDecorations = EditorView.decorations.compute([diagnosticsField, externalDiagnosticsField], (state) => {
  const list = [...state.field(diagnosticsField), ...state.field(externalDiagnosticsField)];
  if (!list.length) return Decoration.none;
  list.sort((a, b) => a.from - b.from || a.to - b.to);
  const len = state.doc.length;
  const ranges: Range<Decoration>[] = [];
  for (const d of list) {
    const from = Math.max(0, Math.min(d.from, len));
    const to = Math.max(from, Math.min(d.to, len));
    if (to <= from) continue;
    ranges.push((d.severity === 'error' ? errorMark : warningMark).range(from, to));
  }
  return Decoration.set(ranges, true);
});

const diagnosticHover = hoverTooltip((view, pos) => {
  const all = [...view.state.field(diagnosticsField), ...view.state.field(externalDiagnosticsField)];
  const matches = all.filter((d) => pos >= d.from && pos <= d.to);
  if (!matches.length) return null;
  const first = matches[0];
  return {
    pos: first.from,
    end: first.to,
    above: true,
    create: () => ({
      dom: h(
        'div',
        { class: 'cm-diag-hover', role: 'tooltip' },
        ...matches.map((d) =>
          h(
            'div',
            { class: `cm-diag-hover-item is-${d.severity}` },
            h('span', { class: 'cm-diag-hover-badge', text: d.severity === 'error' ? 'Error' : 'Warning' }),
            h('span', { class: 'cm-diag-hover-msg', text: d.message }),
          ),
        ),
      ),
    }),
  };
});

/** Debounce interval before re-running inline diagnostics after edits. */
const DIAGNOSTICS_DEBOUNCE_MS = 250;

/**
 * CodeMirror extension that runs inline syntax/typo/logic diagnostics on the
 * open document and keeps them updated as the user edits.
 */
export function inlineDiagnosticsExtension(
  getLanguage: () => string | undefined,
  onInline?: (diagnostics: EditorDiagnostic[]) => void,
): Extension {
  const runner = ViewPlugin.fromClass(
    class {
      private timer: ReturnType<typeof setTimeout> | null = null;
      private readonly view: EditorView;

      constructor(view: EditorView) {
        this.view = view;
        this.schedule(50);
      }

      update(update: ViewUpdate): void {
        if (update.docChanged) {
          this.schedule(DIAGNOSTICS_DEBOUNCE_MS);
        }
      }

      destroy(): void {
        if (this.timer) clearTimeout(this.timer);
      }

      private schedule(delay: number): void {
        if (this.timer) clearTimeout(this.timer);
        this.timer = setTimeout(() => {
          this.timer = null;
          const text = this.view.state.doc.toString();
          const lang = getLanguage();
          const tree = syntaxTree(this.view.state);
          const list = analyzeDiagnostics(text, lang, tree.length > 0 ? tree : undefined);
          this.view.dispatch({ effects: setDiagnosticsEffect.of(list) });
          onInline?.(list);
        }, delay);
      }
    },
  );

  return [diagnosticsField, externalDiagnosticsField, diagnosticDecorations, diagnosticHover, runner];
}
