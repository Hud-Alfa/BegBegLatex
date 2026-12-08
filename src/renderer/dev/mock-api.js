// In-memory implementation of the API client (api/client.js) for UI tests. Enabled with ?mock=1.

const TEMPLATES = {
  blank: '\\documentclass{article}\n\\begin{document}\n\n\\end{document}\n',
  article: '\\documentclass{article}\n\\title{Untitled}\n\\author{}\n\\begin{document}\n\\maketitle\n\\section{Introduction}\n\n\\end{document}\n',
};

const SAMPLE = {
  'main.tex': `\\documentclass{article}
\\usepackage{amsmath}
\\usepackage{graphicx}
\\title{Sample Article}
\\author{Jane Doe}
\\begin{document}
\\maketitle

\\section{Introduction}
\\label{sec:intro}
This is a \\textbf{sample} document with \\emph{emphasis} and inline math $e^{i\\pi} + 1 = 0$.
See Section~\\ref{sec:method} and \\cite{knuth84}.

\\begin{itemize}
  \\item First point
  \\item Second point
\\end{itemize}

\\input{sections/method}

\\begin{figure}[h]
  \\centering
  \\includegraphics[width=0.5\\linewidth]{images/plot.png}
  \\caption{A plot.}
  \\label{fig:plot}
\\end{figure}

\\bibliographystyle{plain}
\\bibliography{refs}
\\end{document}
`,
  'sections/method.tex': `\\section{Method}
\\label{sec:method}
We solve
\\begin{equation}
  \\int_0^1 x^2 \\, dx = \\frac{1}{3}
  \\label{eq:int}
\\end{equation}
as shown in Equation~\\eqref{eq:int}.

\\subsection{Details}
More text here.
`,
  'refs.bib': `@article{knuth84,
  author = {Donald E. Knuth},
  title = {Literate Programming},
  journal = {The Computer Journal},
  year = {1984}
}
@book{lamport94,
  author = {Leslie Lamport},
  title = {LaTeX: A Document Preparation System},
  year = {1994}
}
`,
};

// 1x1 green PNG.
const PNG = Uint8Array.from(atob('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk2L+/HgAFOgJ/7Y5h4wAAAABJRU5ErkJggg=='), (c) => c.charCodeAt(0));

function buildPdf(lines) {
  const esc = (s) => s.replace(/[\\()]/g, (m) => `\\${m}`);
  const stream = ['BT', '/F1 12 Tf', '72 760 Td', '16 TL', ...lines.map((l) => `(${esc(l)}) '`), 'ET'].join('\n');
  const objs = [
    '<< /Type /Catalog /Pages 2 0 R >>',
    '<< /Type /Pages /Kids [3 0 R] /Count 1 >>',
    '<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>',
    `<< /Length ${stream.length} >>\nstream\n${stream}\nendstream`,
    '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>',
  ];
  let out = '%PDF-1.4\n';
  const offsets = [];
  objs.forEach((o, i) => { offsets.push(out.length); out += `${i + 1} 0 obj\n${o}\nendobj\n`; });
  const xref = out.length;
  out += `xref\n0 ${objs.length + 1}\n0000000000 65535 f \n`;
  for (const off of offsets) out += `${String(off).padStart(10, '0')} 00000 n \n`;
  out += `trailer\n<< /Size ${objs.length + 1} /Root 1 0 R >>\nstartxref\n${xref}\n%%EOF\n`;
  return new TextEncoder().encode(out);
}

const now = () => new Date().toISOString();

// opts.latency: per-call delay; opts.compileMs: fast pass duration (full pass is ~2.5x).
export function createMockApi({ latency = 60, compileMs = 350, engineInstalled = false } = {}) {
  const delay = (ms = latency) => new Promise((r) => setTimeout(r, ms));
  const projects = new Map();
  let seq = 0;
  let buildSeq = 0;
  const listeners = new Set();
  let prefs = {
    theme: 'light', fontSize: 14, keymap: 'default', wrap: true, autoCompile: true,
    compileDelayMs: 800, fullPassIdleMs: 3000, compileTimeoutSec: 0, spellcheck: false, pdfDarkMode: false,
  };
  let engine = engineInstalled ? 'ready' : 'missing';
  let engineInstall = null;
  const lastCompile = new Map();
  const emit = (ev) => {
    if (ev.type === 'compile') lastCompile.set(ev.projectId, ev);
    for (const fn of [...listeners]) fn(ev);
  };

  function addProject(name, files) {
    const id = `p${++seq}`;
    const p = {
      id, name, path: `/Users/mock/Documents/BegBegLatex/${id}`, updatedAt: now(),
      settings: { mainFile: 'main.tex', engine: 'auto', compiler: 'pdflatex', stopOnFirstError: false, shellEscape: false, draft: false, focusMode: false },
      files: new Map(Object.entries(files)),
      dirs: new Set(),
      history: [],
      comments: [],
      git: { init: false, commits: [], remote: '' },
      build: { pdf: null, buildId: null, log: null, running: false, dirty: false, pendingFull: false, debounce: null, idle: null },
    };
    for (const k of p.files.keys()) {
      const parts = k.split('/');
      for (let i = 1; i < parts.length; i++) p.dirs.add(parts.slice(0, i).join('/'));
    }
    projects.set(id, p);
    return p;
  }

  const sample = addProject('Sample article', SAMPLE);
  sample.files.set('images/plot.png', PNG);
  sample.dirs.add('images');
  addProject('Thesis draft', { 'main.tex': TEMPLATES.article });

  const need = (id) => {
    const p = projects.get(id);
    if (!p) throw { code: 'ENOENT', message: 'Project not found', status: 404 };
    return p;
  };
  const checkPath = (path) => {
    if (!path || path.startsWith('/') || path.split('/').includes('..') || path.split('/')[0] === '.begbeg') {
      throw { code: 'EINVAL', message: `Invalid path: ${path}`, status: 400 };
    }
  };
  const addParents = (p, path) => {
    const parts = path.split('/');
    for (let i = 1; i < parts.length; i++) p.dirs.add(parts.slice(0, i).join('/'));
  };
  const touch = (p) => { p.updatedAt = now(); };
  const summary = (p) => ({ id: p.id, name: p.name, path: p.path, updatedAt: p.updatedAt, mainFile: p.settings.mainFile });
  const wrap = (fn) => async (...args) => {
    await delay();
    try { return await fn(...args); } catch (e) { throw e && e.code ? e : { code: 'EUNKNOWN', message: String(e) }; }
  };

  // ---- continuous compile scheduler, same rules as the server: debounce, coalesce, fast then full ----

  function installEngine() {
    engineInstall ||= (async () => {
      engine = 'downloading';
      for (let i = 0; i <= 10; i++) {
        emit({ type: 'engine', state: 'downloading', progress: i / 10, message: 'Downloading Tectonic' });
        await delay(120);
      }
      emit({ type: 'engine', state: 'verifying', message: 'Verifying download' });
      await delay(200);
      engine = 'ready';
      emit({ type: 'engine', state: 'ready', message: 'Tectonic is ready' });
    })();
    return engineInstall;
  }

  function schedule(p, { full = false, immediate = false } = {}) {
    const b = p.build;
    clearTimeout(b.idle);
    if (b.running) { b.dirty = true; b.pendingFull ||= full; return; }
    clearTimeout(b.debounce);
    emit({ type: 'compile', projectId: p.id, state: 'queued', phase: full ? 'full' : 'fast' });
    b.debounce = setTimeout(() => runCompile(p, full), immediate ? 0 : prefs.compileDelayMs);
  }

  async function runCompile(p, full) {
    const b = p.build;
    if (engine !== 'ready') await installEngine();
    b.running = true;
    const phase = full ? 'full' : 'fast';
    emit({ type: 'compile', projectId: p.id, state: 'running', phase });
    const started = Date.now();
    await delay(full ? Math.round(compileMs * 2.5) : compileMs);
    const main = p.files.get(p.settings.mainFile);
    const entries = [];
    let fatal = null;
    if (typeof main !== 'string') fatal = `I can't find file \`${p.settings.mainFile}'.`;
    else if (!main.includes('\\end{document}')) fatal = 'Emergency stop: \\end{document} is missing.';
    if (typeof main === 'string') {
      main.split('\n').forEach((l, i) => {
        if (l.includes('\\undefinedcommand')) entries.push({ level: 'error', file: p.settings.mainFile, line: i + 1, message: 'Undefined control sequence.' });
      });
      if (main.includes('\\cite{knuth84}') && !full) entries.push({ level: 'warning', file: p.settings.mainFile, line: 12, message: 'Citation `knuth84\' on page 1 undefined on input line 12.' });
      if (p.files.has('sections/method.tex')) entries.push({ level: 'badbox', file: 'sections/method.tex', line: 9, message: 'Overfull \\hbox (1.2pt too wide) in paragraph at lines 9--10' });
    }
    if (fatal) entries.unshift({ level: 'error', file: p.settings.mainFile, line: 1, message: fatal });
    const durationMs = Date.now() - started;
    const counts = {
      errors: entries.filter((e) => e.level === 'error').length,
      warnings: entries.filter((e) => e.level === 'warning' || e.level === 'badbox').length,
      infos: entries.filter((e) => e.level === 'info').length,
    };
    b.log = {
      raw: `This is Tectonic (mock), ${phase} pass\n(./${p.settings.mainFile}\n${entries.map((e) => `${e.file}:${e.line}: ${e.message}`).join('\n')}\n)\n${fatal ? 'No pages of output.' : 'Output written on main.pdf (1 page).'}`,
      entries,
    };
    b.running = false;
    if (fatal) {
      emit({ type: 'compile', projectId: p.id, state: 'error', phase, buildId: b.buildId, lastGoodBuildId: b.pdf ? b.buildId : undefined, durationMs, counts });
    } else {
      const title = /\\title\{([^}]*)\}/.exec(main)?.[1] || p.name;
      const body = main.split('\n').filter((l) => l.trim() && !l.trim().startsWith('\\')).slice(0, 30);
      buildSeq += 1;
      b.buildId = `b${buildSeq}`;
      b.pdf = buildPdf([title, `Build ${b.buildId} (${phase} pass)`, 'Mock PDF rendered by the development API.', '', ...body]);
      emit({ type: 'compile', projectId: p.id, state: 'done', phase, buildId: b.buildId, durationMs, counts });
    }
    if (b.dirty) {
      const nextFull = b.pendingFull;
      b.dirty = false;
      b.pendingFull = false;
      schedule(p, { full: nextFull, immediate: true });
    } else if (!full) {
      b.idle = setTimeout(() => schedule(p, { full: true, immediate: true }), prefs.fullPassIdleMs);
    }
  }

  return {
    kind: 'mock',
    app: {
      info: wrap(() => ({
        version: '0.0.0-mock', os: 'darwin', arch: 'arm64',
        engines: { tectonic: { installed: engine === 'ready', version: engine === 'ready' ? '0.17.0' : '' }, latexmk: { found: true, path: '/Library/TeX/texbin/latexmk' } },
        git: true,
      })),
      getPrefs: wrap(() => ({ ...prefs })),
      setPrefs: wrap((next) => { prefs = { ...prefs, ...next }; return { ...prefs }; }),
      quit: wrap(() => null),
    },
    projects: {
      list: wrap(() => [...projects.values()].map(summary)),
      create: wrap(({ name, template }) => summary(addProject(name, { 'main.tex': TEMPLATES[template] || TEMPLATES.article }))),
      rename: wrap((id, name) => { const p = need(id); p.name = name; touch(p); return summary(p); }),
      duplicate: wrap((id) => summary(addProject(`${need(id).name} (copy)`, Object.fromEntries(need(id).files)))),
      remove: wrap((id) => { need(id); projects.delete(id); return null; }),
      openFolder: wrap((path) => {
        if (!/^(\/|[A-Za-z]:[\\/]|~\/)/.test(path || '')) throw { code: 'EINVAL', message: 'Enter an absolute folder path.', status: 400 };
        const name = path.replace(/[\\/]+$/, '').split(/[\\/]/).pop() || 'Folder';
        const p = addProject(name, { 'main.tex': TEMPLATES.article });
        p.path = path;
        return summary(p);
      }),
      importZip: wrap((file) => summary(addProject((file?.name || 'Imported').replace(/\.zip$/i, ''), { 'main.tex': TEMPLATES.article }))),
      exportZip: wrap(() => null),
      watch: wrap((id) => { need(id).watched = true; return null; }),
      unwatch: wrap((id) => { need(id).watched = false; return null; }),
      getSettings: wrap((id) => ({ ...need(id).settings })),
      setSettings: wrap((id, next) => { const p = need(id); p.settings = { ...p.settings, ...next }; return { ...p.settings }; }),
    },
    files: {
      tree: wrap((id) => {
        const p = need(id);
        const out = [...p.dirs].map((d) => ({ path: d, type: 'dir', size: 0, mtime: p.updatedAt }));
        for (const [k, v] of p.files) out.push({ path: k, type: 'file', size: v.length, mtime: p.updatedAt });
        return out;
      }),
      read: wrap((id, path) => {
        const p = need(id);
        checkPath(path);
        if (!p.files.has(path)) throw { code: 'ENOENT', message: `No such file: ${path}`, status: 404 };
        const v = p.files.get(path);
        if (typeof v === 'string') return { encoding: 'utf8', text: v };
        const ext = path.split('.').pop().toLowerCase();
        return { encoding: 'binary', data: v, mime: ext === 'pdf' ? 'application/pdf' : `image/${ext === 'jpg' ? 'jpeg' : ext}` };
      }),
      write: wrap((id, path, text) => {
        const p = need(id);
        checkPath(path);
        p.files.set(path, text);
        addParents(p, path);
        touch(p);
        if (prefs.autoCompile) schedule(p);
        return null;
      }),
      create: wrap((id, path, text = '') => {
        const p = need(id);
        checkPath(path);
        p.files.set(path, text);
        addParents(p, path);
        touch(p);
        return null;
      }),
      mkdir: wrap((id, path) => { const p = need(id); checkPath(path); p.dirs.add(path); addParents(p, path); return null; }),
      rename: wrap((id, from, to) => {
        const p = need(id); checkPath(from); checkPath(to);
        if (p.files.has(to) || p.dirs.has(to)) throw { code: 'EEXIST', message: `${to} already exists`, status: 409 };
        if (p.files.has(from)) { p.files.set(to, p.files.get(from)); p.files.delete(from); } else if (p.dirs.has(from)) {
          for (const d of [...p.dirs]) if (d === from || d.startsWith(`${from}/`)) { p.dirs.delete(d); p.dirs.add(to + d.slice(from.length)); }
          for (const [k, v] of [...p.files]) if (k.startsWith(`${from}/`)) { p.files.delete(k); p.files.set(to + k.slice(from.length), v); }
        } else throw { code: 'ENOENT', message: `No such file: ${from}`, status: 404 };
        addParents(p, to);
        return null;
      }),
      remove: wrap((id, path) => {
        const p = need(id); checkPath(path);
        p.files.delete(path);
        for (const d of [...p.dirs]) if (d === path || d.startsWith(`${path}/`)) p.dirs.delete(d);
        for (const k of [...p.files.keys()]) if (k.startsWith(`${path}/`)) p.files.delete(k);
        return null;
      }),
      upload: wrap(async (id, dir, files) => {
        const p = need(id);
        const out = [];
        for (const f of files) {
          const path = dir ? `${dir}/${f.name}` : f.name;
          checkPath(path);
          p.files.set(path, new Uint8Array(await f.arrayBuffer()));
          addParents(p, path);
          out.push({ path });
        }
        return out;
      }),
    },
    compile: {
      run: wrap((id, { full = false } = {}) => { schedule(need(id), { full, immediate: true }); return null; }),
      stop: wrap(() => null),
      pdf: wrap((id) => {
        const b = need(id).build;
        if (!b.pdf) return null;
        const bytes = b.pdf.slice();
        bytes.buildId = b.buildId;
        return bytes;
      }),
      status: wrap((id) => {
        const b = need(id).build;
        const { state = 'idle', phase = null, durationMs = null, counts = null } = lastCompile.get(id) || {};
        return { state, phase, buildId: b.buildId, lastGoodBuildId: b.pdf ? b.buildId : undefined, durationMs, counts };
      }),
      log: wrap((id) => need(id).build.log),
    },
    synctex: {
      forward: wrap((id, file, line) => ({ page: 1, x: 72, y: Math.min(700, 40 + line * 16), w: 300, h: 14 })),
      inverse: wrap((id) => ({ file: need(id).settings.mainFile, line: 9 })),
    },
    history: {
      list: wrap((id) => need(id).history.map(({ files, ...e }) => e).reverse()),
      snapshot: wrap((id, label) => {
        const p = need(id);
        const files = {};
        for (const [k, v] of p.files) if (typeof v === 'string') files[k] = v;
        const e = { id: `s${p.history.length + 1}`, label: label || '', createdAt: now(), auto: !label, files };
        p.history.push(e);
        const { files: _f, ...pub } = e;
        return pub;
      }),
      files: wrap((id, snapId) => ({ ...(need(id).history.find((x) => x.id === snapId)?.files || {}) })),
      restore: wrap((id, snapId) => {
        const p = need(id);
        const s = p.history.find((x) => x.id === snapId);
        if (!s) throw { code: 'ENOENT', message: 'Snapshot not found', status: 404 };
        for (const [k, v] of Object.entries(s.files)) p.files.set(k, v);
        emit({ type: 'fs', projectId: id, paths: Object.keys(s.files) });
        return null;
      }),
    },
    comments: {
      list: wrap((id) => structuredClone(need(id).comments)),
      save: wrap((id, list) => { need(id).comments = structuredClone(list); return null; }),
    },
    git: {
      status: wrap((id) => {
        const g = need(id).git;
        if (!g.init) return { isRepo: false };
        return { isRepo: true, branch: 'main', remote: g.remote, files: [{ path: 'main.tex', status: 'M' }] };
      }),
      init: wrap((id) => { need(id).git.init = true; return { output: 'Initialized empty Git repository' }; }),
      commit: wrap((id, message) => {
        const g = need(id).git;
        if (!g.init) throw { code: 'ENOREPO', message: 'Not a git repository', status: 409 };
        g.commits.unshift({ hash: Math.random().toString(16).slice(2, 9).padEnd(7, '0'), message, author: 'You', date: now() });
        return { output: `[main] ${message}` };
      }),
      log: wrap((id) => need(id).git.commits),
      setRemote: wrap((id, url) => { need(id).git.remote = url; return { output: '' }; }),
      push: wrap((id) => { if (!need(id).git.remote) throw { code: 'ENOREMOTE', message: 'No remote configured', status: 409 }; return { output: 'Everything up-to-date' }; }),
      pull: wrap((id) => { if (!need(id).git.remote) throw { code: 'ENOREMOTE', message: 'No remote configured', status: 409 }; return { output: 'Already up to date.' }; }),
    },
    events: {
      on(fn) { listeners.add(fn); return () => listeners.delete(fn); },
      onConnection(fn) { setTimeout(() => fn(true), 0); return () => {}; },
      onHello(fn) { setTimeout(() => fn('mock-client'), 0); return () => {}; },
    },
  };
}
