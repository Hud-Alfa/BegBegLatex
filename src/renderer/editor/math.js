import { StateField } from '@codemirror/state';
import { showTooltip, hoverTooltip, WidgetType } from '@codemirror/view';
import katex from 'katex';
import { findMathRanges, mathAt } from '../lib/latex.js';

export const mathRangesField = StateField.define({
  create: (state) => findMathRanges(state.doc.toString()),
  update: (value, tr) => (tr.docChanged ? findMathRanges(tr.state.doc.toString()) : value),
});

export function renderMath(tex, display, el) {
  try {
    katex.render(tex, el, { displayMode: display, throwOnError: false, strict: 'ignore', trust: false, output: 'html' });
  } catch (e) {
    el.textContent = e.message;
    el.classList.add('math-error');
  }
  return el;
}

function mathSource(state, r) {
  const content = state.sliceDoc(r.contentFrom, r.contentTo);
  // Environments like align need their wrapper so KaTeX lays out rows and alignment.
  if (r.env && /^(align|gather|multline|eqnarray)/.test(r.env)) {
    const env = r.env.replace('multline', 'gather').replace('eqnarray', 'align');
    return `\\begin{${env}}${content}\\end{${env}}`;
  }
  return content.replace(/\\label\{[^}]*\}/g, '');
}

function tooltipFor(state, r, pos) {
  return {
    pos,
    above: true,
    arrow: false,
    create: () => {
      const dom = document.createElement('div');
      dom.className = 'cm-math-preview';
      renderMath(mathSource(state, r), true, dom);
      return { dom };
    },
  };
}

const cursorMathTooltip = StateField.define({
  create: () => null,
  update(value, tr) {
    if (!tr.docChanged && !tr.selection) return value;
    const sel = tr.state.selection.main;
    if (!sel.empty) return null;
    const r = mathAt(tr.state.field(mathRangesField), sel.head);
    if (!r || r.contentTo <= r.contentFrom) return null;
    return tooltipFor(tr.state, r, r.from);
  },
  provide: (f) => showTooltip.from(f),
});

const hoverMath = hoverTooltip((view, pos) => {
  const r = mathAt(view.state.field(mathRangesField), pos);
  if (!r || r.contentTo <= r.contentFrom) return null;
  const sel = view.state.selection.main;
  if (sel.empty && mathAt([r], sel.head)) return null;
  return { ...tooltipFor(view.state, r, r.from), end: r.to };
}, { hoverTime: 350 });

export function mathPreview() {
  return [mathRangesField, cursorMathTooltip, hoverMath];
}

export class MathWidget extends WidgetType {
  constructor(tex, display) {
    super();
    this.tex = tex;
    this.display = display;
  }

  eq(other) {
    return other.tex === this.tex && other.display === this.display;
  }

  toDOM() {
    const el = document.createElement('span');
    el.className = this.display ? 'cm-vis-math cm-vis-math-display' : 'cm-vis-math';
    return renderMath(this.tex, this.display, el);
  }

  ignoreEvent() {
    return false;
  }
}

export { mathSource };
