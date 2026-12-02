// @vitest-environment jsdom
/**
 * Inline diagnostics (W18): syntax errors, common typos, and logical errors.
 */

import { describe, expect, it } from 'vitest';

import { analyzeDiagnostics } from '../src/lib/diagnostics';
import { HIGHLIGHT_MAX_BYTES } from '../src/lib/highlight';

describe('inline diagnostics', () => {
  it('detects unclosed and mismatched delimiters on exact offsets', () => {
    const code = 'def f(x:\n    return [1, 2}\n';
    const diags = analyzeDiagnostics(code, 'python');
    const syntax = diags.filter((d) => d.kind === 'syntax');
    expect(syntax.length).toBeGreaterThanOrEqual(2);
    expect(syntax.some((d) => d.line === 1 && d.message.includes("Unclosed '('"))).toBe(true);
    expect(syntax.some((d) => d.line === 2 && d.message.includes("Mismatched delimiter '}'"))).toBe(true);
  });

  it('ignores delimiters inside strings and comments', () => {
    const code = 'def f():\n    # unclosed (\n    return "not [a bug"\n';
    const diags = analyzeDiagnostics(code, 'python');
    expect(diags.filter((d) => d.kind === 'syntax')).toEqual([]);
  });

  it('detects JSON syntax errors and duplicate keys', () => {
    const dup = '{\n  "a": 1,\n  "a": 2\n}\n';
    const dupDiags = analyzeDiagnostics(dup, 'json');
    expect(dupDiags.some((d) => d.kind === 'logic' && d.line === 3 && d.message.includes('Duplicate key "a"'))).toBe(true);

    const bad = '{\n  "a": \n}\n';
    const badDiags = analyzeDiagnostics(bad, 'json');
    expect(badDiags.some((d) => d.kind === 'syntax' && d.severity === 'error')).toBe(true);
  });

  it('flags common keyword and identifier typos outside comments and strings', () => {
    const code = [
      'function demo(items) {',
      '  // retrun inside a comment is ignored',
      '  const msg = "fucntion inside a string is ignored";',
      '  if (items.lenght > 0) {',
      '    retrun items;',
      '  }',
      '}',
    ].join('\n');
    const diags = analyzeDiagnostics(code, 'javascript');
    const typos = diags.filter((d) => d.kind === 'typo');
    expect(typos.length).toBe(2);
    expect(typos[0].line).toBe(4);
    expect(code.slice(typos[0].from, typos[0].to)).toBe('lenght');
    expect(typos[1].line).toBe(5);
    expect(code.slice(typos[1].from, typos[1].to)).toBe('retrun');
  });

  it('flags self-comparisons, constant conditions, and unreachable code', () => {
    const code = [
      'def check(x):',
      '    if x == x:',
      '        return True',
      '        dead = 1',
      '    if False:',
      '        return 0',
      '    return 1',
    ].join('\n');
    const diags = analyzeDiagnostics(code, 'python');
    expect(diags.some((d) => d.kind === 'logic' && d.line === 2 && d.message.includes('itself'))).toBe(true);
    expect(diags.some((d) => d.kind === 'logic' && d.line === 4 && d.message.includes('Unreachable'))).toBe(true);
    expect(diags.some((d) => d.kind === 'logic' && d.line === 5 && d.message.includes('always false'))).toBe(true);
  });

  it('skips binary, oversized, and unsupported files', () => {
    expect(analyzeDiagnostics('retrun\0x', 'python')).toEqual([]);
    expect(analyzeDiagnostics('a'.repeat(HIGHLIGHT_MAX_BYTES + 10), 'javascript')).toEqual([]);
    expect(analyzeDiagnostics('retrun x', 'markdown')).toEqual([]);
  });
});
