/**
 * Client-side problem matchers and clickable file:line link extraction for
 * W19 (Debug terminal, diagnostics & pre-prod checks).
 *
 * Parses Go compiler/vet/panic output, TypeScript (tsc), ESLint stylish,
 * Python tracebacks / ruff / mypy, Rust / Cargo, and GCC / Clang diagnostics
 * into structured DiagnosticItem entries.
 */

export type ProblemSeverity = 'error' | 'warning' | 'info';

export interface ProblemItem {
  id: string;
  file: string;
  line: number;
  col?: number;
  severity: ProblemSeverity;
  source: string;
  code?: string;
  message: string;
  origin: 'inline' | 'check' | 'terminal' | 'debug';
}

export interface FileLinkMatch {
  start: number;
  end: number;
  file: string;
  line: number;
  col?: number;
}

// eslint-disable-next-line no-control-regex
const ANSI_RE = /\x1b\[[0-9;]*[a-zA-Z]/g;

const TSC_PAREN_RE = /^\s*([^\s:(][^:(]*\.[A-Za-z0-9_]+)\((\d+),(\d+)\):\s+(error|warning)\s+(TS\d+):\s+(.+)$/;
const TSC_COLON_RE = /^\s*([^\s:][^:]*\.[A-Za-z0-9_]+):(\d+):(\d+)\s+-\s+(error|warning)\s+(TS\d+):\s+(.+)$/;
const RUST_HEAD_RE = /^(error|warning)(?:\[([A-Za-z0-9_]+)\])?:\s+(.+)$/;
const RUST_LOC_RE = /^\s*-->\s+([^:]+):(\d+):(\d+)\s*$/;
const PY_FRAME_RE = /^\s*File\s+"([^"]+)",\s+line\s+(\d+)(?:,\s+in\s+(.+))?$/;
const PY_EXC_RE = /^([A-Za-z_][A-Za-z0-9_.]*(?:Error|Exception|Warning|Exit|Interrupt))(?::\s*(.*))?$/;
const ESLINT_FILE_RE = /^([^\s].*\.(?:ts|tsx|js|jsx|mjs|cjs|vue|svelte))$/;
const ESLINT_ITEM_RE = /^\s+(\d+):(\d+)\s+(error|warning)\s+(.+?)\s{2,}([\w@/-]+)\s*$/;
const GO_PANIC_HEAD_RE = /^(panic:\s+.+|fatal error:\s+.+)$/;
const GO_PANIC_FRAME_RE = /^\t([^\s:]+\.go):(\d+)(?:\s+\+0x[0-9a-fA-F]+)?\s*$/;
const COLON_DIAG_RE = /^\s*(?:vet:\s+)?([^\s:][^:]*\.[A-Za-z0-9_]+):(\d+)(?::(\d+))?:\s*(.+)$/;

const SEV_PREFIX_RE = /^(error|fatal error|warning|note|info):\s*(.+)$/i;
const RUFF_CODE_RE = /^([A-Z]{1,4}\d{3,4})\s+(.+)$/;

export function stripAnsi(text: string): string {
  return text.replace(ANSI_RE, '');
}

export function normalizeDiagnosticPath(raw: string, rootDir = ''): string {
  let p = raw.trim().replace(/\\/g, '/');
  if (p.startsWith('./')) p = p.slice(2);
  if (rootDir) {
    const cleanRoot = rootDir.replace(/\\/g, '/').replace(/\/+$/, '');
    if (cleanRoot && p.startsWith(`${cleanRoot}/`)) {
      p = p.slice(cleanRoot.length + 1);
    }
  }
  return p;
}

function toSeverity(raw: string): ProblemSeverity {
  const s = raw.trim().toLowerCase();
  if (s === 'warning' || s === 'warn') return 'warning';
  if (s === 'note' || s === 'info' || s === 'help') return 'info';
  return 'error';
}

function makeId(file: string, line: number, col: number | undefined, severity: string, message: string): string {
  let h = 2166136261;
  const key = `${file}:${line}:${col ?? 0}:${severity}:${message}`;
  for (let i = 0; i < key.length; i++) {
    h ^= key.charCodeAt(i);
    h = Math.imul(h, 16777619);
  }
  return `prob-${(h >>> 0).toString(16)}`;
}

function sourceFromExt(file: string, code: string): string {
  const ext = file.slice(file.lastIndexOf('.')).toLowerCase();
  if (ext === '.go') return 'go';
  if (ext === '.py') return code ? 'ruff' : 'python';
  if (ext === '.rs') return 'cargo';
  if (ext === '.c' || ext === '.cc' || ext === '.cpp' || ext === '.h' || ext === '.hpp') return 'clang';
  if (ext === '.ts' || ext === '.tsx' || ext === '.js' || ext === '.jsx') return 'ts';
  return 'compiler';
}

/**
 * Parses multi-line compiler, linter, typechecker, or runtime output into
 * structured ProblemItem entries.
 */
export function parseDiagnosticsOutput(
  text: string,
  origin: 'check' | 'terminal' | 'debug' = 'terminal',
  rootDir = '',
): ProblemItem[] {
  const cleaned = stripAnsi(text.replace(/\r\n/g, '\n'));
  const lines = cleaned.split('\n');
  const out: ProblemItem[] = [];
  const seen = new Set<string>();

  const add = (item: Omit<ProblemItem, 'id' | 'origin'>): void => {
    const file = normalizeDiagnosticPath(item.file, rootDir);
    const message = item.message.trim();
    if (!file || item.line <= 0 || !message) return;
    const key = `${file}:${item.line}:${item.col ?? 0}:${item.severity}:${message}`;
    if (seen.has(key)) return;
    seen.add(key);
    out.push({
      ...item,
      file,
      message,
      origin,
      id: makeId(file, item.line, item.col, item.severity, message),
    });
  };

  let pendingRust: { sev: ProblemSeverity; code: string; msg: string } | null = null;
  let eslintFile = '';
  let pyFrames: Array<{ file: string; line: number; fn: string }> = [];
  let panicMsg = '';

  const flushPy = (exc: string): void => {
    if (!pyFrames.length) return;
    const last = pyFrames[pyFrames.length - 1];
    const base = exc || 'Python runtime traceback';
    const message = last.fn ? `${base} (in ${last.fn})` : base;
    add({ file: last.file, line: last.line, severity: 'error', source: 'python', message });
    pyFrames = [];
  };

  for (const line of lines) {
    const trimmed = line.trim();

    const panicHead = GO_PANIC_HEAD_RE.exec(trimmed);
    if (panicHead) {
      panicMsg = panicHead[1];
      continue;
    }
    if (panicMsg) {
      const pf = GO_PANIC_FRAME_RE.exec(line);
      if (pf) {
        add({ file: pf[1], line: Number(pf[2]), severity: 'error', source: 'go-runtime', message: panicMsg });
        panicMsg = '';
        continue;
      }
    }

    const pyFrame = PY_FRAME_RE.exec(line);
    if (pyFrame) {
      pyFrames.push({ file: pyFrame[1], line: Number(pyFrame[2]), fn: (pyFrame[3] ?? '').trim() });
      continue;
    }
    if (pyFrames.length > 0) {
      const exc = PY_EXC_RE.exec(trimmed);
      if (exc) {
        flushPy(exc[2] ? `${exc[1]}: ${exc[2]}` : exc[1]);
        continue;
      }
      if (!trimmed) {
        flushPy('');
        continue;
      }
    }

    const rustHead = RUST_HEAD_RE.exec(trimmed);
    if (rustHead) {
      pendingRust = { sev: toSeverity(rustHead[1]), code: rustHead[2] ?? '', msg: rustHead[3] };
      continue;
    }
    if (pendingRust) {
      const loc = RUST_LOC_RE.exec(line);
      if (loc) {
        add({
          file: loc[1],
          line: Number(loc[2]),
          col: Number(loc[3]),
          severity: pendingRust.sev,
          source: 'cargo',
          code: pendingRust.code || undefined,
          message: pendingRust.msg,
        });
        pendingRust = null;
        continue;
      }
    }

    const tscP = TSC_PAREN_RE.exec(line);
    if (tscP) {
      add({
        file: tscP[1],
        line: Number(tscP[2]),
        col: Number(tscP[3]),
        severity: toSeverity(tscP[4]),
        source: 'tsc',
        code: tscP[5],
        message: tscP[6],
      });
      continue;
    }
    const tscC = TSC_COLON_RE.exec(line);
    if (tscC) {
      add({
        file: tscC[1],
        line: Number(tscC[2]),
        col: Number(tscC[3]),
        severity: toSeverity(tscC[4]),
        source: 'tsc',
        code: tscC[5],
        message: tscC[6],
      });
      continue;
    }

    if (eslintFile) {
      const esItem = ESLINT_ITEM_RE.exec(line);
      if (esItem) {
        add({
          file: eslintFile,
          line: Number(esItem[1]),
          col: Number(esItem[2]),
          severity: toSeverity(esItem[3]),
          source: 'eslint',
          code: esItem[5],
          message: esItem[4],
        });
        continue;
      }
      if (!trimmed) {
        eslintFile = '';
        continue;
      }
    }
    if (!line.startsWith(' ') && !line.startsWith('\t') && ESLINT_FILE_RE.test(trimmed)) {
      eslintFile = trimmed;
      continue;
    }

    const colMatch = COLON_DIAG_RE.exec(line);
    if (colMatch) {
      const file = colMatch[1];
      const ln = Number(colMatch[2]);
      const col = colMatch[3] ? Number(colMatch[3]) : undefined;
      let msg = colMatch[4].trim();
      let severity: ProblemSeverity = 'error';
      let code = '';
      const sp = SEV_PREFIX_RE.exec(msg);
      if (sp) {
        severity = toSeverity(sp[1]);
        msg = sp[2].trim();
      } else {
        const rf = RUFF_CODE_RE.exec(msg);
        if (rf) {
          code = rf[1];
          msg = rf[2].trim();
          if (code.startsWith('W') || code.startsWith('I')) severity = 'warning';
        }
      }
      add({
        file,
        line: ln,
        col,
        severity,
        source: sourceFromExt(file, code),
        code: code || undefined,
        message: msg,
      });
    }
  }

  if (pyFrames.length > 0) flushPy('');
  return out;
}

/**
 * Finds clickable `file:line[:col]`, `file(line,col)`, and Python
 * `File "path", line N` references in a single line of terminal or console text.
 */
export function findFileLinks(line: string): FileLinkMatch[] {
  const matches: FileLinkMatch[] = [];
  const clean = stripAnsi(line);

  // Python traceback: File "app/main.py", line 14
  const pyRe = /File\s+"([^"]+)",\s+line\s+(\d+)/g;
  let m: RegExpExecArray | null;
  while ((m = pyRe.exec(clean)) !== null) {
    matches.push({
      start: m.index,
      end: m.index + m[0].length,
      file: normalizeDiagnosticPath(m[1]),
      line: Number(m[2]),
    });
  }

  // TypeScript paren form: src/app.ts(12,5)
  const parenRe = /([A-Za-z0-9_./\\-]+\.[A-Za-z0-9_]+)\((\d+),(\d+)\)/g;
  while ((m = parenRe.exec(clean)) !== null) {
    matches.push({
      start: m.index,
      end: m.index + m[0].length,
      file: normalizeDiagnosticPath(m[1]),
      line: Number(m[2]),
      col: Number(m[3]),
    });
  }

  // Standard file:line[:col] form
  const colonRe = /(?<![\w:/])((?:\.\.?\/|\/)?[A-Za-z0-9_./\\-]+\.[A-Za-z0-9_]+):(\d+)(?::(\d+))?/g;
  while ((m = colonRe.exec(clean)) !== null) {
    // Skip URLs like http://host:8080
    if (m[1].includes('://')) continue;
    const start = m.index;
    const end = m.index + m[0].length;
    if (matches.some((existing) => start < existing.end && end > existing.start)) continue;
    matches.push({
      start,
      end,
      file: normalizeDiagnosticPath(m[1]),
      line: Number(m[2]),
      col: m[3] ? Number(m[3]) : undefined,
    });
  }

  matches.sort((a, b) => a.start - b.start);
  return matches;
}
