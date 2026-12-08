import { h, icon, iconButton, clear } from '../ui/dom.js';
import { openMenu, stateView } from '../ui/overlay.js';

export function buildTree(entries) {
  const root = { name: '', path: '', type: 'dir', children: [] };
  const dirs = new Map([['', root]]);
  const ensureDir = (path) => {
    if (dirs.has(path)) return dirs.get(path);
    const idx = path.lastIndexOf('/');
    const parent = ensureDir(idx < 0 ? '' : path.slice(0, idx));
    const node = { name: path.slice(idx + 1), path, type: 'dir', children: [] };
    parent.children.push(node);
    dirs.set(path, node);
    return node;
  };
  for (const e of entries) {
    if (e.type === 'dir') { ensureDir(e.path); continue; }
    const idx = e.path.lastIndexOf('/');
    const parent = ensureDir(idx < 0 ? '' : e.path.slice(0, idx));
    parent.children.push({ name: e.path.slice(idx + 1), path: e.path, type: 'file', size: e.size });
  }
  const sort = (n) => {
    n.children.sort((a, b) => (a.type === b.type ? a.name.localeCompare(b.name) : a.type === 'dir' ? -1 : 1));
    n.children.forEach((c) => c.type === 'dir' && sort(c));
  };
  sort(root);
  return root;
}

function fileIcon(name) {
  if (/\.(png|jpe?g|gif|svg|eps)$/i.test(name)) return 'image';
  if (/\.pdf$/i.test(name)) return 'pdf';
  return 'file';
}

// handlers: {open(path), newFile(dir), newFolder(dir), rename(path), remove(path), move(from, toDir),
//            setMain(path), upload(dir), uploadFiles(dir, FileList)}
export class FileTree {
  constructor(handlers) {
    this.handlers = handlers;
    this.expanded = new Set(['']);
    this.selected = null;
    this.active = null;
    this.mainFile = null;
    this.root = null;
    this.list = h('ul', { class: 'tree', role: 'tree', 'aria-label': 'Project files' });
    this.body = h('div', { class: 'tree-body' }, stateView('loading', 'Loading files'));
    this.el = h('section', { class: 'file-tree', 'aria-label': 'Files' },
      h('div', { class: 'panel-header' },
        h('h2', { class: 'panel-title' }, 'Files'),
        h('div', { class: 'panel-actions' },
          iconButton('filePlus', 'New file', () => handlers.newFile(this.targetDir())),
          iconButton('folderPlus', 'New folder', () => handlers.newFolder(this.targetDir())),
          iconButton('upload', 'Upload files', () => handlers.upload(this.targetDir())),
        ),
      ),
      this.body,
    );
    this.list.addEventListener('keydown', (e) => this.onKey(e));
    // Dropping on empty space targets the project root.
    this.body.addEventListener('dragover', (e) => this.onDragOver(e, ''));
    this.body.addEventListener('dragleave', (e) => e.currentTarget.classList.remove('is-drop-target'));
    this.body.addEventListener('drop', (e) => this.onDrop(e, ''));
  }

  targetDir() {
    if (!this.selected) return '';
    const node = this.find(this.selected);
    if (node?.type === 'dir') return node.path;
    const i = this.selected.lastIndexOf('/');
    return i < 0 ? '' : this.selected.slice(0, i);
  }

  find(path, node = this.root) {
    if (!node) return null;
    if (node.path === path) return node;
    for (const c of node.children || []) {
      const f = this.find(path, c);
      if (f) return f;
    }
    return null;
  }

  setError(message, retry) {
    clear(this.body).append(stateView('error', message, retry));
  }

  setEntries(entries, { mainFile, active } = {}) {
    this.root = buildTree(entries);
    if (mainFile !== undefined) this.mainFile = mainFile;
    if (active !== undefined) this.active = active;
    this.render();
  }

  setActive(path) {
    this.active = path;
    if (path) {
      const parts = path.split('/');
      for (let i = 1; i < parts.length; i++) this.expanded.add(parts.slice(0, i).join('/'));
      this.selected = path;
    }
    this.render();
  }

  render() {
    if (!this.root) return;
    const focusedPath = this.list.contains(document.activeElement) ? document.activeElement.dataset.path : null;
    clear(this.list);
    if (!this.root.children.length) {
      clear(this.body).append(stateView('empty', 'This project has no files yet. Create or upload one.'));
      return;
    }
    const renderNode = (node, depth, parentEl) => {
      for (const c of node.children) {
        const isDir = c.type === 'dir';
        const open = isDir && this.expanded.has(c.path);
        const row = h('li', {
          role: 'treeitem',
          class: `tree-item ${c.path === this.active ? 'is-active' : ''} ${c.path === this.selected ? 'is-selected' : ''}`,
          'aria-level': String(depth + 1),
          'aria-expanded': isDir ? String(open) : null,
          'aria-selected': String(c.path === this.selected),
          tabindex: '-1',
          draggable: 'true',
          dataset: { path: c.path, type: c.type },
          style: { paddingLeft: `calc(var(--space-2) + ${depth} * var(--space-4))` },
        },
        isDir ? icon(open ? 'chevronDown' : 'chevronRight', 14) : h('span', { class: 'tree-spacer' }),
        icon(isDir ? (open ? 'folderOpen' : 'folder') : fileIcon(c.name)),
        h('span', { class: 'tree-name' }, c.name),
        c.path === this.mainFile ? h('span', { class: 'badge badge-muted', title: 'Main document' }, 'main') : null,
        iconButton('more', `Actions for ${c.name}`, (e) => { e.stopPropagation(); this.openActions(c, e.currentTarget); }, { class: 'tree-more', tabindex: '-1', 'aria-haspopup': 'menu' }),
        );
        row.addEventListener('click', () => this.activate(c));
        row.addEventListener('contextmenu', (e) => { e.preventDefault(); this.select(c.path); this.openActions(c, row); });
        row.addEventListener('dragstart', (e) => {
          e.dataTransfer.setData('application/x-yancar-path', c.path);
          e.dataTransfer.effectAllowed = 'move';
        });
        if (isDir) {
          row.addEventListener('dragover', (e) => this.onDragOver(e, c.path));
          row.addEventListener('dragleave', () => row.classList.remove('is-drop-target'));
          row.addEventListener('drop', (e) => this.onDrop(e, c.path));
        }
        parentEl.append(row);
        if (open) {
          const group = h('ul', { role: 'group', class: 'tree-group' });
          parentEl.append(group);
          renderNode(c, depth + 1, group);
        }
      }
    };
    renderNode(this.root, 0, this.list);
    clear(this.body).append(this.list);
    const items = this.items();
    const focusTarget = items.find((i) => i.dataset.path === (focusedPath || this.selected)) || items[0];
    if (focusTarget) focusTarget.tabIndex = 0;
    if (focusedPath && focusTarget) focusTarget.focus();
  }

  items() {
    return [...this.list.querySelectorAll('[role="treeitem"]')];
  }

  select(path) {
    this.selected = path;
    for (const i of this.items()) {
      const on = i.dataset.path === path;
      i.classList.toggle('is-selected', on);
      i.setAttribute('aria-selected', String(on));
      i.tabIndex = on ? 0 : -1;
    }
  }

  activate(node) {
    this.select(node.path);
    if (node.type === 'dir') {
      if (this.expanded.has(node.path)) this.expanded.delete(node.path); else this.expanded.add(node.path);
      this.render();
    } else {
      this.handlers.open(node.path);
    }
  }

  openActions(node, anchor) {
    const items = [];
    if (node.type === 'file') {
      items.push({ label: 'Open', onSelect: () => this.handlers.open(node.path) });
      if (node.path.endsWith('.tex')) items.push({ label: 'Set as main document', disabled: node.path === this.mainFile, onSelect: () => this.handlers.setMain(node.path) });
    } else {
      items.push({ label: 'New file here', onSelect: () => this.handlers.newFile(node.path) });
      items.push({ label: 'New folder here', onSelect: () => this.handlers.newFolder(node.path) });
      items.push({ label: 'Upload here', onSelect: () => this.handlers.upload(node.path) });
    }
    items.push('separator');
    items.push({ label: 'Rename', shortcut: 'F2', onSelect: () => this.handlers.rename(node.path) });
    items.push({ label: 'Move to project root', disabled: !node.path.includes('/'), onSelect: () => this.handlers.move(node.path, '') });
    items.push({ label: 'Copy full path', onSelect: () => this.handlers.reveal(node.path) });
    items.push('separator');
    items.push({ label: 'Delete', shortcut: 'Del', onSelect: () => this.handlers.remove(node.path) });
    openMenu(anchor, items);
  }

  onKey(e) {
    const items = this.items();
    const cur = items.indexOf(document.activeElement);
    if (cur < 0) return;
    const node = this.find(items[cur].dataset.path);
    const focusAt = (i) => {
      const el = items[Math.max(0, Math.min(items.length - 1, i))];
      this.select(el.dataset.path);
      el.focus();
    };
    switch (e.key) {
      case 'ArrowDown': e.preventDefault(); focusAt(cur + 1); break;
      case 'ArrowUp': e.preventDefault(); focusAt(cur - 1); break;
      case 'Home': e.preventDefault(); focusAt(0); break;
      case 'End': e.preventDefault(); focusAt(items.length - 1); break;
      case 'ArrowRight':
        e.preventDefault();
        if (node.type === 'dir' && !this.expanded.has(node.path)) { this.expanded.add(node.path); this.render(); } else focusAt(cur + 1);
        break;
      case 'ArrowLeft': {
        e.preventDefault();
        if (node.type === 'dir' && this.expanded.has(node.path)) { this.expanded.delete(node.path); this.render(); break; }
        const parent = node.path.includes('/') ? node.path.slice(0, node.path.lastIndexOf('/')) : null;
        if (parent !== null) focusAt(items.findIndex((i) => i.dataset.path === parent));
        break;
      }
      case 'Enter': case ' ': e.preventDefault(); this.activate(node); break;
      case 'F2': e.preventDefault(); this.handlers.rename(node.path); break;
      case 'Delete': case 'Backspace': e.preventDefault(); this.handlers.remove(node.path); break;
      case 'ContextMenu': e.preventDefault(); this.openActions(node, items[cur]); break;
      default:
    }
  }

  onDragOver(e, dir) {
    const types = [...e.dataTransfer.types];
    if (!types.includes('application/x-yancar-path') && !types.includes('Files')) return;
    e.preventDefault();
    e.stopPropagation();
    e.dataTransfer.dropEffect = types.includes('Files') ? 'copy' : 'move';
    e.currentTarget.classList.add('is-drop-target');
  }

  onDrop(e, dir) {
    e.preventDefault();
    e.stopPropagation();
    e.currentTarget.classList.remove('is-drop-target');
    const from = e.dataTransfer.getData('application/x-yancar-path');
    if (from) {
      if (from === dir || dir.startsWith(`${from}/`)) return;
      this.handlers.move(from, dir);
    } else if (e.dataTransfer.files?.length) {
      this.handlers.uploadFiles(dir, e.dataTransfer.files);
    }
  }
}
