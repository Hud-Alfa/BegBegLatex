import { diffLines } from 'diff';
import { h, button, clear, formatDate, errorMessage } from '../ui/dom.js';
import { stateView, confirmDialog, promptDialog, toast, toastError } from '../ui/overlay.js';

export function diffStats(oldText, newText) {
  let added = 0;
  let removed = 0;
  for (const part of diffLines(oldText, newText)) {
    if (part.added) added += part.count;
    else if (part.removed) removed += part.count;
  }
  return { added, removed };
}

function renderDiff(oldText, newText) {
  const rows = [];
  let oldLine = 1;
  let newLine = 1;
  for (const part of diffLines(oldText, newText)) {
    const lines = part.value.replace(/\n$/, '').split('\n');
    const kind = part.added ? 'add' : part.removed ? 'del' : 'ctx';
    // Long unchanged stretches are collapsed to keep the diff readable.
    if (kind === 'ctx' && lines.length > 8) {
      const head = lines.slice(0, 3);
      const tail = lines.slice(-3);
      head.forEach((l, i) => rows.push([kind, oldLine + i, newLine + i, l]));
      rows.push(['skip', '', '', `${lines.length - 6} unchanged lines`]);
      tail.forEach((l, i) => rows.push([kind, oldLine + lines.length - 3 + i, newLine + lines.length - 3 + i, l]));
    } else {
      for (const [i, l] of lines.entries()) {
        rows.push([kind, kind === 'add' ? '' : oldLine + i, kind === 'del' ? '' : newLine + i, l]);
      }
    }
    if (kind !== 'add') oldLine += lines.length;
    if (kind !== 'del') newLine += lines.length;
  }
  return h('table', { class: 'diff' },
    h('caption', { class: 'sr-only' }, 'Differences between snapshot and current version'),
    h('tbody', {}, rows.map(([kind, a, b, text]) => h('tr', { class: `diff-${kind}` },
      h('td', { class: 'diff-num' }, String(a)),
      h('td', { class: 'diff-num' }, String(b)),
      h('td', { class: 'diff-sign', 'aria-label': kind === 'add' ? 'added' : kind === 'del' ? 'removed' : null }, kind === 'add' ? '+' : kind === 'del' ? '-' : ''),
      h('td', { class: 'diff-text' }, text)))));
}

// ctx: {api, projectId, currentFiles() -> Promise<{path:text}>, beforeSnapshot() -> Promise<boolean>, onRestored()}
export class HistoryPanel {
  constructor(ctx) {
    this.ctx = ctx;
    this.entries = null;
    this.selected = null;
    this.snapFiles = null;
    this.diffFile = null;
    this.list = h('div', { class: 'history-list' });
    this.detail = h('div', { class: 'history-detail' });
    this.el = h('section', { class: 'side-panel history-panel', 'aria-label': 'History' },
      h('div', { class: 'panel-header' },
        h('h2', { class: 'panel-title' }, 'History'),
        h('div', { class: 'panel-actions' }, button('Label current version', () => this.labelVersion(), { variant: 'secondary', class: 'btn-sm' }))),
      this.list,
      this.detail,
    );
  }

  async refresh() {
    clear(this.list).append(stateView('loading', 'Loading history'));
    try {
      this.entries = await this.ctx.api.history.list(this.ctx.projectId);
      this.renderList();
    } catch (e) {
      clear(this.list).append(stateView('error', `Could not load history: ${errorMessage(e)}`, button('Retry', () => this.refresh())));
    }
  }

  renderList() {
    clear(this.list);
    if (!this.entries.length) {
      this.list.append(stateView('empty', 'No snapshots yet. Label the current version to create one.'));
      return;
    }
    const ul = h('ul', { class: 'history-entries' });
    for (const e of this.entries) {
      ul.append(h('li', {},
        h('button', {
          type: 'button',
          class: `history-entry ${this.selected === e.id ? 'is-selected' : ''}`,
          'aria-pressed': String(this.selected === e.id),
          onclick: () => this.select(e),
        },
        h('span', { class: 'history-meta' },
          h('span', { class: 'history-label' }, e.label || (e.auto ? 'Automatic snapshot' : 'Snapshot')),
          h('span', { class: 'history-date' }, formatDate(e.createdAt))),
        h('span', { class: `badge ${e.auto ? 'badge-muted' : ''}`, title: e.auto ? 'Taken automatically' : 'Created by you' }, e.auto ? 'Auto' : 'Manual'))));
    }
    this.list.append(ul);
  }

  async labelVersion() {
    const label = await promptDialog({ title: 'Label current version', label: 'Label', placeholder: 'e.g. Submitted draft', confirmText: 'Create snapshot' });
    if (!label) return;
    try {
      await this.ctx.beforeSnapshot?.();
      await this.ctx.api.history.snapshot(this.ctx.projectId, label);
      toast('Snapshot created', 'success');
      this.refresh();
    } catch (e) {
      toastError('Could not create snapshot', e);
    }
  }

  async select(entry) {
    this.selected = entry.id;
    this.diffFile = null;
    this.renderList();
    clear(this.detail).append(stateView('loading', 'Loading snapshot'));
    try {
      const [snap, current] = await Promise.all([this.ctx.api.history.files(this.ctx.projectId, entry.id), this.ctx.currentFiles()]);
      this.snapFiles = snap;
      this.current = current;
      this.renderDetail(entry);
    } catch (e) {
      clear(this.detail).append(stateView('error', `Could not load snapshot: ${errorMessage(e)}`));
    }
  }

  renderDetail(entry) {
    clear(this.detail);
    const paths = [...new Set([...Object.keys(this.snapFiles), ...Object.keys(this.current)])].sort();
    const rows = paths.map((p) => {
      const a = this.snapFiles[p];
      const b = this.current[p];
      let status = 'unchanged';
      if (a == null) status = 'added since';
      else if (b == null) status = 'deleted since';
      else if (a !== b) status = 'changed';
      return { p, status, stats: a != null && b != null && a !== b ? diffStats(a, b) : null };
    });
    const changed = rows.filter((r) => r.status !== 'unchanged');
    this.detail.append(h('div', { class: 'history-detail-head' },
      h('h3', { class: 'review-section-title' }, `Compared with current version (${changed.length} files differ)`),
      button('Restore this version', () => this.restore(entry), { variant: 'danger', class: 'btn-sm' })));
    if (!changed.length) {
      this.detail.append(stateView('empty', 'This snapshot matches the current files.'));
      return;
    }
    const ul = h('ul', { class: 'history-files' });
    for (const r of changed) {
      ul.append(h('li', {}, h('button', {
        type: 'button', class: `history-file ${this.diffFile === r.p ? 'is-selected' : ''}`,
        'aria-pressed': String(this.diffFile === r.p),
        onclick: () => { this.diffFile = r.p; this.renderDetail(entry); },
      }, h('span', { class: 'history-file-name' }, r.p),
      h('span', { class: 'history-file-status' }, r.stats ? `+${r.stats.added} -${r.stats.removed}` : r.status))));
    }
    this.detail.append(ul);
    if (this.diffFile) {
      this.detail.append(h('div', { class: 'diff-wrap', tabindex: '0', 'aria-label': `Diff of ${this.diffFile}` },
        renderDiff(this.snapFiles[this.diffFile] ?? '', this.current[this.diffFile] ?? '')));
    }
  }

  async restore(entry) {
    const ok = await confirmDialog({
      title: 'Restore this version?',
      message: `Files will be replaced with the snapshot from ${formatDate(entry.createdAt)}. BegBegLatex keeps a snapshot of the current state so you can go back.`,
      confirmText: 'Restore', danger: true,
    });
    if (!ok) return;
    try {
      // A pending edit saved after the restore would overwrite the restored file.
      if (await this.ctx.beforeSnapshot?.() === false) throw { message: 'Some edits are not saved yet. Try again once they are.' };
      await this.ctx.api.history.restore(this.ctx.projectId, entry.id);
      toast('Version restored', 'success');
      await this.ctx.onRestored();
      this.refresh();
      clear(this.detail);
    } catch (e) {
      toastError('Restore failed', e);
    }
  }
}
