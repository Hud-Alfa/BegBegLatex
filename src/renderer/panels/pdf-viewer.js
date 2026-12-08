import * as pdfjs from 'pdfjs-dist/legacy/build/pdf.mjs';
import { h, iconButton, clear } from '../ui/dom.js';
import { stateView, openMenu } from '../ui/overlay.js';

pdfjs.GlobalWorkerOptions.workerSrc = new URL('pdfjs/pdf.worker.min.mjs', document.baseURI).href;
const ASSET = (p) => new URL(`pdfjs/${p}/`, document.baseURI).href;

const ZOOM_STEPS = [0.5, 0.67, 0.75, 0.9, 1, 1.1, 1.25, 1.5, 1.75, 2, 2.5, 3, 4];

// Continuous-scroll pdf.js viewer with lazy page rendering and a selectable text layer.
// SyncTeX coordinates are PDF points measured from the top-left corner of the page.
export class PdfViewer {
  constructor({ onInverse, onDownload, onSyncForward, onSyncBackward, leading = [], invert = false, onInvert, toolbar = true }) {
    this.onInverse = onInverse;
    this.onInvert = onInvert;
    this.doc = null;
    this.pages = [];
    this.zoom = 'fit-width';
    this.scale = 1;
    this.loadToken = 0;
    this.invert = false;

    this.pageInput = h('input', { class: 'input input-sm pdf-page-input', type: 'text', inputmode: 'numeric', 'aria-label': 'Current page', value: '' });
    this.pageCount = h('span', { class: 'pdf-page-count' }, '/ 0');
    this.zoomLabel = h('button', { type: 'button', class: 'btn btn-ghost btn-sm pdf-zoom-label', 'aria-label': 'Zoom options', 'aria-haspopup': 'menu' }, 'Fit width');
    this.zoomLabel.addEventListener('click', () => openMenu(this.zoomLabel, this.zoomMenuItems()));
    this.pageInput.addEventListener('change', () => this.goToPage(Number(this.pageInput.value)));
    this.pageInput.addEventListener('keydown', (e) => { if (e.key === 'Enter') this.goToPage(Number(this.pageInput.value)); });

    this.syncBtns = [
      onSyncBackward ? iconButton('arrowLeft', 'Go to code location of the visible PDF', () => onSyncBackward()) : null,
      onSyncForward ? iconButton('arrowRight', 'Go to PDF location of the cursor', () => onSyncForward()) : null,
    ].filter(Boolean);

    this.onDownload = onDownload;
    this.onSyncForward = onSyncForward;
    this.onSyncBackward = onSyncBackward;
    this.overflowBtn = iconButton('more', 'More PDF controls', () => openMenu(this.overflowBtn, this.overflowMenuItems(), { align: 'end' }), { class: 'pdf-overflow', 'aria-haspopup': 'menu' });
    this.bar = toolbar ? h('div', { class: 'toolbar pdf-toolbar', role: 'toolbar', 'aria-label': 'PDF viewer' },
      ...leading,
      leading.length ? h('span', { class: 'toolbar-spacer' }) : null,
      h('div', { class: 'pdf-secondary' },
        ...this.syncBtns,
        this.syncBtns.length ? h('span', { class: 'toolbar-sep' }) : null,
        iconButton('chevronLeft', 'Previous page', () => this.goToPage(this.currentPage() - 1)),
        this.pageInput, this.pageCount,
        iconButton('chevronRight', 'Next page', () => this.goToPage(this.currentPage() + 1)),
        h('span', { class: 'toolbar-sep' }),
        iconButton('zoomOut', 'Zoom out', () => this.step(-1)),
        this.zoomLabel,
        iconButton('zoomIn', 'Zoom in', () => this.step(1)),
        leading.length ? null : h('span', { class: 'toolbar-spacer' }),
        iconButton('contrast', 'Dark PDF', () => this.setInvert(!this.invert, true), { 'aria-pressed': 'false', class: 'pdf-invert-btn' }),
        onDownload ? iconButton('download', 'Download PDF', onDownload) : null),
      this.overflowBtn,
    ) : null;

    this.banner = h('div', { class: 'pdf-banner', hidden: true });
    this.scroller = h('div', { class: 'pdf-scroller', tabindex: '0', 'aria-label': 'PDF preview' });
    this.status = h('div', { class: 'pdf-status' });
    this.badge = h('div', { class: 'pdf-badge', hidden: true });
    this.el = h('div', { class: 'pdf-viewer' }, this.bar, this.banner, h('div', { class: 'pdf-body' }, this.scroller, this.status, this.badge));

    this.observer = new IntersectionObserver((entries) => {
      for (const e of entries) if (e.isIntersecting) this.renderPage(Number(e.target.dataset.page));
    }, { root: this.scroller, rootMargin: '600px 0px' });
    this.scroller.addEventListener('scroll', () => this.updatePageInput(), { passive: true });
    this.resizeObs = new ResizeObserver(() => { if (typeof this.zoom === 'string' && this.doc) this.applyZoom(); });
    this.resizeObs.observe(this.scroller);
    this.setInvert(invert);
    this.showEmpty();
  }

  showEmpty(msg = 'No PDF yet. Compile the project to see the preview.', action) {
    if (this.doc) return;
    clear(this.status).append(stateView('empty', msg, action));
    this.status.hidden = false;
  }

  showLoading(msg = 'Compiling') {
    if (this.doc) return;
    clear(this.status).append(stateView('loading', msg));
    this.status.hidden = false;
  }

  showError(msg, action) {
    clear(this.status).append(stateView('error', msg, action));
    this.status.hidden = false;
  }

  // Non-blocking notice over the last good PDF (e.g. "Compile failed"). Pass null to hide.
  setBadge(content) {
    clear(this.badge);
    if (content) this.badge.append(content);
    this.badge.hidden = !content;
  }

  setBanner(content) {
    clear(this.banner);
    if (content) this.banner.append(content);
    this.banner.hidden = !content;
  }

  async openDocument(bytes) {
    const task = pdfjs.getDocument({
      // pdf.js transfers the buffer to the worker; keep the caller's copy intact.
      data: bytes.slice(),
      cMapUrl: ASSET('cmaps'),
      cMapPacked: true,
      standardFontDataUrl: ASSET('standard_fonts'),
      wasmUrl: ASSET('wasm'),
      enableXfa: false,
      isEvalSupported: false,
    });
    const doc = await task.promise;
    const sizes = [];
    for (let i = 1; i <= doc.numPages; i++) {
      const p = await doc.getPage(i);
      const vp = p.getViewport({ scale: 1 });
      sizes.push({ page: p, width: vp.width, height: vp.height });
    }
    return { task, doc, sizes };
  }

  // Loads a new build without a blank frame: the pages in view are rendered off-screen first,
  // then the old canvases are swapped out in one go with scroll position and zoom kept.
  async load(bytes) {
    const token = ++this.loadToken;
    let opened;
    try {
      opened = await this.openDocument(bytes);
    } catch (e) {
      if (token === this.loadToken && !this.doc) this.showError(`Could not open PDF: ${e.message || e}`);
      return false;
    }
    if (token !== this.loadToken) { opened.task.destroy(); return false; }
    const anchor = this.doc ? this.scrollAnchor() : null;
    const scale = this.computeScale(opened.sizes[0]);
    const visible = anchor ? this.visiblePageNumbers().filter((n) => n <= opened.sizes.length) : [];
    const prerendered = new Map();
    await Promise.all(visible.map(async (n) => {
      const canvas = await this.drawCanvas(opened.sizes[n - 1].page, scale).catch(() => null);
      if (canvas) prerendered.set(n, canvas);
    }));
    if (token !== this.loadToken) { opened.task.destroy(); return false; }

    const oldTask = this.task;
    this.doc = opened.doc;
    this.task = opened.task;
    this.syncPages(opened.sizes);
    this.scale = scale;
    this.layoutPages();
    for (const [n, canvas] of prerendered) {
      const p = this.pages[n - 1];
      p.canvas.replaceWith(canvas);
      p.canvas = canvas;
      p.renderedScale = scale;
      this.renderTextLayer(p);
    }
    this.status.hidden = true;
    if (anchor) this.restoreAnchor(anchor);
    for (const p of this.pages) if (this.isNearView(p.el)) this.renderPage(p.num);
    this.updatePageInput();
    oldTask?.destroy();
    return true;
  }

  // Reuses existing page elements so their old bitmaps stay visible until replaced.
  syncPages(sizes) {
    for (const p of this.pages.splice(sizes.length)) {
      this.observer.unobserve(p.el);
      p.el.remove();
    }
    sizes.forEach((s, i) => {
      const existing = this.pages[i];
      if (existing) {
        existing.task?.cancel();
        existing.textTask?.cancel();
        Object.assign(existing, { page: s.page, width: s.width, height: s.height, renderedScale: 0, task: null, textFor: null });
        return;
      }
      const num = i + 1;
      const canvas = h('canvas', { class: 'pdf-canvas', 'aria-hidden': 'true' });
      const el = h('div', { class: 'pdf-page', dataset: { page: String(num) }, role: 'region', 'aria-label': `Page ${num}` }, canvas);
      el.addEventListener('dblclick', (e) => this.inverse(e, num));
      el.addEventListener('click', (e) => { if (e.metaKey || e.ctrlKey) this.inverse(e, num); });
      this.scroller.append(el);
      this.observer.observe(el);
      this.pages.push({ ...s, num, el, canvas, renderedScale: 0, task: null, textLayer: null, textFor: null });
    });
    this.pageCount.textContent = `/ ${sizes.length}`;
  }

  inverse(e, pageNum) {
    if (!this.onInverse) return;
    // Double-clicks inside the text layer select a word; only jump when nothing got selected.
    if (e.type === 'dblclick') window.getSelection()?.removeAllRanges();
    const r = this.pages[pageNum - 1].el.getBoundingClientRect();
    this.onInverse(pageNum, (e.clientX - r.left) / this.scale, (e.clientY - r.top) / this.scale);
  }

  // Point in the middle of the visible area, for "go to code" from the toolbar.
  viewCenter() {
    if (!this.pages.length) return null;
    const s = this.scroller.getBoundingClientRect();
    const cy = s.top + s.height / 2;
    const p = this.pages.find((pg) => {
      const r = pg.el.getBoundingClientRect();
      return r.top <= cy && r.bottom >= cy;
    }) || this.pages[this.currentPage() - 1];
    const r = p.el.getBoundingClientRect();
    return { page: p.num, x: p.width / 2, y: Math.max(0, Math.min(p.height, (cy - r.top) / this.scale)) };
  }

  computeScale(first = this.pages[0]) {
    if (typeof this.zoom === 'number') return this.zoom;
    if (!first) return 1;
    const availW = this.scroller.clientWidth - 32;
    const availH = this.scroller.clientHeight - 32;
    const w = availW / first.width;
    return Math.max(0.25, this.zoom === 'fit-page' ? Math.min(w, availH / first.height) : w);
  }

  layoutPages() {
    for (const p of this.pages) {
      p.el.style.width = `${Math.floor(p.width * this.scale)}px`;
      p.el.style.height = `${Math.floor(p.height * this.scale)}px`;
      // The text layer sizes itself from this variable, so zooming needs no text re-layout.
      p.el.style.setProperty('--total-scale-factor', String(this.scale));
    }
    this.zoomLabel.textContent = this.zoom === 'fit-width' ? 'Fit width' : this.zoom === 'fit-page' ? 'Fit page' : `${Math.round(this.scale * 100)}%`;
  }

  applyZoom(anchor = this.scrollAnchor()) {
    if (!this.pages.length) return;
    const scale = this.computeScale();
    if (Math.abs(scale - this.scale) < 0.001 && this.pages.every((p) => p.el.style.width)) return;
    this.scale = scale;
    this.layoutPages();
    for (const p of this.pages) p.renderedScale = 0;
    if (anchor) this.restoreAnchor(anchor);
    for (const p of this.pages) if (this.isNearView(p.el)) this.renderPage(p.num);
    this.updatePageInput();
  }

  isNearView(el) {
    const s = this.scroller.getBoundingClientRect();
    const r = el.getBoundingClientRect();
    return r.bottom > s.top - 600 && r.top < s.bottom + 600;
  }

  visiblePageNumbers() {
    const s = this.scroller.getBoundingClientRect();
    return this.pages.filter((p) => {
      const r = p.el.getBoundingClientRect();
      return r.bottom > s.top && r.top < s.bottom;
    }).map((p) => p.num);
  }

  setZoom(z) {
    this.zoom = z;
    this.applyZoom();
  }

  step(dir) {
    const cur = this.scale;
    const next = dir > 0 ? ZOOM_STEPS.find((z) => z > cur + 0.01) : [...ZOOM_STEPS].reverse().find((z) => z < cur - 0.01);
    if (next) this.setZoom(next);
  }

  setInvert(on, fromUser = false) {
    this.invert = on;
    this.el.classList.toggle('is-inverted', on);
    this.bar?.querySelector('.pdf-invert-btn')?.setAttribute('aria-pressed', String(on));
    if (fromUser) this.onInvert?.(on);
  }

  async drawCanvas(page, scale, register) {
    const ratio = window.devicePixelRatio || 1;
    const vp = page.getViewport({ scale: scale * ratio });
    const canvas = document.createElement('canvas');
    canvas.width = Math.floor(vp.width);
    canvas.height = Math.floor(vp.height);
    canvas.className = 'pdf-canvas';
    canvas.setAttribute('aria-hidden', 'true');
    const task = page.render({ canvasContext: canvas.getContext('2d'), canvas, viewport: vp });
    register?.(task);
    await task.promise;
    return canvas;
  }

  async renderPage(num) {
    const p = this.pages[num - 1];
    if (!p || p.renderedScale === this.scale) return;
    const scale = this.scale;
    const page = p.page;
    p.renderedScale = scale;
    p.task?.cancel();
    try {
      // Off-screen first so the old bitmap stays visible until the new one is ready.
      const canvas = await this.drawCanvas(page, scale, (t) => { p.task = t; });
      if (p.renderedScale !== scale || p.page !== page) return;
      p.canvas.replaceWith(canvas);
      p.canvas = canvas;
      this.renderTextLayer(p);
    } catch (e) {
      if (e?.name !== 'RenderingCancelledException' && p.page === page) p.renderedScale = 0;
    }
  }

  renderTextLayer(p) {
    if (p.textFor === p.page) return;
    p.textFor = p.page;
    p.textTask?.cancel();
    const container = h('div', { class: 'textLayer' });
    const task = new pdfjs.TextLayer({ textContentSource: p.page.streamTextContent(), container, viewport: p.page.getViewport({ scale: 1 }) });
    p.textTask = task;
    const page = p.page;
    task.render().then(() => {
      if (p.page !== page) return;
      if (p.textLayer) p.textLayer.replaceWith(container); else p.el.append(container);
      p.textLayer = container;
    }).catch(() => { if (p.page === page) p.textFor = null; });
  }

  currentPage() {
    const top = this.scroller.scrollTop + this.scroller.clientHeight / 3;
    for (let i = 0; i < this.pages.length; i++) {
      const el = this.pages[i].el;
      if (el.offsetTop + el.offsetHeight > top) return i + 1;
    }
    return this.pages.length || 1;
  }

  updatePageInput() {
    if (document.activeElement !== this.pageInput) this.pageInput.value = this.pages.length ? String(this.currentPage()) : '';
  }

  goToPage(n) {
    if (!this.pages.length || !Number.isFinite(n)) return;
    const idx = Math.min(Math.max(1, Math.round(n)), this.pages.length) - 1;
    this.scroller.scrollTop = this.pages[idx].el.offsetTop - 8;
    this.updatePageInput();
  }

  // Scroll position as page + fraction so it survives recompiles and zoom changes.
  scrollAnchor() {
    if (!this.pages.length) return null;
    const page = this.currentPage();
    const el = this.pages[page - 1].el;
    const offset = (this.scroller.scrollTop - el.offsetTop) / (el.offsetHeight || 1);
    return { page, offset, left: this.scroller.scrollLeft };
  }

  restoreAnchor(a) {
    const p = this.pages[Math.min(a.page, this.pages.length) - 1];
    if (!p) return;
    this.scroller.scrollTop = p.el.offsetTop + a.offset * p.el.offsetHeight;
    this.scroller.scrollLeft = a.left;
  }

  // pos: {page, x, y, w, h}; y is the baseline, as SyncTeX reports it.
  highlight({ page, x, y, w, h: hgt }) {
    const p = this.pages[page - 1];
    if (!p) return;
    const s = this.scale;
    const height = hgt || 12;
    const mark = h('div', { class: 'pdf-sync-mark', style: {
      left: `${x * s}px`, top: `${(y - height) * s}px`, width: `${Math.max(w || 200, 20) * s}px`, height: `${Math.max(height, 8) * s}px`,
    } });
    for (const old of this.scroller.querySelectorAll('.pdf-sync-mark')) old.remove();
    p.el.append(mark);
    this.scroller.scrollTop = p.el.offsetTop + (y - height) * s - this.scroller.clientHeight / 3;
    setTimeout(() => mark.remove(), 2500);
  }

  // Same actions as the secondary toolbar controls, for panes too narrow to show them.
  overflowMenuItems() {
    const page = this.pages.length ? `Page ${this.currentPage()} of ${this.pages.length}` : 'No pages';
    return [
      { heading: page },
      { label: 'Previous page', disabled: !this.pages.length, onSelect: () => this.goToPage(this.currentPage() - 1) },
      { label: 'Next page', disabled: !this.pages.length, onSelect: () => this.goToPage(this.currentPage() + 1) },
      ...(this.onSyncBackward || this.onSyncForward ? ['separator'] : []),
      ...(this.onSyncBackward ? [{ label: 'Go to code location of the visible PDF', onSelect: () => this.onSyncBackward() }] : []),
      ...(this.onSyncForward ? [{ label: 'Go to PDF location of the cursor', onSelect: () => this.onSyncForward() }] : []),
      { heading: `Zoom (${this.zoomLabel.textContent})` },
      { label: 'Zoom in', onSelect: () => this.step(1) },
      { label: 'Zoom out', onSelect: () => this.step(-1) },
      ...this.zoomMenuItems(),
      'separator',
      { label: 'Dark PDF', checked: this.invert, onSelect: () => this.setInvert(!this.invert, true) },
      ...(this.onDownload ? [{ label: 'Download PDF', onSelect: () => this.onDownload() }] : []),
    ];
  }

  zoomMenuItems() {
    return [
      { label: 'Fit width', checked: this.zoom === 'fit-width', radio: true, onSelect: () => this.setZoom('fit-width') },
      { label: 'Fit page', checked: this.zoom === 'fit-page', radio: true, onSelect: () => this.setZoom('fit-page') },
      'separator',
      ...[0.5, 0.75, 1, 1.25, 1.5, 2, 3].map((z) => ({ label: `${z * 100}%`, checked: this.zoom === z, radio: true, onSelect: () => this.setZoom(z) })),
    ];
  }

  destroy() {
    // Bumping the token makes any load() still awaiting pdf.js drop its result.
    this.loadToken += 1;
    this.observer.disconnect();
    this.resizeObs.disconnect();
    for (const p of this.pages) {
      p.task?.cancel();
      p.textTask?.cancel();
    }
    this.pages = [];
    this.task?.destroy();
    this.task = null;
    this.doc = null;
  }
}
