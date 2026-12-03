// @vitest-environment jsdom
/**
 * The one highlighter the app uses everywhere.
 *
 * The code view, the diff view and the chat's code blocks all tokenize
 * through lib/highlight.ts, with the same grammar and the same colours.
 * This test checks the guarantees that rest on that: every language the
 * app highlights really produces tokens, the themes define every colour
 * a token can take, the tokens stay readable, and the highlighting never
 * changes the text or the line count.
 */

import { describe, expect, it, vi } from 'vitest';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';

import {
  HIGHLIGHT_MAX_BYTES,
  HIGHLIGHT_MAX_LINE,
  highlightCode,
  isBinary,
  languageExtensionFor,
  shouldHighlight,
} from '../src/lib/highlight';
import { contrast, MINIMUM_CONTRAST } from '../src/lib/tint';
import { EDITOR_THEMES, type CodePalette } from '../src/state/prefs';

/** A sample of every language the app highlights, with a keyword, a string and a comment in it where the grammar supports those token types. */
const SAMPLES: Array<[string, string]> = [
  ['python', 'def hello(name):\n    # greet\n    return "hi " + name\n'],
  ['javascript', '// greet\nfunction hello() {\n  return "hi";\n}\n'],
  ['typescript', '// greet\ntype Name = string;\nfunction hello(): string {\n  return "hi";\n}\n'],
  ['go', 'package main\n\n// greet\nfunc hello() string {\n\treturn "hi"\n}\n'],
  ['rust', '/// greet\nfn hello() -> String {\n    String::from("hi")\n}\n'],
  ['java', 'class Hello {\n  // greet\n  String hello() { return "hi"; }\n}\n'],
  ['cpp', '// greet\nstd::string name = "hi";\nint main() {\n  return 0; // done\n}\n'],
  ['php', '<?php // greet\nfunction hello() {\n  return "hi";\n}\n'],
  ['json', '{"name": "value", "count": 42}\n'],
  ['yaml', '# greet\nname: value\n'],
  ['xml', '<!-- greet -->\n<name>value</name>\n'],
  ['markdown', '# Heading\n\nA *link* and `code`.\n'],
  ['csharp', '// greet\nusing System;\nclass Hello {\n  static void Main() { System.Console.WriteLine("hi"); }\n}\n'],
  ['ruby', '# greet\ndef hello\n  puts "hi"\nend\n'],
  ['scala', '// greet\nobject Hello {\n  val name = "hi"\n}\n'],
  ['bash', '# greet\necho "hi"\n'],
  ['toml', '# greet\n[package]\nname = "value"\n'],
  ['dockerfile', '# greet\nFROM base\nRUN echo "hi"\n'],
  ['makefile', '# greet\nhello:\n\techo "hi"\n'],
  ['env', '# greet\nNAME=value\n'],
  ['requirements', '# greet\nflask==2.0.0\n'],
  ['gomod', 'module example.com/x\n\n// greet\ngo 1.21\n'],
];

/** The sample a language is tested with, by the id `languageExtensionFor` uses. */
function sampleFor(language: string): string | undefined {
  return SAMPLES.find(([id]) => id === language)?.[1];
}

/**
 * The token classes a sample must produce. Most programming languages have
 * keywords, strings and comments. Config and manifest formats (JSON, YAML,
 * TOML, env, Makefile, requirements, XML, Markdown) use property names,
 * strings or structural tokens instead, so the required set varies.
 */
function requiredClasses(language: string): string[] {
  switch (language) {
    case 'json':
      return ['tok-property', 'tok-string'];
    case 'yaml':
      return ['tok-property', 'tok-comment'];
    case 'xml':
      return ['tok-comment', 'tok-tag'];
    case 'markdown':
      return ['tok-heading'];
    case 'toml':
      return ['tok-string', 'tok-comment', 'tok-property'];
    case 'makefile':
      return ['tok-comment'];
    case 'env':
      return ['tok-comment'];
    case 'requirements':
      return ['tok-comment'];
    default:
      return ['tok-keyword', 'tok-string', 'tok-comment'];
  }
}

describe('the shared highlighter', () => {
  it('gives every supported language a grammar', async () => {
    for (const [language] of SAMPLES) {
      // 'gomod' is go.mod, which resolves to the small grammar by file name.
      const ext = language === 'gomod' ? await languageExtensionFor('go', 'go.mod') : await languageExtensionFor(language);
      const parts = Array.isArray(ext) ? ext.length : 1;
      expect(parts, `no grammar for ${language}`).toBeGreaterThan(0);
    }
  });

  it('tokenizes meaningful tokens in every supported language', async () => {
    for (const [language] of SAMPLES) {
      const sample = sampleFor(language);
      if (!sample) continue;
      const id = language === 'gomod' ? 'go' : language;
      const lines = await highlightCode(sample, id, language === 'gomod' ? 'go.mod' : undefined);
      const html = lines.join('\n');
      for (const cls of requiredClasses(language)) {
        expect(html, `${language} produced no ${cls}`).toContain(cls);
      }
    }
  });

  it('highlights complete previews even if the editor parsing time budget would expire', async () => {
    let elapsed = 0;
    const clock = vi.spyOn(Date, 'now').mockImplementation(() => (elapsed += 100));
    try {
      const sample = '\n\n' + '# leading comment\n'.repeat(200) + 'name = "tail"\n';
      const preview = await highlightCode(sample, 'python');
      expect(preview).toHaveLength(sample.split('\n').length);
      expect(preview.slice(0, 2)).toEqual(['', '']);
      expect(preview.at(-2)).toContain('tok-string');
      expect(preview.at(-1)).toBe('');
    } finally {
      clock.mockRestore();
    }
  });

  it('never changes the text, line by line', async () => {
    const strip = (html: string): string => {
      // Use a <pre> so the DOM preserves leading whitespace that a
      // bare text/html parse would trim from the body.
      const el = new DOMParser().parseFromString(`<pre>${html}</pre>`, 'text/html');
      return el.querySelector('pre')?.textContent ?? '';
    };
    for (const [language] of SAMPLES) {
      const sample = sampleFor(language);
      if (!sample) continue;
      const id = language === 'gomod' ? 'go' : language;
      const original = sample.split('\n');
      const lines = await highlightCode(sample, id, language === 'gomod' ? 'go.mod' : undefined);
      expect(lines.length, `${language} line count`).toBe(original.length);
      for (let i = 0; i < original.length; i++) {
        expect(strip(lines[i]), `${language} line ${i + 1}`).toBe(original[i]);
      }
    }
  });

  it('leaves an unknown language plain', async () => {
    const lines = await highlightCode('def f():\n    pass', undefined);
    expect(lines).toEqual(['def f():', '    pass']);
  });

  it('resolves the grammar for go.mod and for Go source differently', async () => {
    const forMod = await languageExtensionFor('go', 'go.mod');
    const forSource = await languageExtensionFor('go', 'main.go');
    expect(forMod).not.toBe(forSource);
    const mod = (await highlightCode('module x\n\ngo 1.21', 'go')) as unknown;
    expect(mod).toBeDefined();
  });
});

describe('the size guards', () => {
  it('refuses a file that is too large', () => {
    const big = 'a'.repeat(HIGHLIGHT_MAX_BYTES + 1);
    expect(shouldHighlight(big, 'python')).toBe(false);
    expect(shouldHighlight(big.slice(0, HIGHLIGHT_MAX_BYTES), 'python')).toBe(true);
  });

  it('refuses a file that is binary', () => {
    expect(isBinary('hello\0world')).toBe(true);
    expect(isBinary('hello world')).toBe(false);
    expect(shouldHighlight('x\0y'.repeat(10), 'python')).toBe(false);
  });

  it('returns a large file unhighlighted', async () => {
    const big = 'a'.repeat(HIGHLIGHT_MAX_BYTES + 10);
    const lines = await highlightCode(big, 'python');
    expect(lines.length).toBe(1);
    expect(lines.every((line) => !line.includes('tok-'))).toBe(true);
  });

  it('caps a single line at the per-line limit, and keeps it intact', async () => {
    const long = 'x'.repeat(HIGHLIGHT_MAX_LINE + 50);
    const sample = `var a = 1\n${long}\n// after`;
    const lines = await highlightCode(sample, 'javascript');
    expect(lines.length).toBe(3);
    const stripped = (html: string): string => {
      const el = new DOMParser().parseFromString(`<pre>${html}</pre>`, 'text/html');
      return el.querySelector('pre')?.textContent ?? '';
    };
    // The whole line comes back, tokenized only up to the cap.
    expect(stripped(lines[1])).toBe(long);
  });
});

describe('the editor themes', () => {
  const TOKEN_KEYS: Array<keyof CodePalette> = [
    'bg',
    'fg',
    'gutter',
    'keyword',
    'string',
    'number',
    'comment',
    'function',
    'type',
    'operator',
    'property',
    'variable',
    'constant',
    'decorator',
    'regex',
    'escape',
    'tag',
    'attribute',
    'heading',
    'link',
    'diffAdd',
    'diffRemove',
  ];

  it('defines every colour a token can take', () => {
    expect(EDITOR_THEMES.length).toBe(10);
    for (const theme of EDITOR_THEMES) {
      for (const key of TOKEN_KEYS) {
        const value = theme.palette[key];
        expect(value, `${theme.id} is missing ${key}`).toMatch(/^#[0-9a-f]{6}$/i);
      }
    }
  });

  it('keeps every token colour readable on the code background', () => {
    for (const theme of EDITOR_THEMES) {
      for (const key of TOKEN_KEYS) {
        if (key === 'bg') continue;
        const ratio = contrast(theme.palette[key], theme.palette.bg);
        expect(
          ratio,
          `${theme.id}: ${key} on bg is ${ratio.toFixed(2)}:1`,
        ).toBeGreaterThanOrEqual(MINIMUM_CONTRAST);
      }
    }
  });
});

describe('the chat fence languages', () => {
  it('resolves the short fence names to the same grammars', async () => {
    const py = (await highlightCode('def f():\n    # greet\n    return "hi"', 'py')).join('\n');
    expect(py).toContain('tok-keyword');
    const ts = (await highlightCode('type Name = string; // greet', 'ts')).join('\n');
    expect(ts).toContain('tok-keyword');
    const sh = (await highlightCode('# greet\necho "hi"\n', 'sh')).join('\n');
    expect(sh).toContain('tok-comment');
  });

  it('highlights HTML with the XML grammar', async () => {
    const html = (await highlightCode('<html><body><!-- greet --></body></html>', 'html')).join('\n');
    expect(html).toContain('tok-tag');
  });
});

describe('the diff view wiring', () => {
  it('tints the added and removed lines with the theme palette, direct children only', () => {
    // __dirname rather than import.meta.url: under the jsdom environment the
    // global URL resolves relative refs against the page, not the file.
    const css = readFileSync(join(__dirname, '../src/styles/app.css'), 'utf8');
    // The line background comes from the editor theme's diff palette, with a
    // static fallback for before applyPrefs has run.
    expect(css).toContain('var(--code-diffAdd');
    expect(css).toContain('var(--code-diffRemove');
    // The sign and text colour the direct children of the line, so the token
    // colours inside them stay the highlighter's own.
    expect(css).toContain('.diff-line.add > .sign');
    expect(css).toContain('.diff-line.add > .text');
    expect(css).toContain('.diff-line.remove > .sign');
    expect(css).toContain('.diff-line.remove > .text');
  });
});

describe('the 5 MB minified file', () => {
  it('opens unhighlighted and untokenized', async () => {
    const minified = 'a'.repeat(5 * 1024 * 1024);
    expect(shouldHighlight(minified, 'javascript')).toBe(false);
    const lines = await highlightCode(minified, 'javascript');
    expect(lines.length).toBe(1);
    expect(lines[0].includes('tok-')).toBe(false);
  });
});
