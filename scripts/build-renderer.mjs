// Bundles the web UI into web/dist, which the Go binary embeds. Everything is local: no CDN, no remote fonts.
import { build } from 'esbuild';
import { cp, mkdir, readdir, rm, writeFile } from 'node:fs/promises';
import { fileURLToPath } from 'node:url';
import path from 'node:path';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const src = path.join(root, 'src', 'renderer');
const out = path.join(root, 'web', 'dist');
const nm = path.join(root, 'node_modules');
const watch = process.argv.includes('--dev');

// Clear the old build but keep web/dist/.gitkeep: the Go embed needs the directory in a fresh checkout.
await mkdir(out, { recursive: true });
for (const name of await readdir(out)) {
  if (name !== '.gitkeep') await rm(path.join(out, name), { recursive: true, force: true });
}
await writeFile(path.join(out, '.gitkeep'), '', { flag: 'a' });

await build({
  entryPoints: [path.join(src, 'app.js'), path.join(src, 'styles.css')],
  outdir: out,
  bundle: true,
  format: 'iife',
  platform: 'browser',
  target: ['chrome120', 'safari17', 'firefox121'],
  minify: !watch,
  sourcemap: true,
  legalComments: 'linked',
  // pdf.js reads import.meta.url only on its Node code path.
  logOverride: { 'empty-import-meta': 'silent' },
  logLevel: 'warning',
});

const copies = [
  [path.join(src, 'index.html'), path.join(out, 'index.html')],
  // Legacy build: the modern one needs very recent engines (Map.prototype.getOrInsertComputed).
  [path.join(nm, 'pdfjs-dist', 'legacy', 'build', 'pdf.worker.min.mjs'), path.join(out, 'pdfjs', 'pdf.worker.min.mjs')],
  [path.join(nm, 'pdfjs-dist', 'cmaps'), path.join(out, 'pdfjs', 'cmaps')],
  [path.join(nm, 'pdfjs-dist', 'standard_fonts'), path.join(out, 'pdfjs', 'standard_fonts')],
  [path.join(nm, 'pdfjs-dist', 'wasm'), path.join(out, 'pdfjs', 'wasm')],
  [path.join(nm, 'katex', 'dist', 'katex.min.css'), path.join(out, 'katex', 'katex.min.css')],
  [path.join(nm, 'katex', 'dist', 'fonts'), path.join(out, 'katex', 'fonts')],
];
for (const [from, to] of copies) await cp(from, to, { recursive: true });

console.log(`web UI built -> ${path.relative(root, out)}`);
