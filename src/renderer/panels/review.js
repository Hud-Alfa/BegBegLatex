import { h, button, clear, relativeTime, nextId } from '../ui/dom.js';
import { stateView } from '../ui/overlay.js';
import { isChange } from '../lib/track.js';

function textForm({ label, placeholder, submitText, onSubmit, onCancel }) {
  const id = nextId('review-text');
  const ta = h('textarea', { id, class: 'input textarea', rows: '3', placeholder });
  const submit = () => {
    const v = ta.value.trim();
    if (!v) { ta.focus(); return; }
    onSubmit(v);
  };
  ta.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) { e.preventDefault(); submit(); }
    if (e.key === 'Escape') { e.preventDefault(); onCancel(); }
  });
  const form = h('form', { class: 'review-form', onsubmit: (e) => { e.preventDefault(); submit(); } },
    h('label', { for: id, class: 'sr-only' }, label),
    ta,
    h('div', { class: 'form-actions' },
      button('Cancel', onCancel, { variant: 'ghost', class: 'btn-sm' }),
      button(submitText, submit, { variant: 'primary', class: 'btn-sm' }),
    ));
  setTimeout(() => ta.focus(), 0);
  return form;
}

// handlers: {items(), currentFile(), selection() -> {file,from,to,text}|null, add(comment), update(id, patch),
//            remove(id), accept(id), reject(id), acceptAll(file), rejectAll(file), jump(item), tracking(), setTracking(on), author()}
export class ReviewPanel {
  constructor(handlers) {
    this.hd = handlers;
    this.composing = null;
    this.replyTo = null;
    this.showResolved = false;
    this.trackInput = h('input', { type: 'checkbox', role: 'switch', id: 'track-switch', onchange: (e) => this.hd.setTracking(e.target.checked) });
    this.addBtn = button('Add comment', () => this.startComment(), { variant: 'secondary', class: 'btn-sm', iconName: 'comment' });
    this.content = h('div', { class: 'review-content' });
    this.el = h('section', { class: 'side-panel review-panel', 'aria-label': 'Review' },
      h('div', { class: 'panel-header' }, h('h2', { class: 'panel-title' }, 'Review')),
      h('div', { class: 'review-toolbar' },
        h('label', { class: 'switch', for: 'track-switch' }, this.trackInput, h('span', { class: 'switch-track', 'aria-hidden': 'true' }), 'Track changes'),
        this.addBtn,
      ),
      this.content,
    );
  }

  startComment() {
    const sel = this.hd.selection();
    if (!sel || !sel.text) {
      this.composing = { error: 'Select some text in the editor first.' };
    } else {
      this.composing = sel;
    }
    this.render();
  }

  render() {
    this.trackInput.checked = this.hd.tracking();
    clear(this.content);
    if (this.composing) {
      if (this.composing.error) {
        this.content.append(h('p', { class: 'notice notice-info', role: 'status' }, this.composing.error));
        this.composing = null;
      } else {
        const sel = this.composing;
        this.content.append(h('div', { class: 'review-card is-new' },
          h('blockquote', { class: 'review-quote' }, sel.text.slice(0, 200)),
          textForm({
            label: 'Comment text', placeholder: 'Write a comment', submitText: 'Comment',
            onSubmit: (text) => { this.composing = null; this.hd.add({ file: sel.file, from: sel.from, to: sel.to, quote: sel.text, text }); },
            onCancel: () => { this.composing = null; this.render(); },
          })));
      }
    }
    const file = this.hd.currentFile();
    const all = this.hd.items();
    const changes = all.filter((i) => isChange(i) && i.file === file);
    const comments = all.filter((i) => !isChange(i) && (this.showResolved || !i.resolved));
    const resolvedCount = all.filter((i) => !isChange(i) && i.resolved).length;

    if (changes.length) {
      this.content.append(h('div', { class: 'review-section-head' },
        h('h3', { class: 'review-section-title' }, `Changes in ${file} (${changes.length})`),
        h('div', { class: 'panel-actions' },
          button('Accept all', () => this.hd.acceptAll(file), { variant: 'ghost', class: 'btn-sm' }),
          button('Reject all', () => this.hd.rejectAll(file), { variant: 'ghost', class: 'btn-sm' }),
        )));
      for (const c of changes.sort((a, b) => a.from - b.from)) this.content.append(this.changeCard(c));
    }

    this.content.append(h('div', { class: 'review-section-head' },
      h('h3', { class: 'review-section-title' }, `Comments (${comments.length})`),
      resolvedCount ? button(this.showResolved ? 'Hide resolved' : `Show resolved (${resolvedCount})`, () => { this.showResolved = !this.showResolved; this.render(); }, { variant: 'ghost', class: 'btn-sm' }) : null));
    if (!comments.length) {
      this.content.append(stateView('empty', 'No comments. Select text and choose Add comment.'));
      return;
    }
    const order = (i) => (i.file === file ? 0 : 1);
    for (const c of comments.sort((a, b) => order(a) - order(b) || a.file.localeCompare(b.file) || a.from - b.from)) {
      this.content.append(this.commentCard(c, c.file !== file));
    }
  }

  changeCard(c) {
    const label = c.kind === 'insert' ? 'Added' : 'Deleted';
    const text = c.kind === 'insert' ? (this.hd.textOf(c) ?? '') : c.text;
    return h('article', { class: `review-card change-${c.kind}`, dataset: { id: c.id } },
      h('button', { type: 'button', class: 'review-jump', onclick: () => this.hd.jump(c) },
        h('span', { class: 'review-meta' }, `${label} by ${c.author || 'Unknown'} · ${relativeTime(c.createdAt)}`),
        h('span', { class: `review-change-text ${c.kind}` }, text.length > 160 ? `${text.slice(0, 160)}…` : text || '(whitespace)')),
      h('div', { class: 'form-actions' },
        button('Reject', () => this.hd.reject(c.id), { variant: 'ghost', class: 'btn-sm' }),
        button('Accept', () => this.hd.accept(c.id), { variant: 'secondary', class: 'btn-sm' })));
  }

  commentCard(c, otherFile) {
    const replies = c.replies || [];
    const card = h('article', { class: `review-card ${c.resolved ? 'is-resolved' : ''}`, dataset: { id: c.id } },
      h('button', { type: 'button', class: 'review-jump', onclick: () => this.hd.jump(c) },
        otherFile ? h('span', { class: 'review-file' }, c.file) : null,
        c.quote ? h('blockquote', { class: 'review-quote' }, c.quote.slice(0, 200)) : null),
      h('div', { class: 'review-message' },
        h('span', { class: 'review-meta' }, `${c.author || 'Unknown'} · ${relativeTime(c.createdAt)}`),
        h('p', {}, c.text)),
      replies.map((r) => h('div', { class: 'review-message is-reply' },
        h('span', { class: 'review-meta' }, `${r.author || 'Unknown'} · ${relativeTime(r.createdAt)}`),
        h('p', {}, r.text))),
    );
    if (this.replyTo === c.id) {
      card.append(textForm({
        label: 'Reply text', placeholder: 'Reply', submitText: 'Reply',
        onSubmit: (text) => {
          this.replyTo = null;
          this.hd.update(c.id, { replies: [...replies, { id: nextId('r') + Date.now(), text, author: this.hd.author(), createdAt: new Date().toISOString() }] });
        },
        onCancel: () => { this.replyTo = null; this.render(); },
      }));
    } else {
      card.append(h('div', { class: 'form-actions' },
        button('Delete', () => this.hd.remove(c.id), { variant: 'ghost', class: 'btn-sm' }),
        c.resolved ? null : button('Reply', () => { this.replyTo = c.id; this.render(); }, { variant: 'ghost', class: 'btn-sm' }),
        button(c.resolved ? 'Reopen' : 'Resolve', () => this.hd.update(c.id, { resolved: !c.resolved }), { variant: 'secondary', class: 'btn-sm' })));
    }
    return card;
  }

  highlight(id) {
    for (const el of this.content.querySelectorAll('.review-card.is-focused')) el.classList.remove('is-focused');
    const el = this.content.querySelector(`.review-card[data-id="${CSS.escape(id)}"]`);
    if (el) { el.classList.add('is-focused'); el.scrollIntoView({ block: 'nearest' }); }
  }
}
