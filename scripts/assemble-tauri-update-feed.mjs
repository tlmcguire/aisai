import { copyFileSync, mkdirSync, readFileSync, readdirSync, statSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const [artifacts, assetBase, buildID, stage] = process.argv.slice(2);
if (!artifacts || !assetBase || !stage || !/^\d+-\d+$/.test(buildID ?? '')) {
  throw new Error('Usage: node scripts/assemble-tauri-update-feed.mjs <artifacts-directory> <https-asset-base> <run-id-attempt> <staging-directory>');
}

const base = URL.parse(assetBase);
if (!base || base.protocol !== 'https:' || base.username || base.password || base.search || base.hash) {
  throw new Error('The asset base must be an HTTPS directory URL without credentials, a query, or a fragment');
}
if (!base.pathname.endsWith('/')) base.pathname += '/';

const targets = [
  ['darwin-aarch64', 'tauri-macOS-ARM64', '.app.tar.gz'],
  ['darwin-x86_64', 'tauri-macOS-X64', '.app.tar.gz'],
  ['linux-aarch64-appimage', 'tauri-Linux-ARM64', '.AppImage'],
  ['linux-x86_64-appimage', 'tauri-Linux-X64', '.AppImage'],
  ['windows-x86_64-msi', 'tauri-Windows-X64', '.msi'],
  ['windows-x86_64-nsis', 'tauri-Windows-X64', '-setup.exe'],
];

const { version } = JSON.parse(readFileSync(new URL('../src-tauri/tauri.conf.json', import.meta.url), 'utf8'));
const platforms = {};
const packages = [];
for (const [target, name, suffix] of targets) {
  const entries = readdirSync(join(artifacts, name), { recursive: true, withFileTypes: true });
  const matches = entries.filter((entry) => entry.isFile() && entry.name.endsWith(suffix));
  if (matches.length !== 1) throw new Error(`Expected one ${suffix} package for ${target}, found ${matches.length}`);

  const { name: filename, parentPath } = matches[0];
  if (!/^[\w.-]+$/.test(filename)) throw new Error(`Unexpected update package filename for ${target}`);
  const packagePath = join(parentPath, filename);
  if (statSync(packagePath).size === 0) throw new Error(`Empty update package for ${target}`);
  const signature = readFileSync(`${packagePath}.sig`, 'utf8').trim();
  if (!/^[A-Za-z0-9+/]+={0,2}$/.test(signature)) throw new Error(`Invalid updater signature encoding for ${target}`);
  const assetName = `AISAI-${version}-${buildID}-${target}${suffix}`;
  platforms[target] = { signature, url: new URL(assetName, base).href };
  packages.push({ assetName, packagePath });
}

const payloads = join(stage, 'payloads');
mkdirSync(payloads, { recursive: true });
for (const { assetName, packagePath } of packages) {
  copyFileSync(packagePath, join(payloads, assetName));
}
writeFileSync(join(stage, 'latest.json'), `${JSON.stringify({ version, platforms }, null, 2)}\n`);
