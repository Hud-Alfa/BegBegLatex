import { h, icon, clear, nextId } from '../ui/dom.js';
import { closeMenus } from '../ui/overlay.js';
import { compileSettingsForm } from './dialogs.js';
import { statusLabel, formatDuration, sparklinePoints, errorCount } from '../lib/compile-status.js';

const SVG_NS = 'http://www.w3.org/2000/svg';

function sparkline(values) {
  const w = 160;
  const hgt = 32;
  const svg = document.createElementNS(SVG_NS, 'svg');
  svg.setAttribute('viewBox', `0 0 ${w} ${hgt}`);
  svg.setAttribute('width', String(w));
  svg.setAttribute('height', String(hgt));
  svg.setAttribute('class', 'sparkline');
  svg.setAttribute('preserveAspectRatio', 'none');
  svg.setAttribute('aria-hidden', 'true');
  const line = document.createElementNS(SVG_NS, 'polyline');
  line.setAttribute('points', sparklinePoints(values, w, hgt));
  svg.append(line);
  return svg;
}

// Recompile split button, status pill and logs toggle; lives in the PDF toolbar.
export class CompileControls {
  constructor({ mod, onRecompile, onStop, onOpenOptions, onToggleLogs }) {
    this.mod = mod;
    this.running = false;
    this.mainBtn = h('button', { type: 'button', class: 'btn btn-primary btn-sm compile-main', onclick: () => (this.running ? onStop() : onRecompile()) },
      icon('refresh'), h('span', { class: 'compile-label' }, 'Recompile'));
    this.moreBtn = h('button', {
      type: 'button', class: 'btn btn-primary btn-sm compile-more', 'aria-label': 'Compile options and history', 'aria-haspopup': 'dialog', 'aria-expanded': 'false',
      onclick: (e) => onOpenOptions(e.currentTarget),
    }, icon('chevronDown'));
    this.pill = h('span', { class: 'status-pill', role: 'status', 'aria-live': 'polite', dataset: { tone: 'muted' } });
    this.badges = h('span', { class: 'log-badges' });
    this.logsBtn = h('button', { type: 'button', class: 'btn btn-ghost btn-sm logs-btn', 'aria-pressed': 'false', onclick: () => onToggleLogs() },
      icon('outline'), h('span', {}, 'Logs'), this.badges);
    this.el = [h('div', { class: 'compile-group' }, this.mainBtn, this.moreBtn), this.pill, this.logsBtn];
  }

  // elapsedMs: how long the current compile has run, shown once it is long enough to matter.
  update(s, entries, { elapsedMs = null } = {}) {
    this.running = s.state === 'running';
    const label = this.mainBtn.querySelector('.compile-label');
    clear(this.mainBtn).append(icon(this.running ? 'stop' : 'refresh'), label);
    label.textContent = this.running ? 'Stop' : 'Recompile';
    const tip = this.running ? 'Stop compiling' : `Recompile from scratch (${this.mod}+Enter)`;
    this.mainBtn.setAttribute('aria-label', tip);
    this.mainBtn.title = tip;
    this.mainBtn.classList.toggle('is-running', this.running);

    const { text, tone } = statusLabel(s);
    const busy = tone === 'busy';
    // Element.append would print a null child as the text "null".
    clear(this.pill).append(...[busy ? h('span', { class: 'spinner spinner-sm', 'aria-hidden': 'true' }) : h('span', { class: 'status-dot', 'aria-hidden': 'true' }),
      h('span', {}, text),
      !busy && s.durationMs != null ? h('span', { class: 'status-time' }, formatDuration(s.durationMs)) : null,
      busy && elapsedMs >= 5000 ? h('span', { class: 'status-time' }, formatDuration(Math.floor(elapsedMs / 1000) * 1000)) : null].filter(Boolean));
    this.pill.dataset.tone = tone;
    this.pill.title = busy && elapsedMs != null ? `${text} for ${formatDuration(Math.floor(elapsedMs / 1000) * 1000)}`
      : s.durationMs != null ? `Last compile took ${formatDuration(s.durationMs)}` : text;

    clear(this.badges);
    const c = { error: 0, warning: 0, badbox: 0 };
    for (const e of entries || []) if (e.level in c) c[e.level] += 1;
    if (!entries && s.counts) { c.error = errorCount(s); c.warning = s.counts.warnings || 0; }
    if (c.error) this.badges.append(h('span', { class: 'badge badge-error' }, String(c.error)));
    if (c.warning) this.badges.append(h('span', { class: 'badge badge-warning' }, String(c.warning)));
    if (c.badbox) this.badges.append(h('span', { class: 'badge badge-muted' }, String(c.badbox)));
    this.logsBtn.setAttribute('aria-label', `Logs: ${c.error} errors, ${c.warning} warnings, ${c.badbox} bad boxes`);
  }

  setLogsPressed(on) {
    this.logsBtn.setAttribute('aria-pressed', String(on));
  }
}

let openPopover = null;

export function closePopover() {
  openPopover?.close();
}

// Non-modal popover anchored to a button. Escape or a click outside closes it and returns focus.
export function popover(anchor, { label, content, align = 'end' }) {
  closePopover();
  closeMenus();
  const titleId = nextId('pop');
  const el = h('div', { class: 'popover', role: 'dialog', 'aria-labelledby': titleId },
    h('h2', { id: titleId, class: 'sr-only' }, label), content);
  document.body.append(el);
  const r = anchor.getBoundingClientRect();
  const w = el.offsetWidth;
  el.style.left = `${align === 'end' ? Math.max(8, r.right - w) : Math.min(r.left, window.innerWidth - w - 8)}px`;
  el.style.top = `${r.bottom + 4}px`;
  el.style.maxHeight = `${window.innerHeight - r.bottom - 16}px`;
  anchor.setAttribute('aria-expanded', 'true');
  const outside = (e) => { if (!el.contains(e.target) && !anchor.contains(e.target)) close(); };
  const onKey = (e) => { if (e.key === 'Escape') { e.preventDefault(); close(); anchor.focus(); } };
  function close() {
    if (openPopover !== handle) return;
    openPopover = null;
    document.removeEventListener('mousedown', outside, true);
    el.removeEventListener('keydown', onKey);
    anchor.setAttribute('aria-expanded', 'false');
    el.remove();
  }
  setTimeout(() => document.addEventListener('mousedown', outside, true), 0);
  el.addEventListener('keydown', onKey);
  const handle = { el, close };
  openPopover = handle;
  el.querySelector('input, select, button')?.focus();
  return handle;
}

export function compilePopoverContent({ state, prefs, project, info, onPrefs, onProject, onStop, onFullCompile }) {
  const durations = state.history.map((x) => x.ms);
  const recent = state.history.slice(-6).reverse();
  const timing = h('section', { class: 'pop-section', 'aria-label': 'Compile times' },
    h('h3', { class: 'menu-heading' }, 'Compile times'),
    durations.length
      ? h('div', { class: 'compile-timing' },
        h('div', { class: 'compile-timing-head' },
          h('span', {}, 'Last ', h('strong', {}, formatDuration(state.durationMs))),
          h('span', { class: 'muted' }, `avg ${formatDuration(durations.reduce((a, b) => a + b, 0) / durations.length)}`)),
        sparkline(durations),
        h('ol', { class: 'compile-history', 'aria-label': 'Recent compiles, newest first' }, recent.map((x) => h('li', {},
          h('span', { class: `status-dot tone-${x.ok ? 'ok' : 'error'}`, 'aria-hidden': 'true' }),
          h('span', {}, x.phase ? `${x.phase} pass` : 'compile'),
          h('span', { class: 'muted' }, x.ok ? '' : 'errors'),
          h('span', { class: 'compile-history-ms' }, formatDuration(x.ms))))))
      : h('p', { class: 'muted pop-empty' }, 'No compiles yet in this session.'));
  return h('div', { class: 'compile-popover' },
    h('section', { class: 'pop-section' },
      h('h3', { class: 'menu-heading' }, 'Compile settings'),
      compileSettingsForm({ prefs, project, info, onPrefs, onProject, compact: true })),
    timing,
    h('div', { class: 'pop-actions' },
      h('button', { type: 'button', class: 'btn btn-sm', disabled: state.state !== 'running', onclick: onStop }, 'Stop compilation'),
      h('button', { type: 'button', class: 'btn btn-sm', onclick: onFullCompile }, 'Recompile from scratch')));
}

const ENGINE_DONE = new Set(['ready', 'installed', 'done', 'idle']);

// Info banner over the PDF while a first compile fetches packages (no progress is reported).
export function noticeBanner(text) {
  return h('div', { class: 'engine-banner', role: 'status' },
    h('span', { class: 'spinner spinner-sm', 'aria-hidden': 'true' }),
    h('div', { class: 'engine-text' }, h('strong', {}, text)));
}

// Banner over the PDF while Tectonic is downloaded on the first compile.
export function engineBanner(ev) {
  if (!ev || ENGINE_DONE.has(ev.state)) return null;
  const failed = ev.state === 'error' || ev.state === 'failed';
  const pct = typeof ev.progress === 'number' ? Math.round(Math.max(0, Math.min(1, ev.progress)) * 100) : null;
  const label = ev.message || (failed ? 'Could not install the TeX engine' : 'Installing the TeX engine');
  return h('div', { class: `engine-banner ${failed ? 'is-error' : ''}`, role: failed ? 'alert' : 'status' },
    failed ? icon('error') : h('span', { class: 'spinner spinner-sm', 'aria-hidden': 'true' }),
    h('div', { class: 'engine-text' },
      h('strong', {}, label),
      h('span', { class: 'muted' }, failed
        ? 'Check the internet connection and press Recompile to try again.'
        : 'First compile only: Tectonic is downloaded once, then packages are fetched as documents need them.')),
    pct != null && !failed
      ? h('progress', { class: 'engine-progress', max: '100', value: String(pct), 'aria-label': 'Download progress' }, `${pct}%`)
      : null,
    pct != null && !failed ? h('span', { class: 'engine-pct' }, `${pct}%`) : null);
}
