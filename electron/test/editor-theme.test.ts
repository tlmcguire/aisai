// @vitest-environment jsdom
/**
 * The editor's own styles, and the guard that decides which files get a grammar.
 *
 * The finding-line tint marks a finding without recoloring the syntax tokens
 * inside it: a background only, no color. And the grammar guard keeps a
 * 5 MB minified file and a binary file out of the Lezer parser, so the
 * editor stays responsive.
 */

import { describe, expect, it } from 'vitest';

import { EDITOR_THEME_SPEC, FINDING_LINE_CLASS, languageExtensionForFile } from '../src/views/codeEditor';

describe('the finding line tint', () => {
  it('sets a background only, so the token colours inside the line are untouched', () => {
    const style = EDITOR_THEME_SPEC[FINDING_LINE_CLASS];
    expect(style.backgroundColor).toContain('color-mix');
    expect(style.color).toBeUndefined();
  });
});

describe('the grammar guard of the editor', () => {
  it('opens a 5 MB minified file with no grammar', async () => {
    const big = 'x'.repeat(5 * 1024 * 1024);
    const ext = await languageExtensionForFile('bundle.js', big, 'javascript');
    expect(Array.isArray(ext) ? ext.length : 1).toBe(0);
  });

  it('opens a binary file with no grammar', async () => {
    const ext = await languageExtensionForFile('main.py', 'x\0y\n', 'python');
    expect(Array.isArray(ext) ? ext.length : 1).toBe(0);
  });

  it('gives a small Python file its grammar', async () => {
    const ext = await languageExtensionForFile('main.py', 'def f():\n    pass\n', 'python');
    expect(Array.isArray(ext) ? ext.length : 1).toBeGreaterThan(0);
  });

  it('gives go.mod the module-file grammar', async () => {
    const ext = await languageExtensionForFile('go.mod', 'module example.com/x\n\ngo 1.21\n');
    expect(Array.isArray(ext) ? ext.length : 1).toBeGreaterThan(0);
  });
});
