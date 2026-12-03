import { readFileSync, writeFileSync } from 'node:fs';

const [output, ...flags] = process.argv.slice(2);
if (!output || flags.some((flag) => flag !== '--updater-only')) {
  throw new Error('Usage: node scripts/configure-tauri-release.mjs <config-path> [--updater-only]');
}
// The updater key is what proves an update is genuine. The platform
// certificates (Apple, Windows) only decide whether the operating system
// warns about the installer, so --updater-only builds payloads signed with the
// updater key and leaves the platform signing out.
const updaterOnly = flags.includes('--updater-only');

const required = ['AISAI_TAURI_UPDATE_PUBLIC_KEY', 'TAURI_SIGNING_PRIVATE_KEY', 'AISAI_UPDATE_FEED_URL'];
if (!updaterOnly && process.platform === 'darwin') {
  required.push('APPLE_CERTIFICATE', 'APPLE_CERTIFICATE_PASSWORD', 'APPLE_SIGNING_IDENTITY',
    'APPLE_ID', 'APPLE_PASSWORD', 'APPLE_TEAM_ID');
}
if (!updaterOnly && process.platform === 'win32') required.push('AISAI_WINDOWS_CERT_THUMBPRINT');
const missing = required.filter((key) => !process.env[key]?.trim());
if (missing.length) throw new Error(`Signed Tauri packaging requires ${missing.join(', ')}`);

const feed = URL.parse(process.env.AISAI_UPDATE_FEED_URL);
if (!feed || feed.protocol !== 'https:' || feed.username || feed.password || feed.hash) {
  throw new Error('AISAI_UPDATE_FEED_URL must be an HTTPS URL without credentials or a fragment');
}

const config = JSON.parse(readFileSync(new URL('../src-tauri/tauri.bundle.json', import.meta.url), 'utf8'));
config.bundle.createUpdaterArtifacts = true;
if (!updaterOnly && process.platform === 'win32') {
  const certificateThumbprint = process.env.AISAI_WINDOWS_CERT_THUMBPRINT.trim();
  if (!/^[0-9a-f]{40}$/i.test(certificateThumbprint)) throw new Error('The Windows certificate thumbprint must contain 40 hex characters');
  config.bundle.windows = {
    certificateThumbprint,
    digestAlgorithm: 'sha256',
    timestampUrl: 'http://timestamp.digicert.com',
    tsp: true,
  };
}
config.plugins = { updater: { pubkey: process.env.AISAI_TAURI_UPDATE_PUBLIC_KEY.trim() } };
writeFileSync(output, JSON.stringify(config), { mode: 0o600 });
const { version } = JSON.parse(readFileSync(new URL('../src-tauri/tauri.conf.json', import.meta.url), 'utf8'));
if (typeof version !== 'string' || !/^\d+\.\d+\.\d+(?:-[\dA-Za-z.-]+)?$/.test(version)) {
  throw new Error('The Tauri release configuration must declare a version');
}
console.log(version);
