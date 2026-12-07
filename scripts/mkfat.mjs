// Builds a universal (fat) Mach-O from thin 64-bit Mach-O files, like
// `lipo -create`. Slice bytes are copied verbatim, so the ad-hoc signature the
// Go linker puts in each slice stays valid. Written in Node because lipo is
// not available on Windows.
import { readFileSync, writeFileSync } from 'node:fs';

const FAT_MAGIC = 0xcafebabe;
const MH_MAGIC_64 = 0xfeedfacf;
const LC_CODE_SIGNATURE = 0x1d;
const ALIGN_POW = 14; // 16 KiB, what arm64 slices need
const CPU = { 0x01000007: 'x86_64', 0x0100000c: 'arm64' };
const alignUp = (n) => Math.ceil(n / 2 ** ALIGN_POW) * 2 ** ALIGN_POW;

export function parseThin(buf) {
  if (buf.readUInt32LE(0) !== MH_MAGIC_64) throw new Error('not a thin little-endian 64-bit Mach-O');
  const cpu = buf.readUInt32LE(4);
  const ncmds = buf.readUInt32LE(16);
  let p = 32;
  let signed = false;
  for (let i = 0; i < ncmds; i++) {
    const cmd = buf.readUInt32LE(p);
    if (cmd === LC_CODE_SIGNATURE) signed = true;
    p += buf.readUInt32LE(p + 4);
  }
  return { cpu, sub: buf.readUInt32LE(8), signed, name: CPU[cpu] ?? `0x${cpu.toString(16)}` };
}

export function createFat(thinPaths, outPath) {
  const slices = thinPaths.map((p) => {
    const data = readFileSync(p);
    return { data, ...parseThin(data) };
  });
  slices.sort((a, b) => a.cpu - b.cpu); // x86_64 first, as lipo does
  if (new Set(slices.map((s) => s.cpu)).size !== slices.length) throw new Error('duplicate architecture');

  let off = alignUp(8 + 20 * slices.length);
  const head = Buffer.alloc(off);
  head.writeUInt32BE(FAT_MAGIC, 0);
  head.writeUInt32BE(slices.length, 4);
  const parts = [head];
  slices.forEach((s, i) => {
    const e = 8 + 20 * i;
    head.writeUInt32BE(s.cpu, e);
    head.writeUInt32BE(s.sub, e + 4);
    head.writeUInt32BE(off, e + 8);
    head.writeUInt32BE(s.data.length, e + 12);
    head.writeUInt32BE(ALIGN_POW, e + 16);
    parts.push(s.data);
    const next = alignUp(off + s.data.length);
    parts.push(Buffer.alloc(next - off - s.data.length));
    off = next;
  });
  const out = Buffer.concat(parts);
  writeFileSync(outPath, out, { mode: 0o755 });
  verifyFat(outPath, slices);
}

// Reads the fat file back and checks every slice against its source bytes.
export function verifyFat(path, expected) {
  const b = readFileSync(path);
  if (b.readUInt32BE(0) !== FAT_MAGIC) throw new Error('bad fat magic');
  const n = b.readUInt32BE(4);
  if (expected && n !== expected.length) throw new Error(`got ${n} arches, want ${expected.length}`);
  for (let i = 0; i < n; i++) {
    const e = 8 + 20 * i;
    const [cpu, sub, off, size, al] = [0, 4, 8, 12, 16].map((d) => b.readUInt32BE(e + d));
    if (off % 2 ** al !== 0) throw new Error(`slice ${i} offset not aligned`);
    const slice = b.subarray(off, off + size);
    const info = parseThin(slice);
    if (info.cpu !== cpu || info.sub !== sub) throw new Error(`slice ${i} header mismatch`);
    if (expected && (!slice.equals(expected[i].data) || info.signed !== expected[i].signed)) {
      throw new Error(`slice ${i} differs from its input`);
    }
    console.log(`fat slice ${i}: ${info.name} sub=0x${sub.toString(16)} offset=${off} size=${size} align=2^${al} LC_CODE_SIGNATURE=${info.signed}`);
  }
}
