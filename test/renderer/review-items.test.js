import { describe, it, expect } from 'vitest';
import { newComment, sanitizeReview } from '../../src/renderer/lib/review-items.js';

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
