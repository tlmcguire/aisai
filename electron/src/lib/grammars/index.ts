/**
 * The languages AISAI highlights that have no published Lezer grammar:
 * the manifest and config formats the audits read — Dockerfile, Makefile,
 * `.env`, `requirements*.txt` and `go.mod` — and the source languages
 * CodeMirror ships without a dedicated `@codemirror/lang-*` package: C#,
 * Ruby, Scala, Bash and TOML.
 *
 * Each is a small stream parser: a single function that reads the line from
 * the left and returns the name of the next token's tag, advancing the
 * stream one character at a time when nothing matches. The token names are
 * the tag names CodeMirror's token table knows (`keyword`, `string`, …) —
 * `StreamLanguage` maps a returned name to the tag of the same name, so the
 * tags the shared `HighlightStyle` in lib/highlight.ts styles.
 *
 * They are deliberately narrow — a highlight, not a parser — and the
 * fall-through at the end of each function exists because the stream
 * parser requires the stream to advance on every call: a token that matches
 * nothing must still move forward, or the parser throws.
 */

import { StreamLanguage } from '@codemirror/language';

type StreamLanguageType = ReturnType<typeof StreamLanguage.define>;

export type { StreamLanguageType };

/* ---------------- the languages ---------------- */

/** Dockerfile: the instructions, the ARG/ENV variables, the comments. */
export const dockerfile: StreamLanguageType = StreamLanguage.define({
  name: 'dockerfile',
  token(stream) {
    if (stream.match(/#[^\n]*/)) return 'comment';
    if (stream.match(/[A-Za-z_][A-Za-z0-9_]*/)) {
      const name = stream.current();
      if (/^(FROM|RUN|CMD|ENTRYPOINT|EXPOSE|ENV|ADD|COPY|WORKDIR|USER|ARG|LABEL|VOLUME|FILE|SHELL|ONBUILD|MAINTAINER|HEALTHCHECK)$/i.test(name)) return 'keyword';
      return 'variableName';
    }
    if (stream.match(/"(?:[^"\\\n]|\\.)*"|'(?:[^'\\\n]|\\.)*'/)) return 'string';
    if (stream.match(/\$\{?[A-Za-z_][A-Za-z0-9_]*\}?/)) return 'variableName';
    if (stream.match(/[^\n]/)) return null;
    return null;
  },
});

/** Makefile: the targets, the directives, the variables and the recipes. */
export const makefile: StreamLanguageType = StreamLanguage.define({
  name: 'makefile',
  token(stream) {
    if (stream.match(/#[^\n]*/)) return 'comment';
    if (stream.match(/[A-Za-z_][A-Za-z0-9_]*/)) {
      const name = stream.current();
      if (/^(include|define|endef|export|unexport|override|vpath)$/i.test(name)) return 'keyword';
      // A variable definition: NAME =, NAME :=, NAME += or NAME ?=.
      const saved = stream.pos;
      stream.eatSpace();
      if (stream.match(/[:?+]?=/)) return 'variableName.definition';
      stream.pos = saved;
      // A recipe line after tabs, or a target.
      return 'variableName';
    }
    if (stream.match(/\$[({][^)\n]*[)}]/)) return 'variableName';
    if (stream.match(/[^\n]/)) return null;
    return null;
  },
});

/** A `.env` file: `KEY=value`, the exports, the comments. */
export const env: StreamLanguageType = StreamLanguage.define({
  name: 'env',
  token(stream) {
    if (stream.match(/#[^\n]*/)) return 'comment';
    if (stream.match(/export\b/)) return 'keyword';
    if (stream.match(/[A-Za-z_][A-Za-z0-9_]*/)) {
      const saved = stream.pos;
      stream.eatSpace();
      if (stream.match(/=/)) return 'variableName.definition';
      stream.pos = saved;
      return 'variableName';
    }
    if (stream.match(/"(?:[^"\\\n]|\\.)*"|'(?:[^'\\\n]|\\.)*'/)) return 'string';
    if (stream.match(/\$\{?[A-Za-z_][A-Za-z0-9_]*\}?/)) return 'variableName';
    if (stream.match(/[^\n]/)) return null;
    return null;
  },
});

/** A `requirements*.txt` file: the packages, the pinning, the comments. */
export const requirements: StreamLanguageType = StreamLanguage.define({
  name: 'requirements',
  token(stream) {
    if (stream.match(/#[^\n]*/)) return 'comment';
    if (stream.match(/-\w+\b/)) return 'keyword';
    if (stream.match(/[A-Za-z0-9._-]+/)) return 'variableName';
    if (stream.match(/[<>=!~[;\s]/)) return 'operator';
    if (stream.match(/[^\n]/)) return null;
    return null;
  },
});

/** A `go.mod` file: the directives, the module paths and the comments. */
export const goMod: StreamLanguageType = StreamLanguage.define({
  name: 'goMod',
  token(stream) {
    if (stream.match(/\/\/[^\n]*/)) return 'comment';
    if (stream.match(/[a-zA-Z_][a-zA-Z0-9_]*/)) {
      const name = stream.current();
      if (/^(module|go|require|replace|exclude|retract|toolchain)$/i.test(name)) return 'keyword';
      return 'variableName';
    }
    if (stream.match(/[a-zA-Z0-9._-]+\.[a-zA-Z0-9.-]+([/a-zA-Z0-9._-]*)/)) return 'string';
    if (stream.match(/v\d+\.\d+\.\d+(?:[-+][a-zA-Z0-9.]+)?/)) return 'number';
    if (stream.match(/[^\n]/)) return null;
    return null;
  },
});

/** C#: the keywords, strings, comments, attributes, and type names. */
export const csharp: StreamLanguageType = StreamLanguage.define({
  name: 'csharp',
  token(stream) {
    if (stream.match(/\/\*/)) { stream.skipTo('*'); stream.eat('*'); return 'comment'; }
    if (stream.match(/\/\/[^\n]*/)) return 'comment';
    if (stream.match(/@"(?:[^"\\]|\\.)*"/)) return 'string';
    if (stream.match(/"(?:[^"\\\n]|\\.)*"/)) return 'string';
    if (stream.match(/'(?:[^'\\\n]|\\.)*'/)) return 'string';
    if (stream.match(/\b[0-9][0-9a-fA-FxXuUlL]*\b/)) return 'number';
    if (stream.match(/\b(readonly|const|static|abstract|sealed|virtual|override|public|private|protected|internal|new|this|base|ref|out|in|params|yield|async|await|lock|checked|unchecked|is|as|nameof|sizeof|typeof|event|struct|enum|interface|class|namespace|using|record|delegate|operator|init|get|set|value|var|void|bool|int|long|short|byte|char|float|double|decimal|string|object|true|false|null|if|else|for|foreach|while|do|switch|case|default|break|continue|return|throw|try|catch|finally)\b/)) {
      return 'keyword';
    }
    if (stream.match(/\[/)) return 'meta';
    if (stream.match(/[A-Z][A-Za-z0-9_]*/)) return 'className';
    if (stream.match(/[a-z][A-Za-z0-9_]*/)) return 'variableName';
    if (stream.match(/[+\-*/%=<>!&|~^?]+/)) return 'operator';
    if (stream.match(/[{}()[\];,.:]/)) return 'punctuation';
    if (stream.match(/[^\n]/)) return null;
    return null;
  },
});

/** Ruby: the keywords, strings, symbols, comments, and decorators. */
export const ruby: StreamLanguageType = StreamLanguage.define({
  name: 'ruby',
  token(stream) {
    if (stream.match(/#[^\n]*/)) return 'comment';
    if (stream.match(/%[rRwWqQs]?\(/)) {
      // Multi-line string; consume to matching close paren.
      stream.skipTo(')');
      if (stream.eat(')')) return 'string';
      return 'string';
    }
    if (stream.match(/"""/)) return 'string';
    if (stream.match(/"(?:[^"\\\n]|\\.)*"/)) return 'string';
    if (stream.match(/'(?:[^'\\\n]|\\.)*'/)) return 'string';
    if (stream.match(/:/)) {
      stream.eat(/[a-zA-Z_][a-zA-Z0-9_?!]*/);
      return 'string';
    }
    if (stream.match(/@@?\w+/)) return 'variableName';
    if (stream.match(/[0-9][0-9a-fA-FxX_]*\b/)) return 'number';
    if (stream.match(/\b(def|class|module|include|extend|require|require_relative|end|if|elsif|else|unless|case|when|then|for|while|until|do|begin|rescue|ensure|raise|return|yield|lambda|proc|super|self|attr_accessor|attr_reader|attr_writer|true|false|nil)\b/)) {
      return 'keyword';
    }
    if (stream.match(/[A-Z][A-Za-z0-9_]*/)) return 'className';
    if (stream.match(/[a-z_][a-zA-Z0-9_]*[!?]?/)) return 'variableName';
    if (stream.match(/[+\-*/%=<>!&|~^?]+/)) return 'operator';
    if (stream.match(/[{}()[\];,.:]/)) return 'punctuation';
    if (stream.match(/[^\n]/)) return null;
    return null;
  },
});

/** Scala: the keywords, strings, comments, and type names. */
export const scala: StreamLanguageType = StreamLanguage.define({
  name: 'scala',
  token(stream) {
    if (stream.match(/\/\*/)) { stream.skipTo('*'); stream.eat('*'); return 'comment'; }
    if (stream.match(/\/\/[^\n]*/)) return 'comment';
    if (stream.match(/"""/)) return 'string';
    if (stream.match(/"(?:[^"\\\n]|\\.)*"/)) return 'string';
    if (stream.match(/[0-9][0-9a-fA-FxXlL]*\b/)) return 'number';
    if (stream.match(/\b(object|class|trait|extends|with|override|def|val|var|type|new|this|super|abstract|sealed|final|case|match|import|package|if|else|for|yield|while|return|throw|try|catch|finally|implicit|lazy|private|protected|enum|given|using|extension|inline|opaque|export)\b/)) {
      return 'keyword';
    }
    if (stream.match(/[A-Z][A-Za-z0-9_]*/)) return 'className';
    if (stream.match(/[a-z_][a-zA-Z0-9_]*/)) return 'variableName';
    if (stream.match(/[+\-*/%=<>!&|~^?]+/)) return 'operator';
    if (stream.match(/[{}()[\];,.:]/)) return 'punctuation';
    if (stream.match(/[^\n]/)) return null;
    return null;
  },
});

/** Bash: the keywords, strings, variables, comments, and shebang. */
export const bash: StreamLanguageType = StreamLanguage.define({
  name: 'bash',
  token(stream) {
    if (stream.sol() && stream.match(/#!.*$/)) return 'comment';
    if (stream.match(/#[^\n]*/)) return 'comment';
    if (stream.match(/"(?:[^"\\\n]|\\.)*"/)) return 'string';
    if (stream.match(/'(?:[^'\n]|\\')*'/)) return 'string';
    if (stream.match(/\$\{[^\n}]*\}/)) return 'variableName';
    if (stream.match(/\$\w+/)) return 'variableName';
    if (stream.match(/[0-9]+\b/)) return 'number';
    if (stream.match(/\b(if|then|else|elif|fi|for|in|do|done|while|until|case|esac|function|select|time|coproc|return|exit|break|continue|local|export|declare|readonly|set|unset|shift|source|eval|exec|trap|wait|true|false|echo|printf|read|let|test)\b/)) {
      return 'keyword';
    }
    if (stream.match(/[+\-*/%=<>!&|~^?]+/)) return 'operator';
    if (stream.match(/[{}()[\];,.:]/)) return 'punctuation';
    if (stream.match(/[^\n]/)) return null;
    return null;
  },
});

/** TOML: the keys, strings, numbers, booleans, and comments. */
export const toml: StreamLanguageType = StreamLanguage.define({
  name: 'toml',
  token(stream) {
    if (stream.match(/#[^\n]*/)) return 'comment';
    if (stream.match(/"""[\s\S]*?"""/)) return 'string';
    if (stream.match(/"(?:[^"\\\n]|\\.)*"/)) return 'string';
    if (stream.match(/'(?:[^'\n]|\\')*'/)) return 'string';
    if (stream.match(/\[\[?/)) return 'punctuation';
    if (stream.match(/[a-zA-Z_][a-zA-Z0-9_.-]*(?=\s*=)/)) return 'propertyName';
    if (stream.match(/\b(true|false)\b/)) return 'bool';
    if (stream.match(/[0-9][0-9a-fA-FxX_.:-]*\b/)) return 'number';
    if (stream.match(/[a-zA-Z_][a-zA-Z0-9_.-]*/)) return 'variableName';
    if (stream.match(/=/)) return 'operator';
    if (stream.match(/,/)) return 'punctuation';
    if (stream.match(/\[|\]/)) return 'punctuation';
    if (stream.match(/[^\n]/)) return null;
    return null;
  },
});

/**
 * The small grammars, by the language name `languageForFile` gives them.
 * The names that have no grammar are absent, and the caller falls back to
 * plain text.
 */
export const SMALL_GRAMMARS: Record<string, StreamLanguageType> = {
  dockerfile,
  makefile,
  env,
  requirements,
  go: goMod,
  csharp,
  ruby,
  scala,
  bash,
  toml,
};

/**
 * The grammar a language id gets from this module, or undefined when the
 * language is not one of the small ones (the caller then uses the big
 * published grammars, or falls back to plain text).
 */
export function smallGrammar(language: string): StreamLanguageType | undefined {
  return SMALL_GRAMMARS[language];
}
