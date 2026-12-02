/**
 * Syntax highlighting in the code view and the diff view.
 *
 * The test opens Python, TypeScript and Go files in the code view and asserts
 * that the CodeMirror editor produces highlighted token spans. CodeMirror 6
 * applies the HighlightStyle by assigning CSS classes to spans inside
 * .cm-line; a highlighted file has spans with non-empty class attributes.
 *
 * It then opens the same files' proposed fixes and asserts that the diff
 * lines carry the tok-* classes the shared highlighter (lib/highlight.ts)
 * assigns.
 *
 * The flow mirrors audit-flow.spec.ts: pull the vendored Flask fixture,
 * scan it, open a finding (which opens the file), propose a fix (which
 * opens the diff).
 */

import { rmSync } from 'node:fs';
import { join } from 'node:path';

import { _electron as electron, expect, test, type ElectronApplication, type Page } from '@playwright/test';

import { electronDirOf, freshProfile, STUB_RELATIVE_PATH } from './global-setup';

let app: ElectronApplication;
let window: Page;
let profile: string;

test.describe('syntax highlighting', () => {
  test.beforeAll(async () => {
    const electronDir = electronDirOf(test.info().config);
    profile = freshProfile();
    const env = { ...process.env };
    delete env.ELECTRON_RUN_AS_NODE;
    app = await electron.launch({
      args: [`--user-data-dir=${profile}`, electronDir],
      cwd: electronDir,
      env: {
        ...env,
        AISAI_SERVER_BIN: join(electronDir, STUB_RELATIVE_PATH),
        DISABLE_LLM: '1',
        AISAI_SMOKE_SCREENSHOT: '',
      },
    });
    window = await app.firstWindow();
    await window.waitForLoadState('domcontentloaded');
  });

  test.afterAll(async () => {
    await app?.close();
    rmSync(profile, { recursive: true, force: true });
  });

  test('a Python file opens with highlighted tokens in the code view', async () => {
    // Pull the fixture package and scan it, following the same flow as
    // audit-flow.spec.ts.
    await window.fill('#package-input', 'flask');
    await window.selectOption('#version-input', '2.0.0');
    await window.getByRole('button', { name: 'Pull', exact: true }).click();
    await window.getByRole('button', { name: 'Static scan' }).click();
    await expect(window.locator('.finding-card').first()).toBeVisible();

    // Opening the finding card opens the file in the code view.
    const card = window.locator('.finding-card', { hasText: 'flask/security.py' }).first();
    await card.click();
    await expect(window.locator('.cm-line').first()).toBeVisible();

    // CodeMirror applies the HighlightStyle by assigning CSS classes to
    // spans inside .cm-line. A highlighted file has spans with non-empty
    // class attributes; a plain file would have no spans or only empty
    // ones. The grammar loads asynchronously, so poll for the spans.
    await expect
      .poll(async () => {
        return window.evaluate(() => {
          const spans = document.querySelectorAll('.cm-line span[class]');
          let count = 0;
          for (const s of spans) {
            const cls = s.getAttribute('class') ?? '';
            if (cls && !cls.startsWith('cm-')) count++;
          }
          return count;
        });
      }, { timeout: 10000 })
      .toBeGreaterThan(0);
  });

  test('the diff view shows highlighted tokens', async () => {
    // The diff view opens when a fix is proposed.
    const card = window.locator('.finding-card', { hasText: 'flask/security.py' }).first();
    await card.getByRole('button', { name: 'Propose fix' }).click();

    // Wait for the diff lines to appear.
    await expect(window.locator('.diff-line').first()).toBeVisible();

    // Poll for the tok-* spans. The highlight is async; the diff view
    // may re-render while the highlight is in flight, so the spans may
    // appear and disappear. Poll with a long timeout.
    await expect
      .poll(async () => {
        return window.evaluate(() => {
          return document.querySelectorAll('.diff-line .text span[class*="tok-"]').length;
        });
      }, { timeout: 15000, intervals: [200] })
      .toBeGreaterThan(0);
  });

  /**
   * Waits until the code view has tokenized the file currently open.
   * CodeMirror names its highlight spans with a non-`cm-` class, so any
   * span in a line with a class that does not start with `cm-` is a token.
   */
  async function waitForCodeTokens(): Promise<void> {
    await expect
      .poll(async () => {
        return window.evaluate(() => {
          const spans = document.querySelectorAll('.cm-line span[class]');
          let count = 0;
          for (const s of spans) {
            const cls = s.getAttribute('class') ?? '';
            if (cls && !cls.startsWith('cm-')) count++;
          }
          return count;
        });
      }, { timeout: 10000 })
      .toBeGreaterThan(0);
  }

  /**
   * Proposes the fix for the finding in the named file and waits until the
   * diff view has tokenized its lines.
   */
  async function waitForDiffTokens(file: string): Promise<void> {
    const card = window.locator('.finding-card', { hasText: file }).first();
    await card.getByRole('button', { name: 'Propose fix' }).click();
    await expect(window.locator('.diff-line').first()).toBeVisible();
    await expect
      .poll(async () => {
        return window.evaluate(() => {
          return document.querySelectorAll('.diff-line .text span[class*="tok-"]').length;
        });
      }, { timeout: 15000, intervals: [200] })
      .toBeGreaterThan(0);
  }

  test('a TypeScript file opens with highlighted tokens in the code view', async () => {
    const card = window.locator('.finding-card', { hasText: 'flask/audit_sample.ts' }).first();
    await card.click();
    await expect(window.locator('.cm-line').first()).toBeVisible();
    await waitForCodeTokens();
  });

  test('a Go file opens with highlighted tokens in the code view', async () => {
    const card = window.locator('.finding-card', { hasText: 'flask/audit_sample.go' }).first();
    await card.click();
    await expect(window.locator('.cm-line').first()).toBeVisible();
    await waitForCodeTokens();
  });

  test('the TypeScript fix opens in the diff view with highlighted tokens', async () => {
    await waitForDiffTokens('flask/audit_sample.ts');
  });

  test('the Go fix opens in the diff view with highlighted tokens', async () => {
    await waitForDiffTokens('flask/audit_sample.go');
  });
});
