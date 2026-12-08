import { StateField } from '@codemirror/state';
import { Decoration, EditorView, WidgetType } from '@codemirror/view';
import { maskComments, readGroup, SECTION_LEVELS } from '../lib/latex.js';
import { mathRangesField, MathWidget, mathSource } from './math.js';

// Rich-text view drawn with decorations. The source stays the document; any construct
// that touches the selection is shown as plain source so it can be edited.

class TextWidget extends WidgetType {
  constructor(text, cls) {
    super();
    this.text = text;
    this.cls = cls;
  }

  eq(o) { return o.text === this.text && o.cls === this.cls; }

  toDOM() {
    const el = document.createElement('span');
    el.className = this.cls;
    el.textContent = this.text;
    return el;
  }

  ignoreEvent() { return false; }
}

class FigureWidget extends WidgetType {
  constructor(path, caption) {
    super();
    this.path = path;
    this.caption = caption;
  }

  eq(o) { return o.path === this.path && o.caption === this.caption; }

  toDOM() {
    const el = document.createElement('span');
    el.className = 'cm-vis-figure';
    const t = document.createElement('span');
    t.className = 'cm-vis-figure-title';
    t.textContent = this.path ? `Figure: ${this.path}` : 'Figure';
    el.append(t);
    if (this.caption) {
      const c = document.createElement('span');
      c.className = 'cm-vis-figure-caption';
      c.textContent = this.caption;
      el.append(c);
    }
    return el;
  }

  ignoreEvent() { return false; }
}

const STYLE_CMDS = {
  textbf: 'cm-vis-bold', textit: 'cm-vis-italic', emph: 'cm-vis-italic', underline: 'cm-vis-underline',
  texttt: 'cm-vis-mono', textsc: 'cm-vis-smallcaps',
};
const hidden = Decoration.replace({});

function touches(sel, from, to) {
  return sel.ranges.some((r) => r.to >= from && r.from <= to);
}

function build(state) {
  const text = maskComments(state.doc.toString());
  const sel = state.selection;
  const decos = [];
  const taken = [];
  const free = (from, to) => !taken.some(([a, b]) => from < b && to > a);

  for (const r of state.field(mathRangesField)) {
    if (touches(sel, r.from, r.to) || r.contentTo <= r.contentFrom) continue;
    decos.push(Decoration.replace({ widget: new MathWidget(mathSource(state, r), r.display) }).range(r.from, r.to));
    taken.push([r.from, r.to]);
  }

  const figRe = /\\begin\{(figure\*?)\}/g;
  let m;
  while ((m = figRe.exec(text))) {
    const endTag = `\\end{${m[1]}}`;
    const end = text.indexOf(endTag, m.index);
    if (end < 0) continue;
    const to = end + endTag.length;
    if (!touches(sel, m.index, to) && free(m.index, to)) {
      const inner = text.slice(m.index, to);
      const path = /\\includegraphics(?:\[[^\]]*\])?\{([^}]*)\}/.exec(inner)?.[1] || '';
      const capStart = inner.indexOf('\\caption{');
      const caption = capStart >= 0 ? readGroup(inner, capStart + 8)?.content || '' : '';
      decos.push(Decoration.replace({ widget: new FigureWidget(path, caption) }).range(m.index, to));
      taken.push([m.index, to]);
    }
    figRe.lastIndex = to;
  }

  const cmdRe = /\\([A-Za-z]+)\*?(?=\{)/g;
  while ((m = cmdRe.exec(text))) {
    const name = m[1];
    const level = SECTION_LEVELS[name];
    const cls = level !== undefined ? `cm-vis-h cm-vis-h${Math.min(level, 4)}` : STYLE_CMDS[name];
    if (!cls) continue;
    const open = m.index + m[0].length;
    const g = readGroup(text, open);
    if (!g || !free(m.index, g.end)) continue;
    const contentFrom = open + 1;
    const contentTo = g.end - 1;
    if (contentTo <= contentFrom) continue;
    if (level !== undefined) decos.push(Decoration.line({ class: 'cm-vis-heading-line' }).range(state.doc.lineAt(m.index).from));
    decos.push(Decoration.mark({ class: cls }).range(contentFrom, contentTo));
    if (!touches(sel, m.index, g.end)) {
      decos.push(hidden.range(m.index, contentFrom));
      decos.push(hidden.range(contentTo, g.end));
    }
  }

  const itemRe = /\\item\b(\[[^\]]*\])?\s?/g;
  while ((m = itemRe.exec(text))) {
    const to = m.index + m[0].length;
    if (touches(sel, m.index, to) || !free(m.index, to)) continue;
    decos.push(Decoration.replace({ widget: new TextWidget(m[1] ? m[1].slice(1, -1) + ' ' : '• ', 'cm-vis-bullet') }).range(m.index, to));
  }

  const envRe = /\\(begin|end)\{(itemize|enumerate|description|center|document|abstract|quote)\}/g;
  while ((m = envRe.exec(text))) {
    if (free(m.index, m.index + m[0].length)) decos.push(Decoration.mark({ class: 'cm-vis-muted' }).range(m.index, m.index + m[0].length));
  }

  return Decoration.set(decos, true);
}

const visualField = StateField.define({
  create: build,
  update: (deco, tr) => (tr.docChanged || tr.selection ? build(tr.state) : deco),
  provide: (f) => EditorView.decorations.from(f),
});

export function visualMode() {
  return [mathRangesField, visualField, EditorView.contentAttributes.of({ class: 'cm-visual' })];
}
