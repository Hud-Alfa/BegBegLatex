// Release packaging: cross-compiles the Go binary and builds the macOS .app zip
// and the Windows zip. Run `npm run build` first (the npm scripts do).
//   node scripts/package.mjs [mac|win|all] [--pkg ./cmd/begbeglatex] [--go-dir <dir>]
// Node (not Python) so the only prerequisites are Node + Go, both already
// required by the repo. The icon is pre-generated (scripts/macos/make-icon.py).
import { execFileSync, spawnSync } from 'node:child_process';
import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { deflateRawSync, crc32 } from 'node:zlib';
import { homedir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { createFat } from './mkfat.mjs';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const args = process.argv.slice(2);
const opt = (name, def) => {
  const i = args.indexOf(name);
  return i >= 0 ? args[i + 1] : def;
};
const target = args.find((a) => ['mac', 'win', 'all'].includes(a)) ?? 'all';
const goPkg = opt('--pkg', './cmd/begbeglatex');
const goDir = path.resolve(opt('--go-dir', root));
const rel = path.join(root, 'release');
const version = JSON.parse(readFileSync(path.join(root, 'package.json'), 'utf8')).version;

function findGo() {
  if (process.env.GO) return process.env.GO;
  const probe = spawnSync('go', ['version']);
  if (probe.status === 0) return 'go';
  const exe = process.platform === 'win32' ? 'go.exe' : 'go';
  const fallback = path.join(homedir(), 'sdk', 'go', 'bin', exe);
  if (existsSync(fallback)) return fallback;
  throw new Error('go not found: put it on PATH or set GO=<path to go binary>');
}
const GO = findGo();

function run(cmd, cmdArgs, cwd = root, env = {}) {
  execFileSync(cmd, cmdArgs, { cwd, stdio: 'inherit', env: { ...process.env, ...env } });
}

function goBuild(goos, goarch, out) {
  run(
    GO,
    ['build', '-trimpath', '-ldflags', `-s -w -X main.version=${version}`, '-o', out, goPkg],
    goDir,
    { CGO_ENABLED: '0', GOOS: goos, GOARCH: goarch },
  );
}

// --- minimal zip writer: Unix modes via external_attr, made-by = Unix (3) ---
function dosTime(d) {
  return {
    time: (d.getHours() << 11) | (d.getMinutes() << 5) | (d.getSeconds() >> 1),
    date: ((d.getFullYear() - 1980) << 9) | ((d.getMonth() + 1) << 5) | d.getDate(),
  };
}

function writeZip(file, entries) {
  const epoch = process.env.SOURCE_DATE_EPOCH;
  const { time, date } = dosTime(epoch ? new Date(Number(epoch) * 1000) : new Date());
  const parts = [];
  const central = [];
  let offset = 0;
  for (const e of entries) {
    const name = Buffer.from(e.name + (e.dir ? '/' : ''));
    const raw = e.dir ? Buffer.alloc(0) : e.data;
    const data = e.dir ? raw : deflateRawSync(raw, { level: 9 });
    const crc = e.dir ? 0 : crc32(raw);
    const method = e.dir ? 0 : 8;
    const lh = Buffer.alloc(30);
    lh.writeUInt32LE(0x04034b50, 0);
    lh.writeUInt16LE(20, 4);
    lh.writeUInt16LE(0, 6);
    lh.writeUInt16LE(method, 8);
    lh.writeUInt16LE(time, 10);
    lh.writeUInt16LE(date, 12);
    lh.writeUInt32LE(crc, 14);
    lh.writeUInt32LE(data.length, 18);
    lh.writeUInt32LE(raw.length, 22);
    lh.writeUInt16LE(name.length, 26);
    lh.writeUInt16LE(0, 28);
    parts.push(lh, name, data);

    const mode = e.dir ? 0o040755 : e.exec ? 0o100755 : 0o100644;
    const ch = Buffer.alloc(46);
    ch.writeUInt32LE(0x02014b50, 0);
    ch.writeUInt16LE((3 << 8) | 20, 4); // created by: Unix
    ch.writeUInt16LE(20, 6);
    ch.writeUInt16LE(0, 8);
    ch.writeUInt16LE(method, 10);
    ch.writeUInt16LE(time, 12);
    ch.writeUInt16LE(date, 14);
    ch.writeUInt32LE(crc, 16);
    ch.writeUInt32LE(data.length, 20);
    ch.writeUInt32LE(raw.length, 24);
    ch.writeUInt16LE(name.length, 28);
    ch.writeUInt32LE(((mode << 16) | (e.dir ? 0x10 : 0)) >>> 0, 38);
    ch.writeUInt32LE(offset, 42);
    central.push(ch, name);
    offset += lh.length + name.length + data.length;
  }
  const cd = Buffer.concat(central);
  const eocd = Buffer.alloc(22);
  eocd.writeUInt32LE(0x06054b50, 0);
  eocd.writeUInt16LE(entries.length, 8);
  eocd.writeUInt16LE(entries.length, 10);
  eocd.writeUInt32LE(cd.length, 12);
  eocd.writeUInt32LE(offset, 16);
  writeFileSync(file, Buffer.concat([...parts, cd, eocd]));
}

function readZipModes(file) {
  const b = readFileSync(file);
  const eocd = b.lastIndexOf(Buffer.from([0x50, 0x4b, 0x05, 0x06]));
  const n = b.readUInt16LE(eocd + 10);
  let p = b.readUInt32LE(eocd + 16);
  const out = [];
  for (let i = 0; i < n; i++) {
    if (b.readUInt32LE(p) !== 0x02014b50) throw new Error('bad central directory');
    const madeBy = b.readUInt16LE(p + 4) >> 8;
    const nameLen = b.readUInt16LE(p + 28);
    const extra = b.readUInt16LE(p + 30) + b.readUInt16LE(p + 32);
    const attr = b.readUInt32LE(p + 38);
    const name = b.toString('utf8', p + 46, p + 46 + nameLen);
    out.push({ name, system: madeBy, mode: (attr >>> 16) & 0o177777 });
    p += 46 + nameLen + extra;
  }
  return out;
}

function showModes(file) {
  console.log(`${path.basename(file)}:`);
  for (const e of readZipModes(file)) {
    console.log(`  ${e.mode.toString(8).padStart(6, '0')} sys=${e.system} ${e.name}`);
  }
}

function checkIcns(file) {
  const b = readFileSync(file);
  if (b.toString('latin1', 0, 4) !== 'icns') throw new Error('icns: bad magic');
  if (b.readUInt32BE(4) !== b.length) throw new Error('icns: total length mismatch');
  const types = [];
  for (let p = 8; p < b.length; ) {
    const len = b.readUInt32BE(p + 4);
    if (len < 8 || p + len > b.length) throw new Error('icns: bad chunk length');
    if (b.toString('latin1', p + 8, p + 12) !== '\x89PNG') throw new Error('icns: chunk is not PNG');
    types.push(b.toString('latin1', p, p + 4));
    p += len;
  }
  console.log(`icns ok: ${types.join(' ')}`);
}

function validatePlist(file) {
  const r = spawnSync('python', ['-I', '-c', 'import plistlib,sys;d=plistlib.load(open(sys.argv[1],"rb"));print("plist ok:",d["CFBundleIdentifier"],d["CFBundleShortVersionString"])', file], { encoding: 'utf8' });
  if (r.status !== 0) {
    if (r.error) console.warn('plist not validated (python missing)');
    else throw new Error(`Info.plist invalid: ${r.stderr}`);
  } else process.stdout.write(r.stdout);
}

function packageMac() {
  const tmp = path.join(rel, '.build');
  const arm = path.join(tmp, 'begbeglatex-darwin-arm64');
  const amd = path.join(tmp, 'begbeglatex-darwin-amd64');
  const fat = path.join(tmp, 'BegBegLatex');
  mkdirSync(tmp, { recursive: true });
  goBuild('darwin', 'arm64', arm);
  goBuild('darwin', 'amd64', amd);
  createFat([amd, arm], fat);

  if (!/^\d+(\.\d+){0,2}$/.test(version)) throw new Error(`version "${version}" is not numeric dotted; macOS needs that`);
  const plistPath = path.join(tmp, 'Info.plist');
  writeFileSync(plistPath, readFileSync(path.join(root, 'scripts/macos/Info.plist.tmpl'), 'utf8').replaceAll('@VERSION@', version));
  validatePlist(plistPath);
  const icon = path.join(root, 'scripts/macos/AppIcon.icns');
  checkIcns(icon);

  const app = 'BegBegLatex.app';
  const entries = [
    { name: app, dir: true },
    { name: `${app}/Contents`, dir: true },
    { name: `${app}/Contents/Info.plist`, data: readFileSync(plistPath) },
    { name: `${app}/Contents/MacOS`, dir: true },
    { name: `${app}/Contents/MacOS/BegBegLatex`, data: readFileSync(fat), exec: true },
    { name: `${app}/Contents/Resources`, dir: true },
    { name: `${app}/Contents/Resources/AppIcon.icns`, data: readFileSync(icon) },
  ];
  const zip = path.join(rel, 'BegBegLatex-mac.zip');
  writeZip(zip, entries);
  showModes(zip);
  rmSync(tmp, { recursive: true, force: true });
  return zip;
}

function packageWin() {
  const tmp = path.join(rel, '.build-win');
  mkdirSync(tmp, { recursive: true });
  const exe = path.join(tmp, 'BegBegLatex.exe');
  goBuild('windows', 'amd64', exe);
  const zip = path.join(rel, 'BegBegLatex-windows.zip');
  writeZip(zip, [{ name: 'BegBegLatex.exe', data: readFileSync(exe), exec: true }]);
  showModes(zip);
  rmSync(tmp, { recursive: true, force: true });
  return zip;
}

mkdirSync(rel, { recursive: true });
const made = [];
if (target === 'mac' || target === 'all') made.push(packageMac());
if (target === 'win' || target === 'all') made.push(packageWin());
for (const z of made) console.log(`${path.relative(root, z)}  ${(readFileSync(z).length / 1048576).toFixed(2)} MiB`);
