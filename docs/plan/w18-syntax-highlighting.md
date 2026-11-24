# W18 — Syntax highlighting & inline diagnostics

**Goal:** every file the scanner can parse, and the common ones it cannot, is highlighted
correctly in the code view, the diff view and the chat, from one set of colours — and the editor
also highlights syntax errors, typos, and logical errors inline as you read or edit.

**Status:** ✅ done (30/30 — token highlighting, inline diagnostics, auto-pairing, and Playwright E2E verified)
**Depends on:** W3
**Blocks:** —

## Current state (verified 2026-11-23)

- Shared highlighter (`electron/src/lib/highlight.ts`) + small grammars (`electron/src/lib/grammars/`)
  cover every language `internal/ast` parses (including C#, Ruby, Scala, Bash) plus JSON, YAML,
  TOML, XML/HTML, Markdown, Dockerfile, Makefile, `.env`, `requirements*.txt`, and `go.mod`.
- Language selection is unified in `languageForFile()` (`electron/src/lib/langicons.ts`), covering
  filenames, extensions, backend language IDs, and shebangs.
- All 10 editor themes define all 22 `--code-*` token variables and pass contrast checks (`test/highlight.test.ts`).
- Code view, diff view, chat fenced blocks, and inline patch preview all use `highlightCode()`.
- Size/line/binary guards (`HIGHLIGHT_MAX_BYTES`, `HIGHLIGHT_MAX_LINE`, `isBinary`) keep 5 MB minified
  and binary files unhighlighted (`test/highlight.test.ts`, `test/editor-theme.test.ts`).

## Tasks

### Languages
- [x] Add grammars for C#, Ruby, Scala and Bash, so everything `internal/ast` parses is highlighted
- [x] Add the manifest and config formats the audits read: JSON, YAML, TOML, XML / HTML, Markdown,
      `Dockerfile`, `Makefile`, `.env`, `requirements*.txt`, `go.mod`
- [x] Choose the language from the filename as well as the extension (`Dockerfile`, `Makefile`,
      `Pipfile`, `Cargo.lock`, shebang line for extensionless scripts)
- [x] Load the less common grammars on demand, so start-up size and time do not grow with each
- [x] Unknown file types fall back to plain text with no error and no flash of wrong colour

### Colours
- [x] Map the missing tag groups (variables, constants, decorators, regexes, escapes, tags,
      attributes, headings, links, diff markers) to theme variables
- [x] Every editor theme defines every new variable; a test fails when one is missing
- [x] Every token colour meets the contrast ratio the rest of the UI is held to (F§2.2), checked
      against each theme's code background
- [x] Findings highlighting stays readable on top of syntax colours (the finding-line tint does
      not hide or change a token's colour)

### One highlighter everywhere
- [x] The diff view uses the same grammar and colours as the code view
- [x] Code blocks in the chat use the same highlighter, selected by the fence's language
- [x] Code in finding evidence and in the patch preview uses it too
- [x] The language shown in the file header and the language used for highlighting come from one
      function, so they cannot disagree

### Robustness
- [x] Files above a size limit, and minified files (very long lines), are shown unhighlighted or
      highlighted in the visible range only, and the UI stays responsive; the limit is measured,
      not guessed
- [x] A file whose language cannot be determined and whose content is binary is not highlighted
- [x] Highlighting never changes the text, the line numbers, or the finding positions

### Inline diagnostics (syntax errors, typos & logical errors)
- [x] Highlight syntax/parse errors inline (malformed expressions, missing/unclosed delimiters,
      invalid tokens) using CodeMirror lint diagnostics (`@codemirror/lint`) with squiggly
      underlines and hover explanations, backed by Tree-sitter `ERROR` / `MISSING` nodes
- [x] Highlight common typos and logical errors inline (e.g., undefined or misspelled identifiers/
      imports, duplicate dict/object keys, unreachable code after return/break, always-true/false
      conditions, self-comparison, unused assignments)
- [x] Keep diagnostic underlines visually distinct from security-finding line tints, with
      theme-aware, contrast-checked error/warning colours
- [x] Update diagnostics live on edit (debounced) and skip large/minified/binary/unsupported files
- [x] Unit tests verifying syntax errors, typos, and logical errors produce diagnostics on the
      exact line/column span

### Editor ergonomics
- [x] Settings option to auto-close/pair brackets and quotes (`()`, `[]`, `{}`, `""`, `''`, `` `` ``)
      in the CodeMirror editor (using `@codemirror/autocomplete` `closeBrackets()`), wired to
      editor preferences and toggleable on/off

### Tests
- [x] Unit test: file name → language for every case above, including the filename-only and
      shebang cases
- [x] Unit test: each supported language yields at least one keyword, string and comment token
      for a small sample file
- [x] Playwright check: a Python, a TypeScript and a Go file open with non-plain token classes, in
      the code view and the diff view
- [x] A fixture of large and minified files shows the size guard working

## Acceptance criteria

- [x] Every language `internal/ast` can parse is highlighted in the code view
- [x] The code view, the diff view and the chat show the same colours for the same code
- [x] Every theme passes the contrast check for every token colour
- [x] A 5 MB minified file opens without freezing the window

## Notes

- Highlighting is presentation only. It must not touch the scanner's view of a file: finding
  positions come from the AST, never from the highlighter's tokens.
