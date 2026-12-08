import { describe, it, expect } from 'vitest';
import { newComment, sanitizeReview, sanitizeReport, sanitizeNotice } from '../../src/renderer/lib/review-items.js';

describe('newComment', () => {
  it('includes type: comment, which PUT /comments requires', () => {
    const c = newComment({ id: 'c1', file: 'main.tex', from: 0, to: 4, quote: 'word', text: 'hi', author: 'You' });
    expect(c).toMatchObject({ id: 'c1', type: 'comment', file: 'main.tex', from: 0, to: 4, resolved: false, replies: [] });
    expect(typeof c.createdAt).toBe('string');
  });
});

describe('sanitizeReview', () => {
  it('repairs items saved without a type', () => {
    const [c, ch] = sanitizeReview([
      { id: 'a', file: 'main.tex', from: 0, to: 1, text: 'x' },
      { id: 'b', file: 'main.tex', from: 2, to: 2, kind: 'delete', text: 'y' },
    ]);
    expect(c.type).toBe('comment');
    expect(c.replies).toEqual([]);
    expect(ch.type).toBe('change');
  });

  it('drops items the server would reject so they cannot block later saves', () => {
    const out = sanitizeReview([
      null,
      { id: 'ok', type: 'comment', file: 'main.tex', from: 1, to: 3 },
      { id: 'ok', type: 'comment', file: 'main.tex', from: 1, to: 3 },
      { id: 'neg', type: 'comment', file: 'main.tex', from: -1, to: 3 },
      { id: 'rev', type: 'comment', file: 'main.tex', from: 5, to: 3 },
      { id: 'nofile', type: 'comment', from: 0, to: 0 },
      { id: 'badkind', type: 'change', kind: 'move', file: 'main.tex', from: 0, to: 0 },
      { id: 'badtype', type: 'note', file: 'main.tex', from: 0, to: 0 },
    ]);
    expect(out.map((i) => i.id)).toEqual(['ok']);
  });

  it('returns an empty list for a non-array', () => {
    expect(sanitizeReview(undefined)).toEqual([]);
  });
});

describe('sanitizeReport', () => {
  const ok = { id: 'a', type: 'comment', file: 'main.tex', from: 0, to: 2, quote: '', text: 'x', replies: [] };

  it('counts dropped and repaired items', () => {
    const r = sanitizeReport([ok, { ...ok, id: 'b', from: -1 }, { ...ok, id: 'c', replies: undefined }]);
    expect(r.items.map((i) => i.id)).toEqual(['a', 'c']);
    expect(r).toMatchObject({ dropped: 1, repaired: 1 });
  });

  it('reports nothing for a clean list', () => {
    expect(sanitizeReport([ok])).toMatchObject({ dropped: 0, repaired: 0 });
  });
});

describe('sanitizeNotice', () => {
  it('words singular and plural', () => {
    expect(sanitizeNotice(1, 0)).toBe('1 comment could not be saved and was removed');
    expect(sanitizeNotice(2, 0)).toBe('2 comments could not be saved and were removed');
    expect(sanitizeNotice(1, 3)).toContain('3 comments were repaired before saving');
  });
});
