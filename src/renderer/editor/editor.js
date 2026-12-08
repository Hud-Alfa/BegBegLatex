import { EditorState, Compartment, EditorSelection, Prec } from '@codemirror/state';
import {
  EditorView, keymap, lineNumbers, highlightActiveLine, highlightActiveLineGutter, drawSelection, dropCursor,
  rectangularSelection, crosshairCursor, highlightSpecialChars,
} from '@codemirror/view';
import { defaultKeymap, history, historyKeymap, indentWithTab, toggleComment } from '@codemirror/commands';
import {
  StreamLanguage, syntaxHighlighting, HighlightStyle, bracketMatching, foldGutter, foldKeymap, foldService,
  indentOnInput, indentUnit,
} from '@codemirror/language';
import { autocompletion, completionKeymap, closeBrackets, closeBracketsKeymap } from '@codemirror/autocomplete';
import { search, searchKeymap, highlightSelectionMatches, openSearchPanel, gotoLine } from '@codemirror/search';
import { lintGutter, setDiagnostics } from '@codemirror/lint';
import { tags as t } from '@lezer/highlight';
import { stex } from '@codemirror/legacy-modes/mode/stex';
import { vim } from '@replit/codemirror-vim';
import { emacs } from '@replit/codemirror-emacs';
import { latexCompletions } from './completion.js';
import { mathPreview } from './math.js';
import { visualMode } from './visual.js';
import { reviewExtension, fileFacet, setReviewItems, focusReviewItem, reviewInternal } from './review.js';
import { foldRangeForLine } from '../lib/latex.js';

const latexLanguage = StreamLanguage.define({
  ...stex,
  languageData: {
    ...stex.languageData,
    closeBrackets: { brackets: ['(', '[', '{', '$'] },
  },
});

const highlight = HighlightStyle.define([
  { tag: t.keyword, color: 'var(--syn-command)' },
  { tag: [t.tagName, t.typeName, t.atom], color: 'var(--syn-env)' },
  { tag: t.comment, color: 'var(--syn-comment)', fontStyle: 'italic' },
  { tag: [t.string, t.special(t.string)], color: 'var(--syn-math)' },
  { tag: t.number, color: 'var(--syn-math)' },
  { tag: [t.bracket, t.brace, t.squareBracket], color: 'var(--syn-punct)' },
  { tag: t.variableName, color: 'var(--text)' },
  { tag: t.meta, color: 'var(--syn-command)' },
  { tag: t.invalid, color: 'var(--color-danger)' },
]);

const latexFolding = foldService.of((state, lineStart) => {
  const line = state.doc.lineAt(lineStart);
  if (!/\\(begin|part|chapter|section|subsection|subsubsection|paragraph|subparagraph)\b/.test(line.text)) return null;
  const doc = state.doc;
  const lines = new Proxy({}, {
    get: (_, k) => (k === 'length' ? doc.lines : doc.line(Number(k) + 1).text),
  });
  const r = foldRangeForLine(lines, line.number - 1);
  if (!r) return null;
  const endLine = doc.line(r.toLine + 1);
  // Keep the closing \end{...} line visible like Overleaf.
  const to = /^\s*\\end\{/.test(endLine.text) ? doc.line(r.toLine).to : endLine.to;
  return to > line.to ? { from: line.to, to } : null;
});

function wrapSelection(before, after) {
  return (view) => {
    if (view.state.readOnly) return false;
    view.dispatch(view.state.changeByRange((range) => {
      const text = view.state.sliceDoc(range.from, range.to);
      // Toggle off when the selection is already wrapped.
      if (text.startsWith(before) && text.endsWith(after) && text.length >= before.length + after.length) {
        const inner = text.slice(before.length, text.length - after.length);
        return { changes: { from: range.from, to: range.to, insert: inner }, range: EditorSelection.range(range.from, range.from + inner.length) };
      }
      return {
        changes: [{ from: range.from, insert: before }, { from: range.to, insert: after }],
        range: EditorSelection.range(range.from + before.length, range.to + before.length),
      };
    }), { userEvent: 'input', scrollIntoView: true });
    return true;
  };
}

function themeExt(dark) {
  return EditorView.theme({}, { dark });
}

function fontExt(size) {
  return EditorView.theme({ '&': { fontSize: `${size}px` } });
}

function keymapExt(name) {
  if (name === 'vim') return vim();
  if (name === 'emacs') return emacs();
  return [];
}

// One EditorView; each open file keeps its own EditorState (undo history, selection, folds).
export class EditorController {
  constructor(parent, hooks) {
    this.hooks = hooks;
    this.states = new Map();
    this.current = null;
    this.prefs = { theme: 'light', fontSize: 14, keymap: 'default', wrap: true, spellcheck: false };
    this.visual = false;
    this.readOnly = false;
    this.c = {
      keymap: new Compartment(), theme: new Compartment(), font: new Compartment(), wrap: new Compartment(),
      spell: new Compartment(), visual: new Compartment(), readOnly: new Compartment(),
    };
    this.review = reviewExtension({
      isTracking: () => hooks.isTracking(),
      author: () => hooks.author(),
      newId: () => hooks.newId(),
    });
    this.view = new EditorView({
      parent,
      state: EditorState.create({ doc: '', extensions: [...this.extensions(''), EditorState.readOnly.of(true)] }),
      dispatchTransactions: (trs, view) => this.dispatch(trs, view),
    });
    this.view.dom.setAttribute('aria-label', 'LaTeX source editor');
  }

  extensions(file) {
    const h = this.hooks;
    const p = this.prefs;
    return [
      this.c.keymap.of(keymapExt(p.keymap)),
      fileFacet.of(file),
      lineNumbers(),
      highlightActiveLineGutter(),
      highlightSpecialChars(),
      history(),
      foldGutter({ markerDOM: (open) => { const s = document.createElement('span'); s.className = `cm-fold-marker ${open ? 'is-open' : ''}`; s.textContent = open ? '▾' : '▸'; return s; } }),
      latexFolding,
      drawSelection(),
      dropCursor(),
      EditorState.allowMultipleSelections.of(true),
      indentOnInput(),
      indentUnit.of('  '),
      latexLanguage,
      syntaxHighlighting(highlight),
      bracketMatching(),
      closeBrackets(),
      autocompletion({ override: [latexCompletions(() => h.getIndex())], icons: false, activateOnTyping: true }),
      rectangularSelection(),
      crosshairCursor(),
      highlightActiveLine(),
      highlightSelectionMatches(),
      search({ top: true }),
      lintGutter(),
      mathPreview(),
      this.review,
      this.c.theme.of(themeExt(p.theme === 'dark')),
      this.c.font.of(fontExt(p.fontSize)),
      this.c.wrap.of(p.wrap ? EditorView.lineWrapping : []),
      this.c.spell.of(EditorView.contentAttributes.of({ spellcheck: p.spellcheck ? 'true' : 'false', autocorrect: 'off', autocapitalize: 'off' })),
      this.c.visual.of(this.visual ? visualMode() : []),
      this.c.readOnly.of(EditorState.readOnly.of(this.readOnly)),
      Prec.high(keymap.of([
        { key: 'Mod-Enter', run: () => { h.onCompile(); return true; } },
        { key: 'Mod-s', run: () => { h.onSave(); return true; }, preventDefault: true },
        { key: 'Mod-b', run: wrapSelection('\\textbf{', '}') },
        { key: 'Mod-i', run: wrapSelection('\\textit{', '}') },
        { key: 'Mod-/', run: toggleComment },
        { key: 'Mod-Shift-c', run: () => { h.onAddComment(); return true; } },
        { key: 'Mod-Alt-g', run: gotoLine },
      ])),
      keymap.of([
        ...closeBracketsKeymap, ...defaultKeymap, ...searchKeymap, ...historyKeymap, ...foldKeymap,
        ...completionKeymap, indentWithTab,
      ]),
      EditorView.domEventHandlers({
        mousedown: (e, view) => {
          const target = e.target.closest?.('[data-review-id]');
          if (target) h.onReviewItemClick?.(target.dataset.reviewId);
          return false;
        },
      }),
    ];
  }

  dispatch(trs, view) {
    view.update(trs);
    if (!this.current) return;
    const tr = trs[trs.length - 1];
    if (trs.some((x) => x.docChanged)) this.hooks.onChange(this.current, view.state);
    const before = trs[0].startState.field(this.review);
    const after = view.state.field(this.review);
    if (before.items !== after.items) this.hooks.onReviewChange(this.current, after.items);
    if (tr.selection || trs.some((x) => x.docChanged)) this.hooks.onCursor?.(view.state);
  }

  has(file) {
    return this.states.has(file);
  }

  open(file, text, reviewItems = []) {
    if (this.current && this.current !== file) this.states.set(this.current, this.view.state);
    let state = this.states.get(file);
    if (!state) {
      state = EditorState.create({ doc: text, extensions: this.extensions(file) });
      state = state.update({ effects: setReviewItems.of(reviewItems) }).state;
      this.states.set(file, state);
    }
    this.current = file;
    this.view.setState(state);
    this.syncCompartments();
    this.hooks.onCursor?.(this.view.state);
  }

  showEmpty() {
    if (this.current) this.states.set(this.current, this.view.state);
    this.current = null;
    this.view.setState(EditorState.create({ doc: '', extensions: [...this.extensions(''), EditorState.readOnly.of(true)] }));
  }

  close(file) {
    this.states.delete(file);
    if (this.current === file) this.current = null;
  }

  rename(from, to) {
    const s = this.current === from ? this.view.state : this.states.get(from);
    if (!s) return;
    this.states.delete(from);
    // The file facet is baked into the state, so rebuild it under the new name.
    const fresh = EditorState.create({ doc: s.doc, selection: s.selection, extensions: this.extensions(to) })
      .update({ effects: setReviewItems.of(s.field(this.review).items.map((it) => ({ ...it, file: to }))) }).state;
    this.states.set(to, fresh);
    if (this.current === from) {
      this.current = to;
      this.view.setState(fresh);
      this.syncCompartments();
    }
  }

  stateOf(file) {
    return this.current === file ? this.view.state : this.states.get(file) || null;
  }

  textOf(file) {
    return this.stateOf(file)?.doc.toString() ?? null;
  }

  // Replaces content after an external change, keeping the cursor where possible.
  replaceText(file, text) {
    if (this.current === file) {
      const cur = this.view.state.doc.toString();
      if (cur === text) return;
      const head = Math.min(this.view.state.selection.main.head, text.length);
      this.view.dispatch({ changes: { from: 0, to: cur.length, insert: text }, selection: { anchor: head }, annotations: reviewInternal.of(true) });
      return;
    }
    const s = this.states.get(file);
    if (s) this.states.set(file, s.update({ changes: { from: 0, to: s.doc.length, insert: text }, annotations: reviewInternal.of(true) }).state);
  }

  syncCompartments() {
    const p = this.prefs;
    this.view.dispatch({
      effects: [
        this.c.keymap.reconfigure(keymapExt(p.keymap)),
        this.c.theme.reconfigure(themeExt(p.theme === 'dark')),
        this.c.font.reconfigure(fontExt(p.fontSize)),
        this.c.wrap.reconfigure(p.wrap ? EditorView.lineWrapping : []),
        this.c.spell.reconfigure(EditorView.contentAttributes.of({ spellcheck: p.spellcheck ? 'true' : 'false', autocorrect: 'off', autocapitalize: 'off' })),
        this.c.visual.reconfigure(this.visual ? visualMode() : []),
        this.c.readOnly.reconfigure(EditorState.readOnly.of(this.readOnly)),
      ],
    });
  }

  setPrefs(prefs) {
    this.prefs = { ...this.prefs, ...prefs };
    if (this.current) this.syncCompartments();
  }

  setVisual(on) {
    this.visual = on;
    if (this.current) this.syncCompartments();
  }

  setReadOnly(on) {
    this.readOnly = on;
    if (this.current) this.syncCompartments();
  }

  setReviewItems(file, items) {
    if (this.current === file) {
      this.view.dispatch({ effects: setReviewItems.of(items) });
    } else if (this.states.has(file)) {
      this.states.set(file, this.states.get(file).update({ effects: setReviewItems.of(items) }).state);
    }
  }

  reviewItems(file) {
    return this.stateOf(file)?.field(this.review).items || null;
  }

  focusReview(id) {
    if (this.current) this.view.dispatch({ effects: focusReviewItem.of(id) });
  }

  // entries: compile log entries already filtered to this file.
  setDiagnostics(file, entries) {
    const state = this.stateOf(file);
    if (!state) return;
    const doc = state.doc;
    const diags = entries.filter((e) => e.line).map((e) => {
      const line = doc.line(Math.min(Math.max(1, e.line), doc.lines));
      return {
        from: line.from, to: line.to,
        severity: e.level === 'error' ? 'error' : e.level === 'warning' ? 'warning' : 'info',
        message: e.message,
      };
    });
    if (this.current === file) this.view.dispatch(setDiagnostics(this.view.state, diags));
    else this.states.set(file, state.update(setDiagnostics(state, diags)).state);
  }

  gotoLine(line, column = 0) {
    const doc = this.view.state.doc;
    const l = doc.line(Math.min(Math.max(1, line), doc.lines));
    const pos = Math.min(l.from + Math.max(0, column), l.to);
    this.view.dispatch({ selection: { anchor: pos }, effects: EditorView.scrollIntoView(pos, { y: 'center' }) });
    this.view.focus();
  }

  gotoPos(from, to = from) {
    const len = this.view.state.doc.length;
    this.view.dispatch({ selection: { anchor: Math.min(from, len), head: Math.min(to, len) }, effects: EditorView.scrollIntoView(Math.min(from, len), { y: 'center' }) });
    this.view.focus();
  }

  cursorLine() {
    const s = this.view.state;
    const head = s.selection.main.head;
    const line = s.doc.lineAt(head);
    return { line: line.number, column: head - line.from };
  }

  selection() {
    const s = this.view.state;
    const r = s.selection.main;
    return { from: r.from, to: r.to, text: s.sliceDoc(r.from, r.to) };
  }

  insert(text, { select = false } = {}) {
    if (!this.current || this.readOnly) return;
    const r = this.view.state.selection.main;
    this.view.dispatch({
      changes: { from: r.from, to: r.to, insert: text },
      selection: select ? { anchor: r.from, head: r.from + text.length } : { anchor: r.from + text.length },
      userEvent: 'input', scrollIntoView: true,
    });
    this.view.focus();
  }

  insertBlock(text) {
    const s = this.view.state;
    const r = s.selection.main;
    const line = s.doc.lineAt(r.head);
    const prefix = line.text.trim() ? '\n' : '';
    this.insert(`${prefix}${text}\n`);
  }

  // Edits performed on behalf of accept/reject; never recorded as tracked changes.
  applyInternal(file, changes) {
    if (this.current === file) this.view.dispatch({ changes, annotations: reviewInternal.of(true) });
    else if (this.states.has(file)) {
      const s = this.states.get(file).update({ changes, annotations: reviewInternal.of(true) }).state;
      this.states.set(file, s);
      this.hooks.onChange(file, s);
    }
  }

  command(name) {
    const v = this.view;
    if (name === 'find') return openSearchPanel(v);
    if (name === 'gotoLine') return gotoLine(v);
    if (name === 'bold') return wrapSelection('\\textbf{', '}')(v);
    if (name === 'italic') return wrapSelection('\\textit{', '}')(v);
    if (name === 'comment') return toggleComment(v);
    return false;
  }

  focus() {
    this.view.focus();
  }

  destroy() {
    this.view.destroy();
    this.states.clear();
    this.current = null;
  }
}
