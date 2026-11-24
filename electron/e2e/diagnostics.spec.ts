/**
 * W19 End-to-End check: Problems panel, local-only pre-prod check boundary,
 * and jump-to-line navigation.
 */

import { rmSync } from 'node:fs';
import { join } from 'node:path';

import { _electron as electron, expect, test, type ElectronApplication, type Page } from '@playwright/test';

import { electronDirOf, freshProfile, STUB_RELATIVE_PATH } from './global-setup';

let app: ElectronApplication;
let window: Page;
let profile: string;

test.describe('W19 debug diagnostics and Problems panel', () => {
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

  test('blocks Pre-prod check on downloaded packages and shows Problems tab', async () => {
    await window.fill('#package-input', 'flask');
    await window.selectOption('#version-input', '2.0.0');
    await window.getByRole('button', { name: 'Pull', exact: true }).click();
    await expect(window.locator('.project-chip')).toBeVisible();

    const preProdBtn = window.locator('[data-tour="preprod-check"]');
    await expect(preProdBtn).toBeDisabled();

    // Open the bottom panel and switch to the Problems tab.
    await window.locator('[data-tour="terminal"]').click();
    await window.getByRole('tab', { name: /Problems/i }).click();
    await expect(window.locator('.problems-panel')).toBeVisible();
    await expect(window.locator('.problems-notice')).toContainText('flask');
  });
});
