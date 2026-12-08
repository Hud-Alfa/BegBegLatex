import { h, icon, button, clear } from '../ui/dom.js';
import { stateView } from '../ui/overlay.js';

const LEVELS = [
  ['error', 'Errors'],
  ['warning', 'Warnings'],
  ['badbox', 'Bad boxes'],
  ['info', 'Info'],
];

export function countEntries(entries = []) {
  const c = { error: 0, warning: 0, badbox: 0, info: 0 };
  for (const e of entries) c[e.level] = (c[e.level] || 0) + 1;
  return c;
}

// Compile log view: grouped entries and the raw log.
export class LogsPanel {
  constructor({ onJump, onClose }) {
    this.onJump = onJump;
    this.showRaw = false;
    this.result = null;
    this.content = h('div', { class: 'logs-content' });
    this.rawToggle = button('Raw log', () => { this.showRaw = !this.showRaw; this.render(); }, { variant: 'ghost', class: 'btn-sm', 'aria-pressed': 'false' });
    this.el = h('section', { class: 'logs-panel', 'aria-label': 'Logs and errors' },
      h('div', { class: 'panel-header' },
        h('h2', { class: 'panel-title' }, 'Logs and errors'),
        h('div', { class: 'panel-actions' }, this.rawToggle, button('Back to PDF', onClose, { variant: 'ghost', class: 'btn-sm' })),
      ),
      this.content,
    );
    this.render();
  }

  setResult(result) {
    this.result = result;
    this.render();
  }

  render() {
    clear(this.content);
    this.rawToggle.setAttribute('aria-pressed', String(this.showRaw));
    const r = this.result;
    if (!r) {
      this.content.append(stateView('empty', 'No compile has run yet.'));
      return;
    }
    if (this.showRaw) {
      this.content.append(h('pre', { class: 'raw-log', tabindex: '0', 'aria-label': 'Raw compile log' }, r.log || 'The log is empty.'));
      return;
    }
    const entries = r.entries || [];
    if (!entries.length) {
      this.content.append(stateView('empty', r.ok ? 'No errors or warnings.' : 'The compile failed without parsed errors. Open the raw log for details.'));
      return;
    }
    for (const [level, title] of LEVELS) {
      const list = entries.filter((e) => e.level === level);
      if (!list.length) continue;
      this.content.append(h('h3', { class: `logs-group-title level-${level}` }, `${title} (${list.length})`));
      this.content.append(h('ul', { class: 'logs-list' }, list.map((e) => h('li', {},
        h('button', {
          type: 'button',
          class: `log-entry level-${level}`,
          disabled: !e.file,
          onclick: () => e.file && this.onJump(e.file, e.line || 1),
        },
        icon(level === 'error' ? 'error' : level === 'warning' ? 'warning' : 'info'),
        h('span', { class: 'log-message' }, e.message),
        e.file ? h('span', { class: 'log-location' }, `${e.file}${e.line ? `:${e.line}` : ''}`) : null)))));
    }
  }
}
