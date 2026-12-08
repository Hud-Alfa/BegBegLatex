import { h, icon, iconButton, button, clear, debounce, errorMessage, randomId } from './ui/dom.js';
import { openMenu, confirmDialog, promptDialog, stateView, toast, toastError, actionToast, closeMenus } from './ui/overlay.js';
import { EditorController } from './editor/editor.js';
import { FileTree } from './panels/file-tree.js';
import { PdfViewer } from './panels/pdf-viewer.js';
import { LogsPanel } from './panels/logs.js';
import { OutlinePanel } from './panels/outline.js';
import { ReviewPanel } from './panels/review.js';
import { HistoryPanel } from './panels/history.js';
import { GitPanel } from './panels/git.js';
import { CompileControls, popover, compilePopoverContent, closePopover, engineBanner, noticeBanner } from './panels/compile-ui.js';
import {
  wordCountDialog, SymbolPalette, figureDialog, tableDialog, citeDialog, settingsDialog, shortcutsDialog,
} from './panels/dialogs.js';
import { buildOutline, extractLabels, parseBib, wordCount, symbolInsertion } from './lib/latex.js';
import { reanchor } from './lib/ranges.js';
import { isChange } from './lib/track.js';
import { isTextPath, joinPath, baseName, dirName } from './lib/paths.js';
import { initialCompileState, reduceCompile, errorCount, compileNotice } from './lib/compile-status.js';
import { createAutosave, reloadIfClean } from './lib/autosave.js';
import { lastGoodOf, fetchLastGoodPdf } from './lib/build-sync.js';
import { createRewatcher } from './lib/watch-sync.js';
import { newComment, sanitizeReview, sanitizeReport, sanitizeNotice } from './lib/review-items.js';
import { downloadBlob } from './api/client.js';

const INDEX_EXT = /\.(tex|bib|sty|cls)$/i;
const IMAGE_EXT = /\.(png|jpe?g|gif|svg|webp|bmp)$/i;
// Browsers refuse keepalive requests once their bodies in flight exceed 64 KB in total.
const KEEPALIVE_BUDGET = 60 * 1024;

const validFileName = (v) => (/[\\:*?"<>|]/.test(v) || v.split('/').some((s) => s === '..' || s === '.' || s === '') || v.split('/')[0] === '.begbeg'
  ? 'Use a relative name without \\ : * ? " < > | or .. segments.' : null);

export class Workspace {
  constructor({ api, app, projectId, prefs, info, platform, onExit, onPrefs, onQuit }) {
    this.api = api;
    this.app = app;
    this.id = projectId;
    this.prefs = prefs;
    this.info = info || {};
    this.isMac = platform === 'darwin';
    this.mod = this.isMac ? 'Cmd' : 'Ctrl';
    this.onExit = onExit;
    this.onPrefs = onPrefs;
    this.onQuit = onQuit;

    this.project = null;
    this.settings = null;
    this.entries = [];
    this.texts = {};
    this.tabs = [];
    this.active = null;
    this.binaryView = null;
    this.saver = createAutosave({
      write: (path, text, opts) => this.api.files.write(this.id, path, text, opts),
      getText: (path) => this.editor?.textOf(path) ?? null,
      onChange: () => this.renderSaveState(),
      onError: (path, e, attempt) => { if (attempt === 1) toastError(`Could not save ${path}. Retrying`, e); },
    });
    // Set while the editor applies a disk version, so that change is not saved back.
    this.applyingExternal = false;
    this.runStart = null;
    this.ticker = null;
    this.resyncRun = null;
    this.review = [];
    this.tracking = localStorage.getItem(`track.${projectId}`) === '1';
    this.cs = initialCompileState();
    this.logResult = null;
    this.shownBuildId = null;
    this.changedSinceCompile = false;
    this.index = { labels: [], bib: [], files: [] };
    this.layout = {
      tree: localStorage.getItem('layout.tree') !== '0',
      view: localStorage.getItem('layout.view') || 'split',
      side: null,
      logs: false,
      visual: localStorage.getItem('layout.visual') === '1',
      palette: false,
    };
    this.disposers = [];

    this.reindex = debounce(() => this.buildIndex(), 400);
    this.saveReview = debounce(() => this.persistReview(), 800);
    this.onFsChange = debounce(() => this.reloadFromDisk(), 300);
  }

  // ---------- lifecycle ----------

  async mount(root) {
    this.root = root;
    clear(root).append(h('div', { class: 'workspace-loading' }, stateView('loading', 'Opening project')));
    try {
      const [list, settings, entries, comments] = await Promise.all([
        this.api.projects.list(),
        this.api.projects.getSettings(this.id),
        this.api.files.tree(this.id),
        this.api.comments.list(this.id).catch(() => []),
      ]);
      this.project = list.find((p) => p.id === this.id) || { id: this.id, name: 'Project' };
      this.settings = settings || { mainFile: 'main.tex' };
      this.entries = entries || [];
      this.review = sanitizeReview(comments);
    } catch (e) {
      clear(root).append(h('div', { class: 'workspace-loading' }, stateView('error', `Could not open the project: ${errorMessage(e)}`,
        h('div', { class: 'form-actions' }, button('Back to projects', () => this.onExit()), button('Retry', () => this.mount(root), { variant: 'primary' })))));
      return;
    }
    this.build();
    clear(root).append(this.el);
    this.applyLayout();
    this.tree.setEntries(this.entries, { mainFile: this.settings.mainFile });
    const offEvents = this.api.events.on((ev) => this.onServerEvent(ev));
    this.disposers.push(offEvents);
    const watch = () => this.api.projects.watch(this.id).catch(() => {});
    if (this.api.events.onHello) this.disposers.push(this.api.events.onHello(createRewatcher({ watch, reload: () => this.onFsChange() })));
    else watch();
    this.disposers.push(() => { this.api.projects.unwatch(this.id).catch(() => {}); });
    const offKey = (e) => this.onKey(e);
    window.addEventListener('keydown', offKey);
    this.disposers.push(() => window.removeEventListener('keydown', offKey));
    // Fires on the first connect and every reconnect: events missed while offline are caught up.
    this.disposers.push(this.api.events.onConnection((up) => { if (up) this.resync(); }));
    this.resync();
    await this.loadTexts();
    const first = this.entries.find((e) => e.path === this.settings.mainFile) ? this.settings.mainFile : this.entries.find((e) => e.type === 'file' && e.path.endsWith('.tex'))?.path;
    if (first) await this.openFile(first);
    else this.showEditorEmpty();
    // A full pass on open resolves citations and references the fast pass leaves as [?].
    if (this.prefs.autoCompile !== false) this.requestCompile({ full: true });
  }

  // Returns false, leaving everything in place, when an edit could not be saved; the caller
  // offers Retry / Discard instead of dropping the buffer.
  async dispose() {
    closePopover();
    // Loops because an edit can land while the previous save is in flight.
    do {
      if (!(await this.saveAll())) return false;
    } while (this.saver.hasUnsaved());
    this.saveReview.flush();
    this.reindex.cancel();
    this.onFsChange.cancel();
    clearInterval(this.ticker);
    this.saver.dispose();
    this.disposers.forEach((d) => d());
    this.disposers = [];
    this.pdf?.destroy();
    this.closeBinary();
    this.editor?.destroy();
    return true;
  }

  hasUnsaved() {
    return this.saver.hasUnsaved();
  }

  dirtyPaths() {
    return this.saver.dirtyPaths();
  }

  discardUnsaved() {
    for (const p of this.saver.dirtyPaths()) this.saver.discard(p);
  }

  // Page is unloading: send what fits in the keepalive budget. Anything larger is covered by the
  // browser's leave-page prompt, which the caller triggers whenever hasUnsaved() is true.
  flushForUnload() {
    let budget = KEEPALIVE_BUDGET;
    const enc = new TextEncoder();
    for (const p of this.saver.dirtyPaths()) {
      const size = enc.encode(this.editor.textOf(p) ?? '').length;
      if (size > budget) continue;
      budget -= size;
      this.saver.save(p, { keepalive: true });
    }
  }

  // Catches up with the server: compile state, log and the last good PDF. Runs on mount and after
  // every SSE (re)connect; overlapping calls share one run.
  resync() {
    this.resyncRun ||= this.doResync().finally(() => { this.resyncRun = null; });
    return this.resyncRun;
  }

  async doResync() {
    const st = await this.api.compile.status(this.id).catch(() => null);
    if (st && (st.state !== this.cs.state || st.buildId !== this.cs.buildId)) {
      this.onCompileEvent({ type: 'compile', projectId: this.id, ...st }, { load: false });
    }
    const good = lastGoodOf(st);
    if (this.pdf.doc && good && good === this.shownBuildId) return;
    if (!this.pdf.doc) this.pdf.showLoading('Loading PDF');
    const before = this.shownBuildId;
    try {
      const [res, log] = await Promise.all([
        fetchLastGoodPdf((v) => this.api.compile.pdf(this.id, v), st),
        this.api.compile.log(this.id).catch(() => null),
      ]);
      if (log) this.setLog(log);
      // A done event loaded a newer build while this was in flight.
      if (res.bytes && this.shownBuildId === before) {
        this.shownBuildId = res.buildId;
        // Not awaited: rendering waits for animation frames, which a background tab never gets,
        // and a later resync must not queue behind it.
        this.pdf.load(res.bytes).then(() => this.renderBuildNotice());
      } else if (!res.bytes && !this.pdf.doc) {
        this.pdf.showEmpty(this.prefs.autoCompile === false ? 'No PDF yet. Press Recompile to build it.' : 'No PDF yet. The first compile starts automatically.');
      }
      this.renderBuildNotice();
    } catch (e) {
      if (!this.pdf.doc) this.pdf.showError(`Could not load the PDF: ${errorMessage(e)}`, button('Recompile', () => this.compile()));
    }
  }

  // Called by app for global commands.
  handleMenu(cmd) {
    const map = {
      compile: () => this.compile(),
      save: () => this.saveAndCompile(),
      settings: () => this.openSettings(),
      shortcuts: () => shortcutsDialog(this.mod),
    };
    map[cmd]?.();
  }

  setPrefs(prefs) {
    this.applyPrefs(prefs);
  }

  applyPrefs(prefs) {
    const wasOff = this.prefs.autoCompile === false;
    this.prefs = prefs;
    this.editor.setPrefs(prefs);
    // The server does not compile edits saved while auto compile was off; catch up now.
    if (wasOff && prefs.autoCompile !== false && this.changedSinceCompile) {
      this.saveAll().then(() => this.requestCompile({ full: false }));
    }
  }

  // ---------- server events ----------

  onServerEvent(ev) {
    if (ev.type === 'engine') {
      this.engineBanner = engineBanner(ev);
      // A freshly installed engine has an empty package cache, so its first compile is slow again.
      if (ev.state === 'ready') this.app.compiledOnce = false;
      this.pdf.setBanner(this.engineBanner);
      return;
    }
    if (ev.projectId && ev.projectId !== this.id) return;
    if (ev.type === 'fs') { this.changedSinceCompile = true; this.onFsChange(); }
    else if (ev.type === 'compile') this.onCompileEvent(ev);
  }

  onCompileEvent(ev, { load = true } = {}) {
    const wasRunning = this.cs.state === 'running';
    this.cs = reduceCompile(this.cs, ev);
    const running = this.cs.state === 'running';
    // A started compile reads the disk as it is now.
    if (running) this.changedSinceCompile = false;
    if (running && !wasRunning) {
      this.runStart = Date.now();
      clearInterval(this.ticker);
      this.ticker = setInterval(() => this.renderCompileState(), 1000);
    } else if (!running && wasRunning) {
      this.runStart = null;
      clearInterval(this.ticker);
      this.ticker = null;
    }
    if (ev.state === 'done' || ev.state === 'error') this.app.compiledOnce = true;
    this.renderCompileState();
    if (!load) return;
    if (ev.state === 'done' || ev.state === 'error') this.afterBuild(ev);
    else if (!this.pdf.doc) this.pdf.showLoading(ev.state === 'queued' ? 'Waiting to compile' : 'Compiling');
  }

  async afterBuild(ev) {
    const log = await this.api.compile.log(this.id).catch(() => null);
    if (log) this.setLog(log, ev);
    // Shown before the new PDF is drawn so errors are not delayed by rendering.
    if (this.pdf.doc) this.renderBuildNotice();
    // A failed build keeps the last good PDF; load it if this tab has not shown it yet.
    const target = ev.state === 'done' ? ev.buildId : ev.lastGoodBuildId;
    if (target && target !== this.shownBuildId) {
      const prev = this.shownBuildId;
      this.shownBuildId = target;
      try {
        const bytes = await this.api.compile.pdf(this.id, target);
        if (!bytes?.length) { if (this.shownBuildId === target) this.shownBuildId = prev; }
        else if (this.shownBuildId === target) await this.pdf.load(bytes);
      } catch (e) {
        if (!this.pdf.doc) this.pdf.showError(`Could not load the PDF: ${errorMessage(e)}`);
      }
    }
    this.renderBuildNotice();
  }

  setLog(log, ev) {
    const entries = Array.isArray(log.entries) ? log.entries : [];
    this.logResult = {
      ok: ev ? ev.state === 'done' && !entries.some((e) => e.level === 'error') : !entries.some((e) => e.level === 'error'),
      log: log.raw ?? '',
      entries,
    };
    this.logs.setResult(this.logResult);
    for (const p of this.tabs) this.applyDiagnostics(p);
    this.renderCompileState();
  }

  renderCompileState() {
    const elapsedMs = this.runStart ? Date.now() - this.runStart : null;
    this.compileControls.update(this.cs, this.logResult?.entries, { elapsedMs });
    this.el.classList.toggle('is-compiling', this.cs.state === 'running');
    const notice = compileNotice(this.cs, { runningForMs: elapsedMs ?? 0, fresh: !this.app.compiledOnce });
    if (notice !== this.shownNotice) {
      this.shownNotice = notice;
      // The engine download banner has priority; the notice only explains a silent wait.
      if (!this.engineBanner) this.pdf.setBanner(notice ? noticeBanner(notice) : null);
      if (notice && !this.pdf.doc) this.pdf.showLoading(notice);
    }
  }

  renderSaveState() {
    if (!this.statusSave) return;
    const states = this.saver.dirtyPaths().map((p) => this.saver.status(p));
    let text = 'All changes saved';
    let state = 'saved';
    if (states.some((x) => x.state === 'retrying')) {
      state = 'retrying';
      text = 'Not saved — retrying';
    } else if (states.some((x) => x.state === 'saving')) {
      state = 'saving';
      text = 'Saving';
    } else if (states.length) {
      state = 'unsaved';
      text = 'Unsaved changes';
    }
    if (this.statusSave.textContent !== text) this.statusSave.textContent = text;
    this.statusSave.dataset.state = state;
    if (this.tabBar) this.renderTabs();
  }

  // Errors never hide the last good PDF; they show as a badge over it.
  renderBuildNotice() {
    const errs = this.logResult ? this.logResult.entries.filter((e) => e.level === 'error').length : errorCount(this.cs);
    const failed = this.cs.failed;
    if (!this.pdf.doc) {
      if (failed || errs) {
        this.pdf.showError(failed ? 'The compile failed and there is no PDF yet.' : 'The compile finished with errors.', button('View logs', () => this.showLogs(true)));
        if (!this.layout.logs) this.showLogs(true);
      }
      this.pdf.setBadge(null);
      return;
    }
    if (!failed && !errs) { this.pdf.setBadge(null); return; }
    const text = failed ? 'Compile failed. Showing the last good PDF.' : `${errs} error${errs === 1 ? '' : 's'} in the last compile`;
    this.pdf.setBadge(h('div', { class: 'build-badge', role: 'status' },
      icon('error'), h('span', {}, text),
      button('View logs', () => this.showLogs(true), { variant: 'ghost', class: 'btn-sm' })));
  }

  // ---------- DOM ----------

  build() {
    this.editor = new EditorController(h('div'), {
      onChange: (file, state) => this.onDocChange(file, state),
      onSave: () => this.saveAndCompile(),
      onCompile: () => this.compile(),
      onAddComment: () => this.openSide('review', true),
      getIndex: () => this.index,
      isTracking: () => this.tracking,
      author: () => this.author(),
      newId: () => randomId(),
      onReviewChange: (file, items) => this.onReviewChange(file, items),
      onReviewItemClick: (id) => { if (this.layout.side !== 'review') this.openSide('review'); this.reviewPanel.highlight(id); },
      onCursor: (state) => this.updateStatus(state),
    });
    this.editor.setPrefs(this.prefs);
    this.editor.setVisual(this.layout.visual);

    this.tree = new FileTree({
      open: (p) => this.openFile(p),
      newFile: (d) => this.newFile(d),
      newFolder: (d) => this.newFolder(d),
      rename: (p) => this.renamePath(p),
      remove: (p) => this.removePath(p),
      move: (from, toDir) => this.movePath(from, toDir),
      setMain: (p) => this.setMain(p),
      upload: (d) => this.uploadDialog(d),
      uploadFiles: (d, files) => this.uploadFiles(d, files),
      reveal: (p) => this.copyPath(p),
    });
    this.outline = new OutlinePanel({ onJump: (file, line) => this.jumpTo(file, line) });

    this.compileControls = new CompileControls({
      mod: this.mod,
      onRecompile: () => this.compile(),
      onStop: () => this.stopCompile(),
      onOpenOptions: (anchor) => this.compileOptions(anchor),
      onToggleLogs: () => this.showLogs(!this.layout.logs),
    });
    this.pdf = new PdfViewer({
      leading: this.compileControls.el,
      onInverse: (page, x, y) => this.syncInverse(page, x, y),
      onDownload: () => this.downloadPdf(),
      onSyncForward: () => this.syncForward(),
      onSyncBackward: () => this.syncBackward(),
      invert: !!this.prefs.pdfDarkMode,
      onInvert: (on) => this.updatePrefs({ pdfDarkMode: on }),
    });
    this.logs = new LogsPanel({ onJump: (file, line) => this.jumpTo(file, line), onClose: () => this.showLogs(false) });

    this.reviewPanel = new ReviewPanel({
      items: () => this.review,
      currentFile: () => this.active,
      selection: () => {
        if (!this.active || this.binaryView) return null;
        const s = this.editor.selection();
        return { file: this.active, ...s };
      },
      add: (c) => this.addComment(c),
      update: (id, patch) => this.updateItem(id, patch),
      remove: (id) => this.removeItem(id),
      accept: (id) => this.acceptChange(id),
      reject: (id) => this.rejectChange(id),
      acceptAll: (file) => this.bulkChanges(file, true),
      rejectAll: (file) => this.bulkChanges(file, false),
      jump: (item) => this.jumpToItem(item),
      tracking: () => this.tracking,
      setTracking: (on) => { this.tracking = on; localStorage.setItem(`track.${this.id}`, on ? '1' : '0'); this.renderTopState(); },
      author: () => this.author(),
      textOf: (item) => this.editor.stateOf(item.file)?.sliceDoc(item.from, item.to) ?? null,
    });

    // Top bar, laid out like Overleaf: menu and home left, title centred, panels right.
    this.nameBtn = h('button', { type: 'button', class: 'project-title', title: 'Rename project', onclick: () => this.renameProject() }, this.project.name);
    this.sideBtns = {
      review: this.toggleBtn('comment', 'Comments', () => this.toggleSide('review')),
      history: this.toggleBtn('history', 'History', () => this.toggleSide('history')),
      git: this.toggleBtn('git', 'Git', () => this.toggleSide('git')),
    };
    this.layoutBtn = this.toggleBtn('split', 'Layout', (e) => this.layoutMenu(e.currentTarget));
    this.layoutBtn.removeAttribute('aria-pressed');
    this.layoutBtn.setAttribute('aria-haspopup', 'menu');
    const topbar = h('header', { class: 'topbar' },
      h('div', { class: 'topbar-left' },
        button('Menu', (e) => this.mainMenu(e.currentTarget), { variant: 'ghost', iconName: 'menu', 'aria-haspopup': 'menu' }),
        iconButton('home', 'Back to projects', () => this.onExit())),
      h('div', { class: 'topbar-center' }, this.nameBtn),
      h('div', { class: 'topbar-right' },
        this.sideBtns.history, this.sideBtns.git, this.sideBtns.review,
        h('span', { class: 'toolbar-sep' }),
        this.layoutBtn,
        iconButton('settings', 'Settings', () => this.openSettings())));

    // Editor column
    this.modeCode = h('button', { type: 'button', class: 'seg', 'aria-pressed': 'true', onclick: () => this.setVisual(false) }, 'Code');
    this.modeVisual = h('button', { type: 'button', class: 'seg', 'aria-pressed': 'false', onclick: () => this.setVisual(true) }, 'Visual');
    this.tabBar = h('div', { class: 'tabbar', role: 'tablist', 'aria-label': 'Open files' });
    this.editorHost = h('div', { class: 'editor-host' }, this.editor.view.dom);
    this.binaryHost = h('div', { class: 'binary-host', hidden: true });
    this.emptyHost = h('div', { class: 'editor-empty', hidden: true });
    this.paletteHost = h('div', { class: 'palette-host', hidden: true });
    this.statusPos = h('span', {});
    this.statusSave = h('span', { class: 'save-status', role: 'status', 'aria-live': 'polite' });
    this.statusMode = h('span', { class: 'muted' });
    const tb = (name, label, fn) => iconButton(name, label, fn, { tabindex: '0' });
    this.formatBtns = h('div', { class: 'toolbar-group' },
      tb('bold', `Bold (${this.mod}+B)`, () => this.editor.command('bold')),
      tb('italic', `Italic (${this.mod}+I)`, () => this.editor.command('italic')),
      h('span', { class: 'toolbar-sep' }),
      tb('sigma', 'Symbol palette', () => this.togglePalette()),
      tb('image', 'Insert figure', () => this.insertFigure()),
      tb('table', 'Insert table', () => this.insertTable()),
      tb('quote', 'Insert citation', () => this.insertCitation()),
      h('span', { class: 'toolbar-sep' }),
      tb('comment', `Add comment (${this.mod}+Shift+C)`, () => this.openSide('review', true)),
      tb('search', `Find and replace (${this.mod}+F)`, () => this.editor.command('find')),
      tb('goto', 'Go to line', () => this.editor.command('gotoLine')),
      tb('wordCount', 'Word count', () => this.wordCount()));
    this.editorToolbar = h('div', { class: 'toolbar editor-toolbar', role: 'toolbar', 'aria-label': 'Editor' },
      h('div', { class: 'segmented', role: 'group', 'aria-label': 'Editor mode' }, this.modeCode, this.modeVisual),
      h('span', { class: 'toolbar-sep' }),
      this.formatBtns);
    const editorCol = h('section', { class: 'col-editor', 'aria-label': 'Editor' },
      this.tabBar, this.editorToolbar,
      h('div', { class: 'editor-stack' }, this.editorHost, this.binaryHost, this.emptyHost),
      this.paletteHost,
      h('footer', { class: 'statusbar' }, this.statusPos, this.statusSave, h('span', { class: 'toolbar-spacer' }), this.statusMode));

    this.logsHost = h('div', { class: 'logs-host' }, this.logs.el);
    this.pdfCol = h('section', { class: 'col-pdf', 'aria-label': 'PDF preview' }, this.pdf.el, this.logsHost);
    this.sideHost = h('aside', { class: 'col-side', hidden: true });
    this.sidebar = h('nav', { class: 'col-tree', 'aria-label': 'Project' }, this.tree.el, this.outline.el);

    this.gutterTree = this.splitter('tree');
    this.gutterPdf = this.splitter('pdf');
    this.body = h('div', { class: 'workspace-body' }, this.sidebar, this.gutterTree, editorCol, this.gutterPdf, this.pdfCol, this.sideHost);
    this.el = h('div', { class: 'workspace' }, topbar, this.body);
    this.body.style.setProperty('--tree-w', `${Number(localStorage.getItem('layout.treeW')) || 240}px`);
    this.body.style.setProperty('--pdf-frac', String(Number(localStorage.getItem('layout.pdfFrac')) || 0.5));
    this.renderTopState();
    this.renderCompileState();
  }

  toggleBtn(iconName, label, fn) {
    return h('button', { type: 'button', class: 'btn btn-ghost side-toggle', 'aria-pressed': 'false', onclick: fn }, icon(iconName), h('span', { class: 'side-toggle-label' }, label));
  }

  // Resizable gutters: pointer drag plus arrow keys for keyboard users.
  splitter(kind) {
    const label = kind === 'tree' ? 'Resize file panel' : 'Resize editor and PDF';
    const g = h('div', { class: 'gutter', role: 'separator', 'aria-orientation': 'vertical', 'aria-label': label, tabindex: '0' });
    const apply = (clientX) => {
      const rect = this.body.getBoundingClientRect();
      if (kind === 'tree') {
        const w = Math.max(160, Math.min(480, clientX - rect.left));
        this.body.style.setProperty('--tree-w', `${w}px`);
        localStorage.setItem('layout.treeW', String(w));
      } else {
        const editorLeft = this.body.querySelector('.col-editor').getBoundingClientRect().left;
        const sideW = this.sideHost.hidden ? 0 : this.sideHost.offsetWidth;
        const total = rect.right - sideW - editorLeft;
        const frac = Math.max(0.15, Math.min(0.85, (rect.right - sideW - clientX) / total));
        this.body.style.setProperty('--pdf-frac', String(frac));
        localStorage.setItem('layout.pdfFrac', String(frac));
      }
      this.pdf.applyZoom();
    };
    g.addEventListener('pointerdown', (e) => {
      e.preventDefault();
      g.setPointerCapture(e.pointerId);
      this.body.classList.add('is-resizing');
      const move = (ev) => apply(ev.clientX);
      const up = () => {
        g.removeEventListener('pointermove', move);
        g.removeEventListener('pointerup', up);
        this.body.classList.remove('is-resizing');
      };
      g.addEventListener('pointermove', move);
      g.addEventListener('pointerup', up);
    });
    g.addEventListener('keydown', (e) => {
      if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return;
      e.preventDefault();
      const r = g.getBoundingClientRect();
      apply(r.left + (e.key === 'ArrowLeft' ? -24 : 24));
    });
    return g;
  }

  applyLayout() {
    const { tree, view, side, logs } = this.layout;
    this.body.dataset.view = view;
    this.sidebar.hidden = !tree;
    this.gutterTree.hidden = !tree;
    const showPdf = view !== 'editor';
    const showEditor = view !== 'pdf';
    this.pdfCol.hidden = !showPdf;
    this.body.querySelector('.col-editor').hidden = !showEditor;
    this.gutterPdf.hidden = !(showPdf && showEditor);
    this.sideHost.hidden = !side;
    // Logs cover the PDF area but keep the PDF toolbar (Recompile, status) visible.
    this.logsHost.hidden = !logs;
    this.pdfCol.classList.toggle('is-showing-logs', logs);
    this.compileControls.setLogsPressed(logs);
    for (const [k, b] of Object.entries(this.sideBtns)) b.setAttribute('aria-pressed', String(side === k));
    requestAnimationFrame(() => this.pdf.applyZoom());
  }


  setView(view) {
    this.layout.view = view;
    localStorage.setItem('layout.view', view);
    this.applyLayout();
  }

  toggleTree() {
    this.layout.tree = !this.layout.tree;
    localStorage.setItem('layout.tree', this.layout.tree ? '1' : '0');
    this.applyLayout();
  }

  showLogs(on) {
    this.layout.logs = on;
    if (on && this.layout.view === 'editor') this.layout.view = 'split';
    this.applyLayout();
    if (on) this.logs.el.querySelector('button, pre')?.focus();
  }

  toggleSide(kind) {
    if (this.layout.side === kind) {
      this.layout.side = null;
      clear(this.sideHost);
      this.applyLayout();
      return;
    }
    this.openSide(kind);
  }

  openSide(kind, startComment = false) {
    this.layout.side = kind;
    clear(this.sideHost);
    if (kind === 'review') {
      this.sideHost.append(this.reviewPanel.el);
      if (startComment) this.reviewPanel.startComment(); else this.reviewPanel.render();
    } else if (kind === 'history') {
      this.historyPanel ||= new HistoryPanel({
        api: this.api, projectId: this.id,
        currentFiles: () => this.currentTextFiles(),
        beforeSnapshot: () => this.saveAll(),
        onRestored: () => this.reloadFromDisk(),
      });
      this.sideHost.append(this.historyPanel.el);
      this.historyPanel.refresh();
    } else if (kind === 'git') {
      this.gitPanel ||= new GitPanel({ api: this.api, projectId: this.id, gitAvailable: this.info.git !== false, beforeCommit: () => this.saveAll() });
      this.sideHost.append(this.gitPanel.el);
      this.gitPanel.refresh();
    }
    this.applyLayout();
  }

  setVisual(on) {
    this.layout.visual = on;
    localStorage.setItem('layout.visual', on ? '1' : '0');
    this.editor.setVisual(on);
    this.renderTopState();
  }

  renderTopState() {
    this.modeCode.setAttribute('aria-pressed', String(!this.layout.visual));
    this.modeVisual.setAttribute('aria-pressed', String(this.layout.visual));
    this.statusMode.textContent = [this.tracking ? 'Tracking changes' : '', this.prefs.keymap !== 'default' ? this.prefs.keymap.toUpperCase() : ''].filter(Boolean).join(' · ');
  }

  mainMenu(anchor) {
    openMenu(anchor, [
      { heading: 'Project' },
      { label: 'Back to projects', onSelect: () => this.onExit() },
      { label: 'Download source (zip)', onSelect: () => this.exportZip() },
      { label: 'Download PDF', disabled: !this.pdf.doc, onSelect: () => this.downloadPdf() },
      { label: 'Word count', onSelect: () => this.wordCount() },
      { label: 'Copy project folder path', onSelect: () => this.copyPath('') },
      { heading: 'Insert' },
      { label: 'Symbol', onSelect: () => this.togglePalette() },
      { label: 'Figure', onSelect: () => this.insertFigure() },
      { label: 'Table', onSelect: () => this.insertTable() },
      { label: 'Citation', onSelect: () => this.insertCitation() },
      { heading: 'Edit' },
      { label: 'Find and replace', shortcut: `${this.mod}+F`, onSelect: () => this.editor.command('find') },
      { label: 'Go to line', shortcut: `${this.mod}+Alt+G`, onSelect: () => this.editor.command('gotoLine') },
      { heading: 'Help' },
      { label: 'Keyboard shortcuts', onSelect: () => shortcutsDialog(this.mod) },
      { label: 'Settings', shortcut: `${this.mod}+,`, onSelect: () => this.openSettings() },
      'separator',
      { label: 'Quit BegBegLatex', onSelect: () => this.onQuit() },
    ]);
  }

  layoutMenu(anchor) {
    const v = this.layout.view;
    openMenu(anchor, [
      { label: 'Editor and PDF', checked: v === 'split', radio: true, onSelect: () => this.setView('split') },
      { label: 'Editor only', checked: v === 'editor', radio: true, onSelect: () => this.setView('editor') },
      { label: 'PDF only', checked: v === 'pdf', radio: true, onSelect: () => this.setView('pdf') },
      'separator',
      { label: 'Show file tree', checked: this.layout.tree, onSelect: () => this.toggleTree() },
    ], { align: 'end' });
  }

  compileOptions(anchor) {
    popover(anchor, {
      label: 'Compile options',
      content: compilePopoverContent({
        state: this.cs, prefs: this.prefs, project: this.settings, info: this.info,
        onPrefs: (p) => this.updatePrefs(p),
        onProject: (p) => this.updateSettings(p),
        onStop: () => { closePopover(); this.stopCompile(); },
        onFullCompile: () => { closePopover(); this.compile(); },
      }),
    });
  }


  // ---------- files ----------

  isText(path) {
    return isTextPath(path);
  }

  async loadTexts() {
    const files = this.entries.filter((e) => e.type === 'file' && INDEX_EXT.test(e.path));
    const results = await Promise.allSettled(files.map((f) => this.api.files.read(this.id, f.path)));
    results.forEach((r, i) => {
      if (r.status === 'fulfilled' && r.value?.encoding === 'utf8') this.texts[files[i].path] = r.value.text;
    });
    this.buildIndex();
  }

  buildIndex() {
    const labels = [];
    const bib = [];
    for (const [p, text] of Object.entries(this.texts)) {
      if (p.endsWith('.tex')) labels.push(...extractLabels(text, p));
      else if (p.endsWith('.bib')) bib.push(...parseBib(text));
    }
    this.index = { labels, bib, files: this.entries.filter((e) => e.type === 'file').map((e) => e.path) };
    const texOnly = Object.fromEntries(Object.entries(this.texts).filter(([p]) => p.endsWith('.tex')));
    this.outline.setItems(buildOutline(texOnly, this.settings.mainFile));
  }

  async refreshTree() {
    try {
      this.entries = await this.api.files.tree(this.id);
      this.tree.setEntries(this.entries, { mainFile: this.settings.mainFile, active: this.active });
      this.buildIndex();
    } catch (e) {
      this.tree.setError(`Could not list files: ${errorMessage(e)}`, button('Retry', () => this.refreshTree()));
    }
  }

  async openFile(path) {
    if (this.active === path && !this.binaryView) { this.editor.focus(); return; }
    const entry = this.entries.find((e) => e.path === path);
    if (!entry) return;
    if (!this.tabs.includes(path)) this.tabs.push(path);
    this.active = path;
    this.syncFocusFile();
    this.renderTabs();
    this.tree.setActive(path);
    if (this.editor.has(path)) {
      this.closeBinary();
      this.showPane('editor');
      this.editor.open(path, '');
      this.applyDiagnostics(path);
      if (this.layout.side === 'review') this.reviewPanel.render();
      return;
    }
    this.showPane('loading');
    let res;
    try {
      res = await this.api.files.read(this.id, path);
    } catch (e) {
      if (this.active !== path) return;
      this.showPane('empty', stateView('error', `Could not open ${path}: ${errorMessage(e)}`, button('Retry', () => { this.closeTab(path); this.openFile(path); })));
      return;
    }
    if (this.active !== path) return;
    this.closeBinary();
    if (res.encoding === 'utf8') {
      this.texts[path] = res.text;
      const items = this.review.filter((i) => i.file === path).map((i) => (isChange(i) ? i : reanchor(i, res.text) || i));
      this.editor.open(path, res.text, items);
      this.showPane('editor');
      this.applyDiagnostics(path);
    } else {
      this.showBinary(path, res);
    }
    if (this.layout.side === 'review') this.reviewPanel.render();
  }

  showPane(kind, content) {
    this.editorHost.hidden = kind !== 'editor';
    this.binaryHost.hidden = kind !== 'binary';
    this.emptyHost.hidden = kind === 'editor' || kind === 'binary';
    this.editorToolbar.classList.toggle('is-disabled', kind !== 'editor');
    for (const b of this.editorToolbar.querySelectorAll('button')) b.disabled = kind !== 'editor';
    if (kind === 'loading') clear(this.emptyHost).append(stateView('loading', 'Opening file'));
    else if (kind === 'empty') clear(this.emptyHost).append(content);
  }

  showEditorEmpty() {
    this.active = null;
    this.editor.showEmpty();
    this.renderTabs();
    this.showPane('empty', stateView('empty', 'No file open. Choose a file in the file tree or create a new one.',
      button('New file', () => this.newFile(''), { variant: 'primary' })));
    this.statusPos.textContent = '';
  }

  showBinary(path, res) {
    clear(this.binaryHost);
    const data = res.data instanceof Uint8Array ? res.data : new Uint8Array(res.data || []);
    const mime = res.mime || '';
    if (mime === 'application/pdf' || path.toLowerCase().endsWith('.pdf')) {
      const viewer = new PdfViewer({});
      this.binaryHost.append(viewer.el);
      viewer.load(data);
      this.binaryView = { destroy: () => viewer.destroy() };
    } else if (mime.startsWith('image/') || IMAGE_EXT.test(path)) {
      const url = URL.createObjectURL(new Blob([data], { type: mime || 'image/png' }));
      this.binaryHost.append(h('figure', { class: 'image-preview' },
        h('img', { src: url, alt: `Preview of ${path}` }),
        h('figcaption', { class: 'muted' }, `${path} · ${(data.length / 1024).toFixed(1)} KB`)));
      this.binaryView = { destroy: () => URL.revokeObjectURL(url) };
    } else {
      this.binaryHost.append(stateView('empty', `${path} is a binary file and cannot be edited here.`));
      this.binaryView = { destroy: () => {} };
    }
    this.showPane('binary');
    this.statusPos.textContent = '';
  }

  closeBinary() {
    this.binaryView?.destroy();
    this.binaryView = null;
  }

  renderTabs() {
    clear(this.tabBar);
    for (const p of this.tabs) {
      const selected = p === this.active;
      const save = this.saver.status(p).state;
      const dirty = save !== 'saved';
      const failed = save === 'retrying';
      const tab = h('div', { class: `tab ${selected ? 'is-active' : ''}` },
        h('button', {
          type: 'button', role: 'tab', class: 'tab-label', 'aria-selected': String(selected), tabindex: selected ? '0' : '-1', title: p,
          onclick: () => this.openFile(p),
          onauxclick: (e) => { if (e.button === 1) this.closeTab(p); },
          onkeydown: (e) => {
            const i = this.tabs.indexOf(p);
            if (e.key === 'ArrowRight' || e.key === 'ArrowLeft') {
              e.preventDefault();
              const next = this.tabs[(i + (e.key === 'ArrowRight' ? 1 : -1) + this.tabs.length) % this.tabs.length];
              this.openFile(next).then(() => this.tabBar.querySelector('[aria-selected="true"]')?.focus());
            }
          },
        }, baseName(p), dirty ? h('span', { class: `dirty-dot ${failed ? 'is-error' : ''}`, role: 'img', 'aria-label': failed ? 'not saved, retrying' : 'unsaved changes', title: failed ? 'Not saved — retrying' : 'Unsaved changes' }) : null),
        iconButton('close', `Close ${baseName(p)}`, () => this.closeTab(p), { class: 'tab-close', tabindex: '-1' }));
      this.tabBar.append(tab);
    }
  }

  async closeTab(path) {
    if (!(await this.saveFile(path))) {
      actionToast(`${path} could not be saved, so its tab stays open.`, [
        { label: 'Retry', onSelect: () => this.closeTab(path) },
        { label: 'Discard', onSelect: () => this.discardAndClose(path) },
      ]);
      return;
    }
    this.tabs = this.tabs.filter((t) => t !== path);
    this.editor.close(path);
    if (this.active === path) {
      this.active = null;
      const next = this.tabs[this.tabs.length - 1];
      if (next) await this.openFile(next); else { this.closeBinary(); this.showEditorEmpty(); }
    }
    this.renderTabs();
  }

  async discardAndClose(path) {
    const ok = await confirmDialog({
      title: `Discard edits to ${baseName(path)}?`,
      message: `The unsaved edits to ${path} will be lost. This cannot be undone.`,
      confirmText: 'Discard', danger: true,
    });
    if (!ok) return;
    this.saver.discard(path);
    await this.closeTab(path);
  }

  onDocChange(file, state) {
    this.texts[file] = state.doc.toString();
    this.changedSinceCompile = true;
    if (INDEX_EXT.test(file)) this.reindex();
    if (this.applyingExternal) return;
    this.saver.touch(file);
  }

  saveFile(path) {
    return this.saver.save(path);
  }

  saveAll() {
    return this.saver.saveAll();
  }

  // With auto compile on, the save itself schedules a compile on the server.
  async saveAndCompile() {
    await this.saveAll();
    if (this.prefs.autoCompile === false) this.requestCompile({ full: false });
  }

  async newFile(dir) {
    const name = await promptDialog({ title: 'New file', label: dir ? `File name (in ${dir}/)` : 'File name', value: 'untitled.tex', confirmText: 'Create', validate: validFileName });
    if (!name) return;
    const path = joinPath(dir, name);
    if (this.entries.some((e) => e.path === path)) { toastError('Could not create file', { message: `${path} already exists` }); return; }
    try {
      await this.api.files.create(this.id, path, '');
      await this.refreshTree();
      if (this.isText(path)) this.texts[path] = '';
      await this.openFile(path);
    } catch (e) {
      toastError('Could not create file', e);
    }
  }

  async newFolder(dir) {
    const name = await promptDialog({ title: 'New folder', label: dir ? `Folder name (in ${dir}/)` : 'Folder name', value: '', confirmText: 'Create', validate: validFileName });
    if (!name) return;
    try {
      await this.api.files.mkdir(this.id, joinPath(dir, name));
      this.tree.expanded.add(joinPath(dir, name));
      await this.refreshTree();
    } catch (e) {
      toastError('Could not create folder', e);
    }
  }

  async renamePath(path) {
    const name = await promptDialog({ title: 'Rename', label: 'New name', value: baseName(path), confirmText: 'Rename', validate: (v) => (v.includes('/') ? 'Use drag and drop to move into another folder.' : validFileName(v)) });
    if (!name || name === baseName(path)) return;
    await this.applyMove(path, joinPath(dirName(path), name));
  }

  async movePath(from, toDir) {
    const to = joinPath(toDir, baseName(from));
    if (to === from) return;
    await this.applyMove(from, to);
  }

  async applyMove(from, to) {
    // A retried save of the old path would recreate the file after the move.
    if (!(await this.saveAll())) {
      toastError('Could not move', { message: 'Some edits are not saved yet. Try again once they are.' });
      return;
    }
    // Edits typed while the request is in flight wait here and are saved under the new path.
    this.saver.hold(from);
    const remap = (p) => (p === from ? to : p.startsWith(`${from}/`) ? to + p.slice(from.length) : p);
    try {
      await this.api.files.rename(this.id, from, to);
      for (const p of [...this.tabs]) if (remap(p) !== p) this.editor.rename(p, remap(p));
      this.saver.rename(from, to);
    } catch (e) {
      toastError('Could not move', e);
      return;
    } finally {
      this.saver.release(from);
    }
    this.tabs = this.tabs.map(remap);
    if (this.active) this.active = remap(this.active);
    this.texts = Object.fromEntries(Object.entries(this.texts).map(([p, t]) => [remap(p), t]));
    this.review = this.review.map((i) => ({ ...i, file: remap(i.file) }));
    this.saveReview();
    if (remap(this.settings.mainFile) !== this.settings.mainFile) await this.updateSettings({ mainFile: remap(this.settings.mainFile) });
    this.tree.selected = remap(this.tree.selected || '');
    await this.refreshTree();
    this.renderTabs();
  }

  async removePath(path) {
    const entry = this.entries.find((e) => e.path === path);
    const isDir = entry?.type === 'dir';
    const ok = await confirmDialog({
      title: `Delete ${baseName(path)}?`,
      message: isDir ? `The folder ${path} and everything in it will be deleted.` : `${path} will be deleted.`,
      confirmText: 'Delete', danger: true,
    });
    if (!ok) return;
    try {
      await this.api.files.remove(this.id, path);
    } catch (e) {
      toastError('Could not delete', e);
      return;
    }
    const gone = (p) => p === path || p.startsWith(`${path}/`);
    for (const t of this.tabs.filter(gone)) {
      this.saver.discard(t);
      this.editor.close(t);
    }
    this.tabs = this.tabs.filter((t) => !gone(t));
    for (const p of Object.keys(this.texts)) if (gone(p)) delete this.texts[p];
    const before = this.review.length;
    this.review = this.review.filter((i) => !gone(i.file));
    if (this.review.length !== before) this.saveReview();
    if (this.active && gone(this.active)) {
      this.active = null;
      const next = this.tabs[this.tabs.length - 1];
      if (next) await this.openFile(next); else { this.closeBinary(); this.showEditorEmpty(); }
    }
    await this.refreshTree();
    this.renderTabs();
  }

  async setMain(path) {
    await this.updateSettings({ mainFile: path });
    this.tree.setEntries(this.entries, { mainFile: path });
    toast(`${path} is now the main document`, 'success');
  }

  uploadDialog(dir) {
    const input = h('input', { type: 'file', multiple: true, hidden: true });
    input.addEventListener('change', () => {
      if (input.files?.length) this.uploadFiles(dir, input.files);
      input.remove();
    });
    document.body.append(input);
    input.click();
  }

  async uploadFiles(dir, fileList) {
    const files = [...fileList];
    if (!files.length) return;
    try {
      await this.api.files.upload(this.id, dir, files);
      toast(`Uploaded ${files.length} file${files.length === 1 ? '' : 's'}`, 'success');
    } catch (e) {
      toastError('Upload failed', e);
    }
    await this.refreshTree();
    await this.loadTexts();
  }

  async currentTextFiles() {
    await this.saveAll();
    const out = {};
    const textEntries = this.entries.filter((e) => e.type === 'file' && this.isText(e.path));
    const results = await Promise.allSettled(textEntries.map((e) => this.api.files.read(this.id, e.path)));
    results.forEach((r, i) => { if (r.status === 'fulfilled' && r.value.encoding === 'utf8') out[textEntries[i].path] = r.value.text; });
    return out;
  }

  // External change (fs watcher, git pull, history restore): refresh tree and reload clean files.
  // A buffer typed into while its read was in flight keeps the typed text.
  async reloadFromDisk() {
    await this.refreshTree();
    for (const p of [...this.tabs]) {
      if (!this.editor.has(p)) continue;
      try {
        await reloadIfClean(this.saver, p, () => this.api.files.read(this.id, p), (res) => {
          if (res.encoding !== 'utf8' || !this.editor.has(p) || this.editor.textOf(p) === res.text) return false;
          this.applyingExternal = true;
          try { this.editor.replaceText(p, res.text); } finally { this.applyingExternal = false; }
          this.texts[p] = res.text;
          return true;
        });
      } catch {
        // File vanished; refreshTree already reflects it.
      }
    }
    await this.loadTexts();
    this.renderTabs();
  }

  // ---------- compile ----------
  // The server schedules compiles on every write; these are the manual entry points.

  async requestCompile({ full }) {
    try {
      await this.api.compile.run(this.id, { full });
    } catch (e) {
      toastError('Could not start the compile', e);
    }
  }

  async compile() {
    await this.saveAll();
    if (!this.pdf.doc) this.pdf.showLoading('Waiting to compile');
    await this.requestCompile({ full: true });
  }

  async stopCompile() {
    try {
      await this.api.compile.stop(this.id);
    } catch (e) {
      toastError('Could not stop the compile', e);
    }
  }

  applyDiagnostics(path) {
    if (!this.editor.has(path)) return;
    const entries = (this.logResult?.entries || []).filter((e) => e.file && (e.file === path || e.file.replace(/^\.\//, '') === path) && e.level !== 'info');
    this.editor.setDiagnostics(path, entries);
  }

  async downloadPdf() {
    if (!this.pdf.doc) { toast('There is no PDF to download yet.', 'info'); return; }
    try {
      const bytes = await this.api.compile.pdf(this.id, this.cs.lastGoodBuildId || this.shownBuildId || undefined);
      if (!bytes?.length) { toast('There is no PDF to download yet.', 'info'); return; }
      downloadBlob(new Blob([bytes], { type: 'application/pdf' }), `${this.project.name}.pdf`);
    } catch (e) {
      toastError('Could not download the PDF', e);
    }
  }

  async exportZip() {
    if (!(await this.saveAll())) toast('Some edits are not saved yet; the zip has the last saved versions.', 'info', 7000);
    try {
      const blob = await this.api.projects.exportZip(this.id);
      if (!blob) { toast('Export is not available in mock mode.', 'info'); return; }
      downloadBlob(blob, `${this.project.name}.zip`);
    } catch (e) {
      toastError('Could not export the project', e);
    }
  }

  async copyPath(rel) {
    const base = this.project.path || '';
    const full = rel ? `${base}/${rel}` : base;
    try {
      await navigator.clipboard.writeText(full);
      toast('Path copied', 'success');
    } catch {
      toast(full, 'info', 8000);
    }
  }

  async syncForward() {
    if (!this.active || this.binaryView) { toast('Open a .tex file first.', 'info'); return; }
    if (!this.pdf.doc) { toast('Compile the project first.', 'info'); return; }
    const { line, column } = this.editor.cursorLine();
    try {
      const pos = await this.api.synctex.forward(this.id, this.active, line, column);
      if (!pos || !pos.page) { toast('No matching location in the PDF.', 'info'); return; }
      if (this.layout.logs) this.showLogs(false);
      this.pdf.highlight(pos);
    } catch (e) {
      toastError('SyncTeX failed', e);
    }
  }

  syncBackward() {
    const c = this.pdf.viewCenter();
    if (!c) { toast('Compile the project first.', 'info'); return; }
    this.syncInverse(c.page, c.x, c.y);
  }

  async syncInverse(page, x, y) {
    try {
      const pos = await this.api.synctex.inverse(this.id, page, x, y);
      if (!pos || !pos.file) { toast('No matching source location.', 'info'); return; }
      await this.jumpTo(pos.file.replace(/^\.\//, ''), pos.line || 1, pos.column || 0);
    } catch (e) {
      toastError('SyncTeX failed', e);
    }
  }

  async jumpTo(file, line, column = 0) {
    if (!this.entries.some((e) => e.path === file)) { toast(`${file} is not part of this project.`, 'info'); return; }
    if (this.layout.view === 'pdf') this.setView('split');
    await this.openFile(file);
    if (this.active === file && !this.binaryView) this.editor.gotoLine(line, column);
  }

  // ---------- review ----------

  author() {
    return this.prefs.authorName || 'You';
  }

  onReviewChange(file, items) {
    this.review = [...this.review.filter((i) => i.file !== file), ...items];
    this.saveReview();
    if (this.layout.side === 'review') this.reviewPanel.render();
  }

  setFileItems(file, items) {
    this.review = [...this.review.filter((i) => i.file !== file), ...items];
    this.editor.setReviewItems(file, items);
    this.saveReview();
    if (this.layout.side === 'review') this.reviewPanel.render();
  }

  itemsOf(file) {
    return this.editor.reviewItems(file) || this.review.filter((i) => i.file === file);
  }

  async persistReview() {
    try {
      const { items, dropped, repaired } = sanitizeReport(this.review);
      await this.api.comments.save(this.id, items);
      if (dropped || repaired) this.syncReviewWith(items, sanitizeNotice(dropped, repaired));
    } catch (e) {
      toastError('Could not save comments', e);
    }
  }

  // Makes memory match what was saved, so a reload shows the same thing.
  syncReviewWith(items, notice) {
    const files = new Set([...this.review.map((i) => i.file), ...items.map((i) => i.file)]);
    this.review = items;
    for (const f of files) {
      if (typeof f === 'string' && f) this.editor.setReviewItems(f, items.filter((i) => i.file === f));
    }
    if (this.layout.side === 'review') this.reviewPanel.render();
    toast(notice, 'error');
  }

  addComment({ file, from, to, quote, text }) {
    const item = newComment({ id: randomId(), file, from, to, quote, text, author: this.author() });
    this.setFileItems(file, [...this.itemsOf(file), item]);
  }

  updateItem(id, patch) {
    const it = this.review.find((i) => i.id === id);
    if (!it) return;
    this.setFileItems(it.file, this.itemsOf(it.file).map((i) => (i.id === id ? { ...i, ...patch } : i)));
  }

  async removeItem(id) {
    const it = this.review.find((i) => i.id === id);
    if (!it) return;
    const ok = await confirmDialog({ title: 'Delete comment?', message: 'The comment and its replies will be removed.', confirmText: 'Delete', danger: true });
    if (!ok) return;
    this.setFileItems(it.file, this.itemsOf(it.file).filter((i) => i.id !== id));
  }

  async resolveChange(id, accept) {
    const it = this.review.find((i) => i.id === id);
    if (!it) return;
    if (!this.editor.has(it.file)) await this.openFile(it.file);
    const current = this.itemsOf(it.file);
    const item = current.find((i) => i.id === id);
    if (!item) return;
    this.setFileItems(it.file, current.filter((i) => i.id !== id));
    if (!accept) {
      if (item.kind === 'insert') this.editor.applyInternal(it.file, { from: item.from, to: item.to, insert: '' });
      else this.editor.applyInternal(it.file, { from: item.from, insert: item.text || '' });
    }
  }

  acceptChange(id) { return this.resolveChange(id, true); }

  rejectChange(id) { return this.resolveChange(id, false); }

  async bulkChanges(file, accept) {
    // Back to front so earlier positions stay valid.
    const ids = this.itemsOf(file).filter(isChange).sort((a, b) => b.from - a.from).map((i) => i.id);
    for (const id of ids) await this.resolveChange(id, accept);
  }

  async jumpToItem(item) {
    await this.openFile(item.file);
    if (this.active !== item.file || this.binaryView) return;
    const live = this.itemsOf(item.file).find((i) => i.id === item.id) || item;
    this.editor.gotoPos(live.from, live.to);
    this.editor.focusReview(item.id);
  }

  // ---------- insert tools ----------

  togglePalette() {
    this.layout.palette = !this.layout.palette;
    if (this.layout.palette) {
      this.palette ||= new SymbolPalette({ onInsert: (cmd) => this.insertSymbol(cmd), onClose: () => this.togglePalette() });
      clear(this.paletteHost).append(this.palette.el);
      this.paletteHost.hidden = false;
      this.palette.search.focus();
    } else {
      this.paletteHost.hidden = true;
      this.editor.focus();
    }
  }

  insertSymbol(cmd) {
    const state = this.active && !this.binaryView ? this.editor.stateOf(this.active) : null;
    if (!state) { toast('Open a .tex file first.', 'info'); return; }
    this.editor.insert(symbolInsertion(cmd, state.doc.toString(), state.selection.main.from));
  }

  insertFigure() {
    if (!this.active || this.binaryView) { toast('Open a .tex file first.', 'info'); return; }
    const images = this.entries.filter((e) => e.type === 'file' && /\.(png|jpe?g|pdf|eps)$/i.test(e.path)).map((e) => e.path);
    figureDialog(images, (t) => this.editor.insertBlock(t));
  }

  insertTable() {
    if (!this.active || this.binaryView) { toast('Open a .tex file first.', 'info'); return; }
    tableDialog((t) => this.editor.insertBlock(t));
  }

  insertCitation() {
    if (!this.active || this.binaryView) { toast('Open a .tex file first.', 'info'); return; }
    citeDialog(this.index.bib, (t) => this.editor.insert(t));
  }

  wordCount() {
    const files = Object.entries(this.texts).filter(([p]) => p.endsWith('.tex')).sort(([a], [b]) => a.localeCompare(b));
    const main = this.settings.mainFile;
    // Only the main file's preamble is skipped; included files are counted whole.
    wordCountDialog(files.map(([path, text]) => ({ path, counts: wordCount(path === main || text.includes('\\begin{document}') ? text : `\\begin{document}${text}\\end{document}`) })));
  }

  // ---------- settings ----------

  // Focus mode compiles only the current file; the server needs to know which one that is.
  syncFocusFile() {
    if (!this.settings?.focusMode || !this.active?.endsWith('.tex') || this.settings.focusFile === this.active) return;
    this.updateSettings({ focusFile: this.active });
  }

  async updatePrefs(partial) {
    try {
      this.applyPrefs(await this.onPrefs(partial));
      if ('pdfDarkMode' in partial) this.pdf.setInvert(!!this.prefs.pdfDarkMode);
      this.renderTopState();
    } catch (e) {
      toastError('Could not save preferences', e);
    }
  }

  // PUT sends the whole object, so the call is correct whether the server merges or replaces.
  async updateSettings(partial) {
    const next = { ...this.settings, ...partial };
    try {
      const res = await this.api.projects.setSettings(this.id, next);
      this.settings = res && typeof res === 'object' ? { ...next, ...res } : next;
      if ('mainFile' in partial) {
        this.tree.setEntries(this.entries, { mainFile: this.settings.mainFile });
        this.buildIndex();
      }
      if ('focusMode' in partial) this.syncFocusFile();
    } catch (e) {
      toastError('Could not save project settings', e);
    }
  }

  openSettings() {
    settingsDialog({
      prefs: this.prefs,
      project: this.settings,
      info: this.info,
      texFiles: this.entries.filter((e) => e.type === 'file' && e.path.endsWith('.tex')).map((e) => e.path),
      onPrefs: (p) => this.updatePrefs(p),
      onProject: (p) => this.updateSettings(p),
    });
  }

  async renameProject() {
    const name = await promptDialog({ title: 'Rename project', label: 'Project name', value: this.project.name, confirmText: 'Rename' });
    if (!name || name === this.project.name) return;
    try {
      await this.api.projects.rename(this.id, name);
      this.project.name = name;
      this.nameBtn.textContent = name;
      document.title = `${name} - BegBegLatex`;
    } catch (e) {
      toastError('Rename failed', e);
    }
  }

  updateStatus(state) {
    const head = state.selection.main.head;
    const line = state.doc.lineAt(head);
    this.statusPos.textContent = `Line ${line.number}, Column ${head - line.from + 1}`;
  }

  // ---------- keyboard ----------

  onKey(e) {
    if (e.defaultPrevented || document.querySelector('dialog[open]')) return;
    const mod = this.isMac ? e.metaKey : e.ctrlKey;
    if (!mod) {
      if (e.key === 'Escape' && document.querySelector('.menu')) closeMenus();
      return;
    }
    const k = e.key.toLowerCase();
    let handled = true;
    if (k === 'enter') this.compile();
    else if (k === 's' && !e.shiftKey) this.saveAndCompile();
    else if (k === ',') this.openSettings();
    else if (k === 'j' && e.shiftKey) this.syncForward();
    else if (k === 'p' && e.shiftKey) this.setView(this.layout.view === 'editor' ? 'split' : 'editor');
    else if ((k === '/' || k === '?') && e.shiftKey) shortcutsDialog(this.mod);
    else if (k === 'f' && !this.editor.view.hasFocus && this.active && !this.binaryView) { this.editor.focus(); this.editor.command('find'); } else handled = false;
    if (handled) e.preventDefault();
  }
}
