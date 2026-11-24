/**
 * The one highlighter the app uses everywhere.
 *
 * The code view, the diff view, the chat's fenced code blocks, the finding
 * evidence and the patch preview all render code through this module, with
 * the same grammar and the same `--code-*` colours, so the same code reads
 * the same everywhere.
 *
 * Tokenizing happens with Lezer's syntax tree, the same tree the editor
 * builds, and the classes are assigned by a `tagHighlighter` that maps the
 * Lezer tags to the `tok-*` classes the theme styles. The tree is built in
 * an `EditorState` that is never shown, so this module needs no
 * `EditorView` and can render code into a plain `<div>`.
 *
 * Highlighting is presentation only: it never changes the text, the line
 * count, or the positions the scanner recorded. The function returns one
 * line of HTML per input line, with the text escaped and wrapped in spans
 * that carry only the class names the theme defines.
 */

import { HighlightStyle, syntaxTree } from '@codemirror/language';
import { EditorState, type Extension } from '@codemirror/state';
import { highlightTree, tagHighlighter, tags } from '@lezer/highlight';

import { smallGrammar } from './grammars';
import { isSmallGrammarLanguage, toHighlightLanguage } from './langicons';

/**
 * The highlight style shared by every surface that draws code. It maps the
 * Lezer tags to the `--code-*` variables the theme sets on `<html>`, so the
 * colours follow the user's editor theme without a rebuild.
 *
 * The editor's own `HighlightStyle` in views/codeEditor.ts keeps the same
 * mappings; the two stay in sync so the code view and the diff view show
 * the same colours for the same token.
 */
export const sharedHighlight = HighlightStyle.define([
  { tag: [tags.keyword, tags.modifier, tags.controlKeyword], color: 'var(--code-keyword)' },
  { tag: [tags.string, tags.special(tags.string)], color: 'var(--code-string)' },
  { tag: [tags.number, tags.bool, tags.null], color: 'var(--code-number)' },
  { tag: [tags.comment, tags.lineComment, tags.blockComment], color: 'var(--code-comment)', fontStyle: 'italic' },
  { tag: [tags.function(tags.variableName), tags.function(tags.propertyName)], color: 'var(--code-function)' },
  { tag: [tags.className, tags.typeName], color: 'var(--code-type)' },
  { tag: [tags.operator, tags.punctuation], color: 'var(--code-operator)' },
  { tag: [tags.propertyName, tags.attributeName], color: 'var(--code-property)' },
  { tag: [tags.variableName, tags.definition(tags.variableName)], color: 'var(--code-variable)' },
  { tag: [tags.constant(tags.number)], color: 'var(--code-constant)' },
  { tag: [tags.meta], color: 'var(--code-decorator)' },
  { tag: [tags.regexp], color: 'var(--code-regex)' },
  { tag: [tags.escape], color: 'var(--code-escape)' },
  { tag: [tags.definition(tags.tagName), tags.tagName, tags.angleBracket], color: 'var(--code-tag)' },
  { tag: [tags.attributeName, tags.attributeValue], color: 'var(--code-attribute)' },
  { tag: [tags.heading], color: 'var(--code-heading)', fontWeight: '600' },
  { tag: [tags.link], color: 'var(--code-link)', textDecoration: 'underline' },
  { tag: [tags.emphasis], fontStyle: 'italic' },
  { tag: [tags.strong], fontWeight: '600' },
]);

/**
 * The tag-to-class map that the `tagHighlighter` uses. The class names are
 * stable and are what the theme styles, so the tests can assert on them
 * without depending on the exact tag the grammar emits.
 */
const TAG_CLASSES = [
  { tag: [tags.keyword, tags.modifier, tags.controlKeyword], class: 'tok-keyword' },
  { tag: [tags.string, tags.special(tags.string)], class: 'tok-string' },
  { tag: [tags.number, tags.bool, tags.null], class: 'tok-number' },
  { tag: [tags.comment, tags.lineComment, tags.blockComment], class: 'tok-comment' },
  { tag: [tags.function(tags.variableName), tags.function(tags.propertyName)], class: 'tok-function' },
  { tag: [tags.className, tags.typeName], class: 'tok-type' },
  { tag: [tags.operator, tags.punctuation], class: 'tok-operator' },
  { tag: [tags.propertyName, tags.attributeName], class: 'tok-property' },
  { tag: [tags.variableName, tags.definition(tags.variableName)], class: 'tok-variable' },
  { tag: [tags.constant(tags.number)], class: 'tok-constant' },
  { tag: [tags.meta], class: 'tok-decorator' },
  { tag: [tags.regexp], class: 'tok-regex' },
  { tag: [tags.escape], class: 'tok-escape' },
  { tag: [tags.definition(tags.tagName), tags.tagName, tags.angleBracket], class: 'tok-tag' },
  { tag: [tags.attributeName, tags.attributeValue], class: 'tok-attribute' },
  { tag: [tags.heading], class: 'tok-heading' },
  { tag: [tags.link], class: 'tok-link' },
  { tag: [tags.emphasis], class: 'tok-emphasis' },
  { tag: [tags.strong], class: 'tok-strong' },
];

/** The highlighter that assigns the `tok-*` classes. */
const highlighter = tagHighlighter(TAG_CLASSES);

/** The grammars loaded so far, by language id. */
const loaded = new Map<string, Extension>();

/**
 * Resolves the grammar extension for a language id. Every grammar is
 * `await import`-ed the first time it is needed and cached, so start-up
 * does not grow with each language: the module itself is small, and the
 * big grammars load only when a file of that language opens. Returns an
 * empty array for a language with no grammar. The file name disambiguates
 * the one id that means two grammars (Go source vs `go.mod`).
 */
export async function languageExtensionFor(language: string | undefined, fileName?: string): Promise<Extension> {
  const lang = toHighlightLanguage(language?.toLowerCase() ?? '');
  if (!lang) return [];
  const key = lang === 'go' && isSmallGrammarLanguage('go', fileName) ? 'gomod' : lang;
  const cached = loaded.get(key);
  if (cached) return cached;

  let ext: Extension = [];
  // The small grammars are the ones that are hand-written in lib/grammars, for
  // every id except go, which means two grammars: the real one for .go source
  // files, and the module-file one for go.mod. The file name decides which.
  if (key === 'gomod' || isSmallGrammarLanguage(lang, fileName)) {
    const grammar = smallGrammar(key === 'gomod' ? 'go' : key);
    ext = grammar ? [grammar] : [];
  } else {
    switch (key) {
      case 'python': {
        const { python } = await import('@codemirror/lang-python');
        ext = python();
        break;
      }
      case 'javascript': {
        const { javascript } = await import('@codemirror/lang-javascript');
        ext = javascript({ jsx: true });
        break;
      }
      case 'typescript': {
        const { javascript } = await import('@codemirror/lang-javascript');
        ext = javascript({ typescript: true, jsx: true });
        break;
      }
      case 'go': {
        const { go } = await import('@codemirror/lang-go');
        ext = go();
        break;
      }
      case 'rust': {
        const { rust } = await import('@codemirror/lang-rust');
        ext = rust();
        break;
      }
      case 'java': {
        const { java } = await import('@codemirror/lang-java');
        ext = java();
        break;
      }
      case 'cpp': {
        const { cpp } = await import('@codemirror/lang-cpp');
        ext = cpp();
        break;
      }
      case 'php': {
        const { php } = await import('@codemirror/lang-php');
        ext = php();
        break;
      }
      case 'json': {
        const { json } = await import('@codemirror/lang-json');
        ext = json();
        break;
      }
      case 'yaml': {
        const { yaml } = await import('@codemirror/lang-yaml');
        ext = yaml();
        break;
      }
      case 'xml': {
        const { xml } = await import('@codemirror/lang-xml');
        ext = xml();
        break;
      }
      case 'markdown': {
        const { markdown } = await import('@codemirror/lang-markdown');
        ext = markdown();
        break;
      }
      default:
        ext = [];
    }
  }
  loaded.set(key, ext);
  return ext;
}

/** The size a file may reach before it is shown unhighlighted. */
export const HIGHLIGHT_MAX_BYTES = 512 * 1024;
/** The length a single line may reach before tokenizing stops for it. */
export const HIGHLIGHT_MAX_LINE = 2000;

/**
 * Whether a string is binary: a NUL byte in the first chunk means the file
 * is not text and no grammar should be run over it.
 */
export function isBinary(text: string): boolean {
  const head = text.slice(0, 8192);
  return head.includes('\0');
}

/**
 * Whether the file should be highlighted at all: it has a known language
 * and is below the size limit, and is not binary.
 */
export function shouldHighlight(text: string, language: string | undefined): boolean {
  if (!language) return false;
  if (text.length > HIGHLIGHT_MAX_BYTES) return false;
  if (isBinary(text)) return false;
  return true;
}

/** Escape a string for use inside an HTML element. */
function escapeHtml(text: string): string {
  return text
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

/**
 * Tokenizes a block of code and returns an array with one HTML string per
 * input line. The text of each line is preserved exactly; only spans with
 * class names are added around the tokens. When the language is unknown, or
 * the text is too large, or it is binary, the lines are returned escaped
 * with no spans.
 */
export async function highlightCode(text: string, language: string | undefined, fileName?: string): Promise<string[]> {
  if (!shouldHighlight(text, language)) {
    return text.split('\n').map(escapeHtml);
  }
  const lines = text.split('\n');
  const ext = await languageExtensionFor(language, fileName);
  if (Array.isArray(ext) && ext.length === 0) return lines.map(escapeHtml);

  // A minified line is one long string of tokens; past the per-line cap the
  // line is shown exactly as it is, untokenized. The tokenized document keeps
  // the original line where it is short and only shortens the long one, so
  // the token positions stay inside the document that was parsed.
  const capped = lines.map((line) => (line.length > HIGHLIGHT_MAX_LINE ? line.slice(0, HIGHLIGHT_MAX_LINE) : line));
  const doc = capped.join('\n');

  const state = EditorState.create({ doc, extensions: ext });
  const tree = syntaxTree(state);
  const out: string[] = [];

  // highlightTree gives us (from, to, classes) positions in the document.
  // We walk those in order, backfilling any gap (whitespace the tree walker
  // did not cover, e.g. Python indentation) as unstyled text. Each line's
  // text is thus preserved exactly.
  let emitted = 0;
  const emitGap = (to: number): void => {
    if (emitted >= to) return;
    const gap = doc.slice(emitted, to);
    const parts = gap.split('\n');
    for (let i = 0; i < parts.length; i++) {
      if (i > 0) out.push('');
      const piece = parts[i];
      if (piece) {
        if (out.length) out[out.length - 1] += escapeHtml(piece);
        else out.push(escapeHtml(piece));
      }
    }
    emitted = to;
  };
  const putStyle = (from: number, to: number, classes: string): void => {
    emitGap(from);
    const text = doc.slice(from, to);
    const parts = text.split('\n');
    for (let i = 0; i < parts.length; i++) {
      if (i > 0) out.push('');
      const piece = parts[i];
      if (!piece) continue;
      const part = classes
        ? `<span class="${classes}">${escapeHtml(piece)}</span>`
        : escapeHtml(piece);
      if (out.length) out[out.length - 1] += part;
      else out.push(part);
    }
    emitted = to;
  };
  highlightTree(tree, highlighter, putStyle, 0, doc.length);
  emitGap(doc.length);

  // A trailing line break would leave one empty entry too many; the line
  // count must match the input exactly.
  if (out.length === lines.length + 1 && out[out.length - 1] === '') out.pop();
  // Fill any lines that were not touched (trailing empty lines, etc.).
  for (let i = 0; i < lines.length; i++) {
    if (out[i] === undefined) out[i] = '';
  }
  // The line that was too long is returned exactly as it is; the spans were
  // only built for the part that was tokenized.
  for (let i = 0; i < lines.length; i++) {
    if (lines[i].length > HIGHLIGHT_MAX_LINE) out[i] = escapeHtml(lines[i]);
  }
  return out;
}

/** A class name the tests can look for in a highlighted sample. */
export function tokenClass(tagName: string): string {
  return `tok-${tagName.replace(/[^a-zA-Z0-9]/g, '-')}`;
}

export const KEYWORD_CLASS = tokenClass('keyword');
export const STRING_CLASS = tokenClass('string');
export const COMMENT_CLASS = tokenClass('comment');
