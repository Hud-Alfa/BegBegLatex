import { h, iconButton, clear } from '../ui/dom.js';
import { stateView } from '../ui/overlay.js';

export class OutlinePanel {
  constructor({ onJump }) {
    this.onJump = onJump;
    this.collapsed = false;
    this.items = [];
    this.list = h('ul', { class: 'outline-list' });
    this.toggleBtn = iconButton('chevronDown', 'Collapse outline', () => this.toggle(), { 'aria-expanded': 'true' });
    this.body = h('div', { class: 'outline-body' }, this.list);
    this.el = h('section', { class: 'outline', 'aria-label': 'File outline' },
      h('div', { class: 'panel-header' }, this.toggleBtn, h('h2', { class: 'panel-title' }, 'File outline')),
      this.body,
    );
    this.render();
  }

  toggle() {
    this.collapsed = !this.collapsed;
    this.body.hidden = this.collapsed;
    this.el.classList.toggle('is-collapsed', this.collapsed);
    this.toggleBtn.setAttribute('aria-expanded', String(!this.collapsed));
    this.toggleBtn.setAttribute('aria-label', this.collapsed ? 'Expand outline' : 'Collapse outline');
    this.toggleBtn.title = this.toggleBtn.getAttribute('aria-label');
  }

  setItems(items) {
    this.items = items;
    this.render();
  }

  render() {
    clear(this.list);
    if (!this.items.length) {
      clear(this.body).append(stateView('empty', 'No sections found. Add \\section{...} to build an outline.'));
      return;
    }
    const minLevel = Math.min(...this.items.map((i) => i.level));
    for (const it of this.items) {
      this.list.append(h('li', {},
        h('button', {
          type: 'button',
          class: 'outline-item',
          style: { paddingLeft: `calc(var(--space-2) + ${it.level - minLevel} * var(--space-3))` },
          title: `${it.file}:${it.line}`,
          onclick: () => this.onJump(it.file, it.line),
        }, it.title || '(untitled)')));
    }
    clear(this.body).append(this.list);
  }
}
