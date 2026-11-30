import { mkdirSync, rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

import { _electron as electron, expect, test } from '@playwright/test';

import { electronDirOf, freshProfile } from './global-setup';

test('a local compiler error opens the exact line and clears after a successful recheck', async () => {
  const server = process.env.AISAI_E2E_SERVER_BIN;
  test.skip(!server, 'Set AISAI_E2E_SERVER_BIN to the executable Go sidecar.');
  test.setTimeout(90_000);

  const profile = freshProfile();
  const project = join(profile, 'project');
  mkdirSync(project);
  writeFileSync(join(project, 'go.mod'), 'module example.com/diagnostic\n\ngo 1.22\n');
  writeFileSync(join(project, 'main.go'), 'package main\nfunc main() { _ = missingVariable }\n');

  const electronDir = electronDirOf(test.info().config);
  const env = { ...process.env };
  delete env.ELECTRON_RUN_AS_NODE;
  let app: Awaited<ReturnType<typeof electron.launch>> | undefined;
  try {
    app = await electron.launch({
      args: [`--user-data-dir=${profile}`, electronDir],
      cwd: electronDir,
      env: { ...env, AISAI_SERVER_BIN: server!, AISAI_WORKSPACE: join(profile, 'workspace'), DISABLE_LLM: '1' },
    });
    await app.evaluate(({ dialog }, path) => {
      dialog.showOpenDialog = async () => ({ canceled: false, filePaths: [path] });
    }, project);
    const window = await app.firstWindow();
    await window.waitForFunction(() => window.aisai?.getStatus().state === 'ready');
    await window.locator('[data-tour="open-folder"]').click();

    const check = window.locator('[data-tour="preprod-check"]');
    await expect(check).toBeEnabled({ timeout: 15_000 });
    await check.click();
    const problem = window.locator('.problems-item').filter({ hasText: 'undefined: missingVariable' }).first();
    await expect(problem).toBeVisible({ timeout: 40_000 });
    await expect(problem).toContainText('Ln 2');
    await problem.click();

    const brokenLine = window.locator('.cm-line').filter({ hasText: 'missingVariable' });
    await expect(brokenLine).toBeVisible();
    await expect(brokenLine.locator('.cm-diag-error')).toBeVisible();
    const editor = window.locator('.cm-content');
    await editor.focus();
    await window.keyboard.press(process.platform === 'darwin' ? 'Meta+A' : 'Control+A');
    await window.keyboard.insertText('package main\nfunc main() {}\n');
    const save = window.locator('.file-header').getByRole('button', { name: 'Save', exact: true });
    await save.click();
    await expect(save).toBeHidden();

    await check.click();
    await expect(window.locator('.problems-step-badge.is-pass').first()).toBeVisible({ timeout: 30_000 });
    await expect(problem).toHaveCount(0);
    await expect(window.locator('.cm-diag-error')).toHaveCount(0);
  } finally {
    await app?.close();
    rmSync(profile, { recursive: true, force: true });
  }
});
