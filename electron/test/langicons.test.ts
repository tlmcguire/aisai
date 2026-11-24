// @vitest-environment jsdom
/**
 * The files of a project are told apart by the logo of their language.
 *
 * The marks are the file icons of an editor, so a Python file, a Rust file
 * and a Markdown file are known at a glance instead of by their extension.
 */

import { describe, expect, it } from 'vitest';

import { fileSymbol, isScanned, isSmallGrammarLanguage, languageForFile, languageOf, toHighlightLanguage } from '../src/lib/langicons';

describe('the language of a file', () => {
  it('is known by the extension', () => {
    expect(languageOf('app.py')).toBe('python');
    expect(languageOf('main.rs')).toBe('rust');
    expect(languageOf('Program.cs')).toBe('csharp');
    expect(languageOf('README.md')).toBe('markdown');
    expect(languageOf('main.cpp')).toBe('cpp');
  });

  it('is known for the files that are named rather than extended', () => {
    expect(languageOf('Dockerfile')).toBe('docker');
    expect(languageOf('Cargo.toml')).toBe('rust');
    expect(languageOf('.env')).toBe('env');
  });

  it('is unknown for a file AISAI has never heard of', () => {
    expect(languageOf('mystery.qqq')).toBeUndefined();
  });

  it('is known for the files that carry no extension', () => {
    expect(languageForFile('Dockerfile', '')).toBe('docker');
    expect(languageForFile('Containerfile', '')).toBe('docker');
    expect(languageForFile('Makefile', '')).toBe('make');
    expect(languageForFile('Gnumakefile', '')).toBe('make');
    expect(languageForFile('Pipfile', '')).toBe('python');
    expect(languageForFile('Cargo.lock', '')).toBe('toml');
    expect(languageForFile('requirements.txt', '')).toBe('requirements');
    expect(languageForFile('requirements-dev.txt', '')).toBe('requirements');
    expect(languageForFile('.env', '')).toBe('env');
    expect(languageForFile('.env.local', '')).toBe('env');
    expect(languageForFile('go.mod', '')).toBe('go');
  });

  it('is known from the shebang of a script without an extension', () => {
    expect(languageForFile('run', '#!/usr/bin/env python')).toBe('python');
    expect(languageForFile('run', '#!/usr/bin/env python3')).toBe('python');
    expect(languageForFile('run', '#!/bin/sh')).toBe('shell');
    expect(languageForFile('run', '#!/usr/bin/env bash')).toBe('shell');
    expect(languageForFile('run', '#!/usr/bin/env ruby')).toBe('ruby');
    expect(languageForFile('run', 'x = 1')).toBeUndefined();
  });

  it('follows the scanner when it parsed the file', () => {
    expect(languageForFile('run', 'x = 1', 'python')).toBe('python');
  });

  it('maps the icon name to the grammar the highlighter uses', () => {
    expect(toHighlightLanguage('docker')).toBe('dockerfile');
    expect(toHighlightLanguage('make')).toBe('makefile');
    expect(toHighlightLanguage('shell')).toBe('bash');
    expect(toHighlightLanguage('env')).toBe('env');
    expect(toHighlightLanguage('requirements')).toBe('requirements');
    expect(toHighlightLanguage('npm')).toBe('json');
    expect(toHighlightLanguage('pnpm')).toBe('yaml');
    expect(toHighlightLanguage('tsconfig')).toBe('json');
    expect(toHighlightLanguage('gradle')).toBe('java');
    expect(toHighlightLanguage('python')).toBe('python');
    expect(toHighlightLanguage('html')).toBe('xml');
    expect(toHighlightLanguage('lock')).toBeUndefined();
    expect(toHighlightLanguage('image')).toBeUndefined();
    expect(toHighlightLanguage(undefined)).toBeUndefined();
  });

  it('maps the short names a chat fence may carry to the app language', () => {
    expect(toHighlightLanguage('py')).toBe('python');
    expect(toHighlightLanguage('python3')).toBe('python');
    expect(toHighlightLanguage('js')).toBe('javascript');
    expect(toHighlightLanguage('jsx')).toBe('javascript');
    expect(toHighlightLanguage('ts')).toBe('typescript');
    expect(toHighlightLanguage('tsx')).toBe('typescript');
    expect(toHighlightLanguage('sh')).toBe('bash');
    expect(toHighlightLanguage('zsh')).toBe('bash');
    expect(toHighlightLanguage('yml')).toBe('yaml');
    expect(toHighlightLanguage('md')).toBe('markdown');
    expect(toHighlightLanguage('c#')).toBe('csharp');
  });

  it('tells the small grammars from the published ones', () => {
    expect(isSmallGrammarLanguage('dockerfile')).toBe(true);
    expect(isSmallGrammarLanguage('makefile')).toBe(true);
    expect(isSmallGrammarLanguage('env')).toBe(true);
    expect(isSmallGrammarLanguage('requirements')).toBe(true);
    expect(isSmallGrammarLanguage('csharp')).toBe(true);
    expect(isSmallGrammarLanguage('ruby')).toBe(true);
    expect(isSmallGrammarLanguage('scala')).toBe(true);
    expect(isSmallGrammarLanguage('bash')).toBe(true);
    expect(isSmallGrammarLanguage('toml')).toBe(true);
    expect(isSmallGrammarLanguage('go', 'go.mod')).toBe(true);
    expect(isSmallGrammarLanguage('go', 'go.sum')).toBe(true);
    expect(isSmallGrammarLanguage('go', 'main.go')).toBe(false);
    expect(isSmallGrammarLanguage('go')).toBe(false);
    expect(isSmallGrammarLanguage('python')).toBe(false);
    expect(isSmallGrammarLanguage('json')).toBe(false);
    expect(isSmallGrammarLanguage(undefined)).toBe(false);
  });

  it('is known for the languages AISAI scans', () => {
    expect(isScanned('app.py')).toBe(true);
    expect(isScanned('notes.txt')).toBe(false);
  });
});

describe('the symbol of a file', () => {
  it('is the logo of the language', () => {
    const symbol = fileSymbol('app.py', true);
    expect(symbol).not.toBeNull();
    expect(symbol?.tagName.toLowerCase()).toBe('svg');
    expect(symbol?.getAttribute('viewBox')).toBeTruthy();
    expect(symbol?.querySelectorAll('path').length).toBeGreaterThan(0);
  });

  it('is dimmed for a language AISAI cannot scan', () => {
    expect(fileSymbol('notes.txt', false)?.getAttribute('class')).toBe('file-symbol is-plain');
    expect(fileSymbol('app.py', true)?.getAttribute('class')).toBe('file-symbol');
  });

  it('is nothing for a file AISAI has never heard of', () => {
    expect(fileSymbol('mystery.qqq', true)).toBeNull();
  });
});
