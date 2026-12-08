import { StateField, StateEffect, Annotation, Facet, Transaction } from '@codemirror/state';
import { Decoration, EditorView, WidgetType } from '@codemirror/view';
import { mapItems, recordChanges, isChange } from '../lib/track.js';
import { changesFromCodeMirror } from '../lib/ranges.js';

export const fileFacet = Facet.define({ combine: (v) => v[0] || '' });
export const setReviewItems = StateEffect.define();
export const focusReviewItem = StateEffect.define();
// Marks edits made by accept/reject so they are not recorded as new tracked changes.
export const reviewInternal = Annotation.define();

class DeletedWidget extends WidgetType {
  constructor(text, id) {
    super();
    this.text = text;
    this.id = id;
  }

  eq(o) { return o.text === this.text && o.id === this.id; }

  toDOM() {
    const el = document.createElement('del');
    el.className = 'cm-track-del';
    el.dataset.reviewId = this.id;
    el.textContent = this.text.length > 80 ? `${this.text.slice(0, 80)}…` : this.text;
    el.title = 'Tracked deletion';
    return el;
  }
}

// opts: {isTracking():bool, author():string, newId():string}
export function reviewExtension(opts) {
  const field = StateField.define({
    create: () => ({ items: [], focused: null }),
    update(value, tr) {
      let { items, focused } = value;
      for (const e of tr.effects) {
        if (e.is(setReviewItems)) items = e.value;
        if (e.is(focusReviewItem)) focused = e.value;
      }
      if (tr.docChanged) {
        const file = tr.state.facet(fileFacet);
        const userEdit = tr.annotation(Transaction.userEvent) && !tr.annotation(reviewInternal);
        if (opts.isTracking() && userEdit) {
          const changes = [];
          tr.changes.iterChanges((fromA, toA, fromB, toB, inserted) => {
            changes.push({ fromA, toA, fromB, toB, deleted: tr.startState.sliceDoc(fromA, toA), inserted: inserted.toString() });
          });
          items = recordChanges(items, file, changes, { author: opts.author(), now: new Date().toISOString(), newId: opts.newId });
        } else {
          items = mapItems(items, changesFromCodeMirror(tr.changes));
        }
      }
      return items === value.items && focused === value.focused ? value : { items, focused };
    },
    provide: (f) => EditorView.decorations.from(f, ({ items, focused }) => {
      const decos = [];
      for (const it of items) {
        const active = it.id === focused ? ' is-focused' : '';
        if (isChange(it)) {
          if (it.kind === 'insert' && it.to > it.from) decos.push(Decoration.mark({ class: `cm-track-ins${active}`, attributes: { 'data-review-id': it.id } }).range(it.from, it.to));
          if (it.kind === 'delete') decos.push(Decoration.widget({ widget: new DeletedWidget(it.text || '', it.id), side: -1 }).range(it.from));
        } else if (!it.resolved && it.to > it.from) {
          decos.push(Decoration.mark({ class: `cm-comment-range${active}`, attributes: { 'data-review-id': it.id } }).range(it.from, it.to));
        }
      }
      return Decoration.set(decos, true);
    }),
  });
  return field;
}
