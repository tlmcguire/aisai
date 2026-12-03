#!/usr/bin/env node

// Run with tauri-driver on a graphical Linux test runner (Xvfb is fine).
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { mkdtemp, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { setTimeout as pause } from 'node:timers/promises';

const application = resolve(process.argv[2] ?? 'src-tauri/target/release/aisai-desktop');
const endpoint = 'http://127.0.0.1:4444';
const root = await mkdtemp(join(tmpdir(), 'aisai-tauri-test-'));
const workspace = join(root, 'workspace');
const config = join(root, 'config.json');
await writeFile(config, JSON.stringify({ workspace, disableLlm: true }));
const env = {
  ...process.env,
  AISAI_CONFIG: config,
  AISAI_WORKSPACE: workspace,
  AISAI_OFFLINE: '1',
  AISAI_OFFLINE_OLLAMA: '0',
  DISABLE_LLM: '1',
  XDG_CONFIG_HOME: join(root, 'config'),
  XDG_DATA_HOME: join(root, 'data'),
  XDG_CACHE_HOME: join(root, 'cache'),
};
delete env.AISAI_SERVER_BIN; // Require the sidecar that Tauri bundled.
const driver = spawn('tauri-driver', [], { env, stdio: 'inherit' });
let driverError;
driver.once('error', (error) => { driverError = error; });
let session;

async function request(path, method = 'GET', body, timeout = 10_000) {
  const response = await fetch(endpoint + path, {
    method,
    headers: body ? { 'content-type': 'application/json' } : undefined,
    body: body ? JSON.stringify(body) : undefined,
    signal: AbortSignal.timeout(timeout),
  });
  const content = await response.text();
  const data = content ? JSON.parse(content) : {};
  if (!response.ok || data.value?.error) {
    throw new Error(`${method} ${path} (${response.status}): ${data.value?.message ?? content}`);
  }
  return data.value;
}

async function waitFor(description, read, timeout) {
  let lastError;
  const deadline = Date.now() + timeout;
  while (Date.now() < deadline) {
    if (driverError || driver.exitCode !== null || driver.signalCode !== null) {
      throw driverError ?? new Error(`tauri-driver exited with status ${driver.exitCode ?? driver.signalCode}`);
    }
    try {
      const value = await read();
      if (value) return value;
    } catch (error) {
      lastError = error;
    }
    await pause(150);
  }
  throw new Error(`Timed out waiting for ${description}`, { cause: lastError });
}

try {
  // The downstream native driver may not receive /status before a session.
  // A response from the already bound proxy is sufficient before POST.
  await waitFor('tauri-driver', async () => {
    const response = await fetch(endpoint + '/status', { signal: AbortSignal.timeout(1500) });
    return response.status;
  }, 15_000);
  const created = await request('/session', 'POST', {
    capabilities: { alwaysMatch: { 'tauri:options': { application } } },
  }, 60_000);
  session = created.sessionId;
  assert.ok(session, 'WebDriver returned a session ID');
  const run = (script, command = 'sync', args = []) =>
    request(`/session/${session}/execute/${command}`, 'POST', { script, args });
  const call = (method, path, body) => run(`
    const [method, path, body, done] = arguments;
    window.aisai.http(method, path, body).then(done, (error) => done({ error: String(error) }));
  `, 'async', [method, path, body ?? null]);
  const status = await waitFor('the desktop toolbar and live sidecar', () => run(`
    const status = window.aisai?.getStatus();
    return status?.state === 'ready' && document.querySelector('[data-tour="open-folder"]')
      ? status : null;
  `), 30_000);
  assert.equal(status.mode, 'live');
  assert.equal(status.offline, true);
  assert.ok(status.version, 'the sidecar announced its version');

  const health = await call('GET', '/api/health');
  assert.equal(health.status, 200);
  assert.equal(health.body?.ok, true);
  assert.equal(health.body.version, status.version);
  assert.equal(health.body.workspace, workspace, 'sidecar used the isolated test workspace');
  assert.equal(health.body.offline, true);

  const registry = await call('GET', '/api/packages/search?q=flask');
  assert.equal(registry.status, 403);
  assert.equal(registry.body?.error?.code, 'offline');

  const unapproved = await call('POST', '/api/audits', { path: root });
  assert.equal(unapproved.status, 403);
  assert.equal(unapproved.body?.error?.code, 'forbidden');

  const update = await run(`
    const done = arguments[arguments.length - 1];
    let unsubscribe;
    unsubscribe = window.aisai.onUpdateStatus((status) => {
      if (status.state === 'idle' && status.message?.includes('offline')) {
        unsubscribe?.();
        done(status);
      }
    });
    window.aisai.checkForUpdates().catch((error) => done({ error: String(error) }));
  `, 'async');
  assert.equal(update.state, 'idle');
  assert.match(update.message, /offline/);
  console.log(`Packaged Tauri sidecar (${status.version}) enforced offline mode and folder approval.`);
} finally {
  try {
    if (session) await request(`/session/${session}`, 'DELETE');
  } finally {
    if (driver.pid && driver.exitCode === null && driver.signalCode === null) {
      const stopped = new Promise((done) => driver.once('exit', done));
      driver.kill();
      await Promise.race([stopped, pause(3000)]);
    }
    // The app may still be flushing its GPU shader cache as it exits, which
    // makes a single recursive remove race with ENOTEMPTY on Linux runners.
    await rm(root, { recursive: true, force: true, maxRetries: 10, retryDelay: 200 });
  }
}
