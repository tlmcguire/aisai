// Run inside Xvfb on Linux with the Tauri CLI and renderer dependencies installed.
import { spawn } from 'node:child_process';
import { mkdtemp, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { setTimeout as pause } from 'node:timers/promises';

const root = await mkdtemp(join(tmpdir(), 'aisai-tauri-dev-'));
const workspace = join(root, 'workspace');
const config = join(root, 'config.json');
await writeFile(config, JSON.stringify({ workspace, offline: true, disableLlm: true }));

const env = {
  ...process.env,
  AISAI_CONFIG: config,
  AISAI_WORKSPACE: workspace,
  AISAI_OFFLINE: '1',
  DISABLE_LLM: '1',
  XDG_CONFIG_HOME: join(root, 'config'),
  XDG_DATA_HOME: join(root, 'data'),
  XDG_CACHE_HOME: join(root, 'cache'),
};
delete env.AISAI_SERVER_BIN; // Require the binary built by make dev.
const dev = spawn('make', ['dev'], { env, detached: true, stdio: ['ignore', 'pipe', 'pipe'] });
let spawnError;
let sidecarReady = false;
const stopped = new Promise((done) => dev.once('close', done));
dev.once('error', (error) => { spawnError = error; });
for (const stream of [dev.stdout, dev.stderr]) {
  let tail = '';
  stream.setEncoding('utf8');
  stream.on('data', (chunk) => {
    process.stdout.write(chunk);
    const message = tail + chunk;
    sidecarReady ||= message.includes('AISAI development sidecar ready');
    tail = message.slice(-128);
  });
}

async function waitForStartup() {
  const deadline = Date.now() + 12 * 60_000;
  while (Date.now() < deadline) {
    if (spawnError || dev.exitCode !== null || dev.signalCode !== null) {
      throw spawnError ?? new Error(`make dev exited with status ${dev.exitCode ?? dev.signalCode}`);
    }
    if (sidecarReady) {
      const response = await fetch('http://localhost:5273/', { signal: AbortSignal.timeout(3000) });
      if (!response.ok || !(await response.text()).includes('/@vite/client')) {
        throw new Error('Vite did not serve the AISAI development renderer');
      }
      console.log('make dev started Vite, Tauri, and the Go sidecar.');
      return;
    }
    await pause(200);
  }
  throw new Error('Timed out waiting for the Tauri development sidecar handshake');
}

function signalGroup(signal) {
  if (!dev.pid) return;
  try {
    process.kill(-dev.pid, signal);
  } catch (error) {
    if (error.code === 'ESRCH') return;
    if (error.code === 'EPERM' && (dev.exitCode !== null || dev.signalCode !== null)) return;
    throw error;
  }
}

try {
  await waitForStartup();
} finally {
  try {
    signalGroup('SIGTERM');
    await Promise.race([stopped, pause(3000, undefined, { ref: false })]);
    signalGroup('SIGKILL');
  } finally {
    await rm(root, { recursive: true, force: true });
  }
}
