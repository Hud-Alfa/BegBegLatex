import { h, button, iconButton, clear, nextId } from '../ui/dom.js';
import { openDialog, stateView } from '../ui/overlay.js';
import { SYMBOLS, SYMBOL_CATEGORIES } from '../lib/latex-data.js';
import { generateTable, generateFigure } from '../lib/table.js';

export function field(label, control, hint) {
  const id = control.id || nextId('f');
  control.id = id;
  const hintId = hint ? `${id}-hint` : null;
  if (hintId) control.setAttribute('aria-describedby', hintId);
  return h('div', { class: 'field' },
    h('label', { for: id, class: 'field-label' }, label),
    control,
    hint ? h('p', { id: hintId, class: 'field-hint' }, hint) : null);
}

export function checkbox(label, checked, onChange, hint) {
  const id = nextId('cb');
  const input = h('input', { type: 'checkbox', id, checked, onchange: (e) => onChange(e.target.checked) });
  return h('div', { class: 'field field-check' }, input, h('label', { for: id }, label), hint ? h('p', { class: 'field-hint' }, hint) : null);
}

export function select(options, value, onChange) {
  return h('select', { class: 'input', onchange: (e) => onChange(e.target.value) },
    options.map(([v, label]) => h('option', { value: v, selected: v === value }, label)));
}

// Commits on change (blur or Enter), not per keystroke, and clamps to [min, max].
export function numberInput(value, { min = 0, max = Infinity, step = 1, suffix }, onChange) {
  const input = h('input', { class: 'input input-number', type: 'number', inputmode: 'numeric', min: String(min), max: Number.isFinite(max) ? String(max) : null, step: String(step), value: String(value ?? 0) });
  input.addEventListener('change', () => {
    const n = Math.round(Number(input.value));
    const v = Number.isFinite(n) ? Math.min(max, Math.max(min, n)) : min;
    input.value = String(v);
    onChange(v);
  });
  return suffix ? h('div', { class: 'input-with-suffix' }, input, h('span', { class: 'muted' }, suffix)) : input;
}

export function wordCountDialog(perFile) {
  const total = perFile.reduce((acc, f) => {
    for (const k of Object.keys(f.counts)) acc[k] = (acc[k] || 0) + f.counts[k];
    return acc;
  }, {});
  const row = (name, c, strong) => h('tr', { class: strong ? 'is-total' : '' },
    h(strong ? 'th' : 'td', { scope: strong ? 'row' : null }, name),
    ...['words', 'headers', 'figures', 'tables', 'mathInline', 'mathDisplay'].map((k) => h('td', { class: 'num' }, String(c[k] || 0))));
  const d = openDialog({
    title: 'Word count',
    body: perFile.length ? h('div', {},
      h('p', { class: 'muted' }, 'Approximate count of running text. Commands, comments, the preamble and math are excluded.'),
      h('div', { class: 'table-wrap' }, h('table', { class: 'data-table' },
        h('thead', {}, h('tr', {}, ['File', 'Words', 'Headers', 'Figures', 'Tables', 'Inline math', 'Display math'].map((t) => h('th', { scope: 'col' }, t)))),
        h('tbody', {}, perFile.map((f) => row(f.path, f.counts)), row('Total', total, true))))) : stateView('empty', 'No .tex files to count.'),
    actions: [button('Close', () => d.close(), { variant: 'primary' })],
    size: 'lg',
  });
}

// Bottom panel inside the editor column; stays open while typing.
export class SymbolPalette {
  constructor({ onInsert, onClose }) {
    this.onInsert = onInsert;
    this.category = 'Greek';
    this.query = '';
    this.search = h('input', { type: 'search', class: 'input input-sm', placeholder: 'Search symbols', 'aria-label': 'Search symbols' });
    this.search.addEventListener('input', () => { this.query = this.search.value.trim().toLowerCase(); this.render(); });
    this.tabs = h('div', { class: 'tabs-inline', role: 'tablist', 'aria-label': 'Symbol categories' });
    this.grid = h('div', { class: 'symbol-grid', role: 'tabpanel' });
    this.el = h('section', { class: 'symbol-palette', 'aria-label': 'Symbol palette' },
      h('div', { class: 'panel-header' }, h('h2', { class: 'panel-title' }, 'Symbols'), this.tabs, this.search, iconButton('close', 'Close symbol palette', onClose)),
      this.grid);
    this.render();
  }

  render() {
    clear(this.tabs);
    for (const c of SYMBOL_CATEGORIES) {
      this.tabs.append(h('button', {
        type: 'button', role: 'tab', class: 'tab-inline', 'aria-selected': String(!this.query && c === this.category),
        onclick: () => { this.category = c; this.query = ''; this.search.value = ''; this.render(); },
      }, c));
    }
    const list = this.query
      ? SYMBOLS.filter((s) => s.cmd.toLowerCase().includes(this.query) || s.keywords.includes(this.query) || s.category.toLowerCase().includes(this.query))
      : SYMBOLS.filter((s) => s.category === this.category);
    clear(this.grid);
    if (!list.length) { this.grid.append(stateView('empty', 'No matching symbols.')); return; }
    for (const s of list) {
      this.grid.append(h('button', {
        type: 'button', class: 'symbol', title: s.cmd, 'aria-label': `${s.cmd}${s.keywords ? `, ${s.keywords}` : ''}`,
        onclick: () => this.onInsert(s.cmd),
      }, s.char));
    }
  }
}

export function figureDialog(images, onInsert) {
  if (!images.length) {
    const d = openDialog({ title: 'Insert figure', size: 'sm', body: stateView('empty', 'No images in this project. Upload a PNG, JPG or PDF first.'), actions: [button('Close', () => d.close(), { variant: 'primary' })] });
    return;
  }
  const state = { path: images[0], caption: '', label: '', width: '0.8' };
  const preview = h('pre', { class: 'code-preview', 'aria-live': 'polite' });
  const update = () => { preview.textContent = generateFigure(state); };
  const bind = (key) => (e) => { state[key] = e.target.value; update(); };
  const body = h('div', { class: 'form-grid' },
    field('Image', select(images.map((p) => [p, p]), state.path, (v) => { state.path = v; update(); })),
    field('Caption', h('input', { class: 'input', type: 'text', oninput: bind('caption') })),
    field('Label', h('input', { class: 'input', type: 'text', placeholder: 'fig:example', oninput: bind('label') })),
    field('Width (fraction of line width)', h('input', { class: 'input', type: 'number', min: '0.1', max: '1', step: '0.05', value: state.width, oninput: bind('width') })),
    h('div', { class: 'field field-wide' }, h('span', { class: 'field-label' }, 'Preview'), preview));
  update();
  const d = openDialog({ title: 'Insert figure', body, actions: [button('Cancel', () => d.close()), button('Insert', () => { onInsert(generateFigure(state)); d.close(); }, { variant: 'primary' })] });
}

export function tableDialog(onInsert) {
  const MAX = 10;
  const state = { rows: 3, cols: 3, borders: true, header: true, caption: '', label: '' };
  const preview = h('pre', { class: 'code-preview', 'aria-live': 'polite' });
  const grid = h('div', { class: 'table-grid', role: 'grid', 'aria-label': 'Choose table size' });
  const sizeLabel = h('p', { class: 'muted', 'aria-live': 'polite' });
  const rowsIn = h('input', { class: 'input', type: 'number', min: '1', max: '50', value: '3' });
  const colsIn = h('input', { class: 'input', type: 'number', min: '1', max: '20', value: '3' });
  const update = () => {
    preview.textContent = generateTable(state.rows, state.cols, state);
    sizeLabel.textContent = `${state.rows} × ${state.cols}`;
    for (const cell of grid.children) {
      const on = Number(cell.dataset.r) <= state.rows && Number(cell.dataset.c) <= state.cols;
      cell.classList.toggle('is-on', on);
      cell.setAttribute('aria-selected', String(on));
    }
    rowsIn.value = state.rows;
    colsIn.value = state.cols;
  };
  for (let r = 1; r <= MAX; r++) {
    for (let c = 1; c <= MAX; c++) {
      grid.append(h('button', {
        type: 'button', class: 'table-cell', role: 'gridcell', 'aria-label': `${r} by ${c}`, tabindex: r === 1 && c === 1 ? '0' : '-1', dataset: { r: String(r), c: String(c) },
        onmouseenter: () => { state.rows = r; state.cols = c; update(); },
        onfocus: () => { state.rows = r; state.cols = c; update(); },
        onclick: () => { state.rows = r; state.cols = c; update(); },
        onkeydown: (e) => {
          const moves = { ArrowRight: [0, 1], ArrowLeft: [0, -1], ArrowDown: [1, 0], ArrowUp: [-1, 0] };
          const m = moves[e.key];
          if (!m) return;
          e.preventDefault();
          const nr = Math.min(MAX, Math.max(1, r + m[0]));
          const nc = Math.min(MAX, Math.max(1, c + m[1]));
          grid.querySelector(`[data-r="${nr}"][data-c="${nc}"]`)?.focus();
        },
      }));
    }
  }
  const clampNum = (v, max) => Math.min(max, Math.max(1, Math.round(Number(v) || 1)));
  rowsIn.addEventListener('input', () => { state.rows = clampNum(rowsIn.value, 50); update(); });
  colsIn.addEventListener('input', () => { state.cols = clampNum(colsIn.value, 20); update(); });
  const body = h('div', { class: 'table-dialog' },
    h('div', {}, grid, sizeLabel),
    h('div', { class: 'form-grid' },
      field('Rows', rowsIn), field('Columns', colsIn),
      checkbox('Borders', true, (v) => { state.borders = v; update(); }),
      checkbox('Header row', true, (v) => { state.header = v; update(); }),
      field('Caption', h('input', { class: 'input', type: 'text', oninput: (e) => { state.caption = e.target.value; update(); } })),
      field('Label', h('input', { class: 'input', type: 'text', placeholder: 'tab:results', oninput: (e) => { state.label = e.target.value; update(); } })),
      h('div', { class: 'field field-wide' }, h('span', { class: 'field-label' }, 'Preview'), preview)));
  update();
  const d = openDialog({ title: 'Insert table', size: 'lg', body, actions: [button('Cancel', () => d.close()), button('Insert', () => { onInsert(generateTable(state.rows, state.cols, state)); d.close(); }, { variant: 'primary' })] });
}

export function citeDialog(entries, onInsert) {
  const input = h('input', { type: 'search', class: 'input', placeholder: 'Search by key, author, title or year', 'aria-label': 'Search references', 'aria-controls': 'cite-results' });
  const list = h('ul', { id: 'cite-results', class: 'cite-results', role: 'listbox', 'aria-label': 'References' });
  const chosen = new Set();
  let active = 0;
  let shown = [];
  const render = () => {
    const q = input.value.trim().toLowerCase();
    shown = entries.filter((e) => !q || [e.key, e.author, e.title, e.year].some((v) => v && v.toLowerCase().includes(q))).slice(0, 100);
    active = Math.min(active, Math.max(0, shown.length - 1));
    clear(list);
    if (!shown.length) { list.append(h('li', { class: 'muted' }, entries.length ? 'No matching references.' : 'No .bib entries in this project.')); return; }
    shown.forEach((e, i) => list.append(h('li', {
      role: 'option', id: `cite-opt-${i}`, class: `cite-option ${i === active ? 'is-active' : ''}`, 'aria-selected': String(chosen.has(e.key)),
      onclick: () => { toggle(e.key); },
    },
    h('span', { class: 'cite-key' }, e.key),
    h('span', { class: 'cite-title' }, e.title || ''),
    h('span', { class: 'review-meta' }, [e.author, e.year].filter(Boolean).join(' · ')))));
    input.setAttribute('aria-activedescendant', `cite-opt-${active}`);
  };
  const toggle = (key) => { if (chosen.has(key)) chosen.delete(key); else chosen.add(key); render(); };
  input.addEventListener('input', () => { active = 0; render(); });
  input.addEventListener('keydown', (e) => {
    if (e.key === 'ArrowDown') { e.preventDefault(); active = Math.min(shown.length - 1, active + 1); render(); }
    if (e.key === 'ArrowUp') { e.preventDefault(); active = Math.max(0, active - 1); render(); }
    if (e.key === 'Enter') {
      e.preventDefault();
      if (shown[active] && !chosen.size) chosen.add(shown[active].key);
      insert();
    }
    if (e.key === ' ' && e.altKey && shown[active]) { e.preventDefault(); toggle(shown[active].key); }
  });
  const insert = () => {
    if (!chosen.size) return;
    onInsert(`\\cite{${[...chosen].join(',')}}`);
    d.close();
  };
  render();
  const d = openDialog({
    title: 'Insert citation',
    body: h('div', { class: 'cite-dialog' }, input, h('p', { class: 'field-hint' }, 'Click to select one or more entries. Enter inserts the highlighted entry.'), list),
    actions: [button('Cancel', () => d.close()), button('Insert', insert, { variant: 'primary' })],
    initialFocus: () => input,
  });
}

// prefs/project editing; every change is saved immediately.
export function settingsDialog({ prefs, project, info, onPrefs, onProject, texFiles }) {
  const appTab = h('div', { class: 'form-grid' },
    field('Theme', select([['light', 'Light'], ['dark', 'Dark'], ['system', 'Match system']], prefs.theme, (v) => onPrefs({ theme: v }))),
    field('Font size', select([10, 11, 12, 13, 14, 15, 16, 18, 20, 22].map((n) => [String(n), `${n} px`]), String(prefs.fontSize), (v) => onPrefs({ fontSize: Number(v) }))),
    field('Keybindings', select([['default', 'Default'], ['vim', 'Vim'], ['emacs', 'Emacs']], prefs.keymap, (v) => onPrefs({ keymap: v }))),
    field('Author name', h('input', { class: 'input', type: 'text', autocomplete: 'name', maxlength: '200', value: prefs.authorName || '', onchange: (e) => onPrefs({ authorName: e.target.value.trim() }) }), 'Shown on comments and used for Git commits.'),
    field('Author email', h('input', { class: 'input', type: 'email', autocomplete: 'email', maxlength: '200', value: prefs.authorEmail || '', onchange: (e) => onPrefs({ authorEmail: e.target.value.trim() }) }), 'Used for Git commits.'),
    checkbox('Wrap long lines', !!prefs.wrap, (v) => onPrefs({ wrap: v })),
    checkbox('Spell check', !!prefs.spellcheck, (v) => onPrefs({ spellcheck: v }), 'Uses the browser spell checker.'),
    checkbox('Dark PDF preview', !!prefs.pdfDarkMode, (v) => onPrefs({ pdfDarkMode: v })),
  );
  const compileTab = compileSettingsForm({ prefs, project, info, onPrefs, onProject });
  const tabs = [['Editor and app', appTab], ['Compiling', compileTab]];
  if (project) {
    const shellWarn = h('p', { class: 'notice notice-warning', role: 'alert', hidden: !project.shellEscape }, 'Shell escape lets the document run programs on your computer. Enable it only for projects you trust.');
    const projectTab = h('div', { class: 'form-grid' },
      field('Main document', select((texFiles.length ? texFiles : [project.mainFile]).map((f) => [f, f]), project.mainFile, (v) => onProject({ mainFile: v }))),
      checkbox('Enable shell escape', !!project.shellEscape, (v) => { shellWarn.hidden = !v; onProject({ shellEscape: v }); }),
      shellWarn,
    );
    tabs.push(['This project', projectTab]);
  }
  const tabList = h('div', { class: 'tabs-inline', role: 'tablist', 'aria-label': 'Settings sections' });
  const panels = h('div', {});
  tabs.forEach(([label, panel], i) => {
    const tabId = nextId('tab');
    const panelId = nextId('tabpanel');
    panel.id = panelId;
    panel.setAttribute('role', 'tabpanel');
    panel.setAttribute('aria-labelledby', tabId);
    panel.hidden = i !== 0;
    const tab = h('button', {
      type: 'button', role: 'tab', id: tabId, class: 'tab-inline', 'aria-controls': panelId, 'aria-selected': String(i === 0), tabindex: i === 0 ? '0' : '-1',
      onclick: () => {
        for (const t of tabList.children) { t.setAttribute('aria-selected', 'false'); t.tabIndex = -1; }
        tab.setAttribute('aria-selected', 'true');
        tab.tabIndex = 0;
        for (const [, p] of tabs) p.hidden = p !== panel;
      },
      onkeydown: (e) => {
        if (e.key !== 'ArrowRight' && e.key !== 'ArrowLeft') return;
        const sib = e.key === 'ArrowRight' ? tab.nextElementSibling || tabList.firstElementChild : tab.previousElementSibling || tabList.lastElementChild;
        sib.focus();
        sib.click();
      },
    }, label);
    tabList.append(tab);
    panels.append(panel);
  });
  const d = openDialog({ title: 'Settings', size: 'md', body: h('div', {}, tabList, panels), actions: [button('Done', () => d.close(), { variant: 'primary' })] });
}

export function shortcutsDialog(mod) {
  const rows = [
    ['Compile', `${mod}+Enter`], ['Save and compile', `${mod}+S`], ['Find', `${mod}+F`], ['Find and replace', `${mod}+F, then Replace`],
    ['Go to line', `${mod}+Alt+G`], ['Toggle comment', `${mod}+/`], ['Bold', `${mod}+B`], ['Italic', `${mod}+I`],
    ['Add comment on selection', `${mod}+Shift+C`], ['Autocomplete', 'Ctrl+Space'], ['Undo / redo', `${mod}+Z / ${mod}+Shift+Z`],
    ['Fold / unfold', `${mod}+Alt+[ / ]`], ['Select next occurrence', `${mod}+D`], ['Indent', 'Tab'],
    ['Go to PDF location', `${mod}+Shift+J`], ['Jump from PDF to source', `Double-click or ${mod}+click in the PDF`],
    ['Toggle PDF', `${mod}+Shift+P`], ['Settings', `${mod}+,`], ['Shortcuts', `${mod}+Shift+/`],
  ];
  const d = openDialog({
    title: 'Keyboard shortcuts',
    body: h('table', { class: 'data-table shortcuts' }, h('tbody', {}, rows.map(([a, k]) => h('tr', {}, h('td', {}, a), h('td', {}, h('kbd', {}, k)))))),
    actions: [button('Close', () => d.close(), { variant: 'primary' })],
  });
}

// Shared by the Settings dialog and the compile popover. Project fields are omitted on the dashboard.
export function compileSettingsForm({ prefs, project, info, onPrefs, onProject, compact = false }) {
  const latexmk = info?.engines?.latexmk || {};
  const tectonic = info?.engines?.tectonic || {};
  const rows = [
    checkbox('Auto compile', prefs.autoCompile !== false, (v) => onPrefs({ autoCompile: v }), compact ? null : 'Recompile in the background after every change.'),
    field('Compile delay', numberInput(prefs.compileDelayMs ?? 800, { min: 0, max: 60000, step: 100, suffix: 'ms' }, (v) => onPrefs({ compileDelayMs: v })),
      compact ? null : 'Quiet time after the last keystroke before a fast pass starts.'),
    field('Full pass after idle', numberInput(prefs.fullPassIdleMs ?? 3000, { min: 0, max: 600000, step: 500, suffix: 'ms' }, (v) => onPrefs({ fullPassIdleMs: v })),
      compact ? null : 'Then a full pass with reruns and bibliography.'),
    field('Timeout', numberInput(prefs.compileTimeoutSec ?? 0, { min: 0, max: 86400, suffix: 's' }, (v) => onPrefs({ compileTimeoutSec: v })),
      '0 means no timeout.'),
  ];
  if (project) {
    const compilerField = field('LaTeX compiler', select([['pdflatex', 'pdfLaTeX'], ['xelatex', 'XeLaTeX'], ['lualatex', 'LuaLaTeX']], project.compiler || 'pdflatex', (v) => onProject({ compiler: v })));
    const bibField = field('Bibliography tool', select([['auto', 'Automatic'], ['bibtex', 'BibTeX'], ['biber', 'Biber'], ['none', 'None']], project.bibcmd || 'auto', (v) => onProject({ bibcmd: v })));
    compilerField.hidden = project.engine !== 'latexmk';
    bibField.hidden = compilerField.hidden;
    // latexmk is offered only where /api/info found TeX Live (or the project already uses it).
    const engines = [
      ['auto', 'Automatic (Tectonic)'],
      ['tectonic', `Tectonic${tectonic.installed && tectonic.version ? ` ${tectonic.version}` : ''}`],
    ];
    if (latexmk.found || project.engine === 'latexmk') engines.push(['latexmk', latexmk.found ? 'latexmk (TeX Live)' : 'latexmk (TeX Live not found)']);
    const engineSel = select(engines, project.engine || 'auto', (v) => { compilerField.hidden = v !== 'latexmk'; bibField.hidden = compilerField.hidden; onProject({ engine: v }); });
    rows.push(
      field('Engine', engineSel, compact ? null : (tectonic.installed ? null : 'Tectonic is downloaded on the first compile.')),
      compilerField,
      bibField,
      checkbox('Draft images', !!project.draft, (v) => onProject({ draft: v }), compact ? null : 'Boxes instead of images; faster for large figures.'),
      checkbox('Focus mode', !!project.focusMode, (v) => onProject({ focusMode: v }), compact ? null : 'Compile only the file you are editing (\\includeonly).'),
      checkbox('Stop on first error', !!project.stopOnFirstError, (v) => onProject({ stopOnFirstError: v })),
    );
  }
  return h('div', { class: compact ? 'form-stack' : 'form-grid' }, rows);
}
