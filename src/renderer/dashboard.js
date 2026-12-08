import { h, button, iconButton, clear, relativeTime, formatDate, errorMessage, nextId } from './ui/dom.js';
import { openDialog, confirmDialog, promptDialog, openMenu, stateView, toast, toastError } from './ui/overlay.js';
import { TEMPLATES } from './lib/latex-data.js';
import { downloadBlob } from './api/client.js';

const validName = (v) => (v.length > 120 ? 'Keep the name under 120 characters.' : /[\\/:*?"<>|]/.test(v) ? 'The name cannot contain \\ / : * ? " < > |' : null);

export class Dashboard {
  constructor({ api, onOpen, onSettings, onQuit }) {
    this.api = api;
    this.onOpen = onOpen;
    this.projects = null;
    this.query = '';
    this.sort = localStorage.getItem('dash.sort') || 'updated';
    this.listEl = h('div', { class: 'dash-list' });
    this.search = h('input', { type: 'search', class: 'input', placeholder: 'Search projects', 'aria-label': 'Search projects' });
    this.search.addEventListener('input', () => { this.query = this.search.value.trim().toLowerCase(); this.renderList(); });
    const sortId = nextId('sort');
    this.sortSel = h('select', { id: sortId, class: 'input', onchange: (e) => { this.sort = e.target.value; localStorage.setItem('dash.sort', this.sort); this.renderList(); } },
      h('option', { value: 'updated', selected: this.sort === 'updated' }, 'Last modified'),
      h('option', { value: 'name', selected: this.sort === 'name' }, 'Name'));
    const newBtn = button('New project', () => this.newProject(), { variant: 'primary', iconName: 'filePlus' });
    this.el = h('div', { class: 'dashboard' },
      h('header', { class: 'dash-header' },
        h('h1', { class: 'brand' }, 'BegBegLatex'),
        h('div', { class: 'dash-header-actions' },
          iconButton('settings', 'Settings', onSettings),
          button('Quit', onQuit, { variant: 'ghost', class: 'btn-sm' }),
        )),
      h('main', { class: 'dash-main' },
        h('div', { class: 'dash-title-row' },
          h('h2', { class: 'dash-title' }, 'Projects'),
          h('div', { class: 'dash-actions' },
            button('Open folder', () => this.openFolder(), { iconName: 'folder' }),
            button('Import zip', () => this.importZip(), { iconName: 'upload' }),
            newBtn)),
        h('div', { class: 'dash-filters' }, this.search, h('label', { for: sortId, class: 'field-label inline' }, 'Sort by'), this.sortSel),
        this.listEl));
  }

  async wrap(fn, errPrefix) {
    try {
      const res = await fn();
      if (res?.skipped?.length) toast(`Skipped ${res.skipped.length} unsafe or unsupported entr${res.skipped.length === 1 ? 'y' : 'ies'}: ${res.skipped.slice(0, 3).join(', ')}${res.skipped.length > 3 ? ', ...' : ''}`, 'info', 8000);
      await this.refresh();
      if (res && res.id) this.onOpen(res.id);
    } catch (e) {
      toastError(errPrefix, e);
    }
  }

  async refresh() {
    if (!this.projects) clear(this.listEl).append(stateView('loading', 'Loading projects'));
    try {
      this.projects = await this.api.projects.list();
      this.renderList();
    } catch (e) {
      clear(this.listEl).append(stateView('error', `Could not load projects: ${errorMessage(e)}`, button('Retry', () => this.refresh())));
    }
  }

  renderList() {
    if (!this.projects) return;
    clear(this.listEl);
    if (!this.projects.length) {
      this.listEl.append(stateView('empty', 'No projects yet. Create one from a template, open an existing folder or import a zip.',
        button('New project', () => this.newProject(), { variant: 'primary' })));
      return;
    }
    let list = this.projects.filter((p) => !this.query || p.name.toLowerCase().includes(this.query));
    list = list.sort((a, b) => (this.sort === 'name' ? a.name.localeCompare(b.name) : String(b.updatedAt).localeCompare(String(a.updatedAt))));
    if (!list.length) {
      this.listEl.append(stateView('empty', `No projects match “${this.query}”.`));
      return;
    }
    const table = h('table', { class: 'data-table projects-table' },
      h('caption', { class: 'sr-only' }, 'Projects'),
      h('thead', {}, h('tr', {}, h('th', { scope: 'col' }, 'Name'), h('th', { scope: 'col' }, 'Last modified'), h('th', { scope: 'col' }, h('span', { class: 'sr-only' }, 'Actions')))),
      h('tbody', {}, list.map((p) => h('tr', {},
        h('td', {}, h('button', { type: 'button', class: 'link-button project-name', onclick: () => this.onOpen(p.id) }, p.name),
          h('span', { class: 'project-path' }, p.path || '')),
        h('td', { title: formatDate(p.updatedAt) }, relativeTime(p.updatedAt)),
        h('td', { class: 'row-actions' },
          iconButton('download', `Export ${p.name} as zip`, () => this.exportZip(p)),
          iconButton('more', `More actions for ${p.name}`, (e) => this.actions(p, e.currentTarget), { 'aria-haspopup': 'menu' }))))));
    this.listEl.append(h('div', { class: 'table-wrap' }, table));
  }

  actions(p, anchor) {
    openMenu(anchor, [
      { label: 'Open', onSelect: () => this.onOpen(p.id) },
      { label: 'Rename', onSelect: () => this.rename(p) },
      { label: 'Duplicate', onSelect: () => this.wrap(() => this.api.projects.duplicate(p.id).then(() => null), 'Duplicate failed') },
      { label: 'Export as zip', onSelect: () => this.exportZip(p) },
      { label: 'Copy folder path', onSelect: () => navigator.clipboard.writeText(p.path || '').then(() => toast('Path copied', 'success'), () => toast(p.path || '', 'info', 8000)) },
      'separator',
      { label: 'Delete', onSelect: () => this.remove(p) },
    ], { align: 'end' });
  }

  async exportZip(p) {
    let blob;
    try {
      blob = await this.api.projects.exportZip(p.id);
    } catch (e) {
      toastError('Could not export the project', e);
      return;
    }
    if (!blob) { toast('Export is not available in mock mode.', 'info'); return; }
    downloadBlob(blob, `${p.name}.zip`);
  }

  importZip() {
    const input = h('input', { type: 'file', accept: '.zip,application/zip', hidden: true });
    input.addEventListener('change', () => {
      const file = input.files?.[0];
      input.remove();
      if (file) this.wrap(() => this.api.projects.importZip(file), 'Import failed');
    });
    document.body.append(input);
    input.click();
  }

  // Browsers have no native folder picker that reveals a path, so the user types or pastes it.
  async openFolder() {
    const path = await promptDialog({
      title: 'Open folder',
      label: 'Absolute path of a folder with your LaTeX project',
      placeholder: '/Users/you/Documents/thesis',
      confirmText: 'Open',
      validate: (v) => (/^(\/|~\/|[A-Za-z]:[\\/])/.test(v) ? null : 'Enter a full path, for example /Users/you/Documents/thesis.'),
    });
    if (path) await this.wrap(() => this.api.projects.openFolder(path), 'Could not open folder');
  }

  async rename(p) {
    const name = await promptDialog({ title: 'Rename project', label: 'Project name', value: p.name, confirmText: 'Rename', validate: validName });
    if (!name || name === p.name) return;
    try {
      await this.api.projects.rename(p.id, name);
      await this.refresh();
    } catch (e) {
      toastError('Rename failed', e);
    }
  }

  async remove(p) {
    const ok = await confirmDialog({ title: `Delete “${p.name}”?`, message: 'The project folder is moved to the trash. You can restore it from there.', confirmText: 'Move to trash', danger: true });
    if (!ok) return;
    try {
      await this.api.projects.remove(p.id);
      toast('Project moved to trash', 'success');
      await this.refresh();
    } catch (e) {
      toastError('Delete failed', e);
    }
  }

  newProject() {
    let chosen = 'article';
    const nameId = nextId('pname');
    const nameInput = h('input', { id: nameId, class: 'input', type: 'text', value: 'Untitled project', autocomplete: 'off' });
    const err = h('p', { class: 'field-error', role: 'alert' });
    const gallery = h('div', { class: 'template-grid', role: 'radiogroup', 'aria-label': 'Template' });
    const renderGallery = () => {
      clear(gallery);
      for (const t of TEMPLATES) {
        const selected = t.id === chosen;
        gallery.append(h('button', {
          type: 'button', role: 'radio', class: `template-card ${selected ? 'is-selected' : ''}`, 'aria-checked': String(selected), tabindex: selected ? '0' : '-1',
          onclick: () => { chosen = t.id; renderGallery(); gallery.querySelector('[aria-checked="true"]').focus(); },
          onkeydown: (e) => {
            const i = TEMPLATES.findIndex((x) => x.id === chosen);
            const delta = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 }[e.key];
            if (!delta) return;
            e.preventDefault();
            chosen = TEMPLATES[(i + delta + TEMPLATES.length) % TEMPLATES.length].id;
            renderGallery();
            gallery.querySelector('[aria-checked="true"]').focus();
          },
        }, h('span', { class: 'template-name' }, t.name), h('span', { class: 'template-desc' }, t.description)));
      }
    };
    renderGallery();
    let busy = false;
    const create = async () => {
      const name = nameInput.value.trim();
      const problem = !name ? 'Enter a project name.' : validName(name);
      if (problem) { err.textContent = problem; nameInput.focus(); return; }
      if (busy) return;
      busy = true;
      createBtn.disabled = true;
      createBtn.textContent = 'Creating';
      try {
        const p = await this.api.projects.create({ name, template: chosen });
        d.close();
        await this.refresh();
        if (p?.id) this.onOpen(p.id);
      } catch (e) {
        err.textContent = `Could not create the project: ${errorMessage(e)}`;
        busy = false;
        createBtn.disabled = false;
        createBtn.textContent = 'Create';
      }
    };
    const createBtn = button('Create', create, { variant: 'primary' });
    const d = openDialog({
      title: 'New project', size: 'lg',
      body: h('form', { onsubmit: (e) => { e.preventDefault(); create(); } },
        h('div', { class: 'field' }, h('label', { for: nameId, class: 'field-label' }, 'Project name'), nameInput, err),
        h('h3', { class: 'field-label' }, 'Template'),
        gallery),
      actions: [button('Cancel', () => d.close()), createBtn],
      initialFocus: () => nameInput,
    });
    nameInput.select();
  }
}
