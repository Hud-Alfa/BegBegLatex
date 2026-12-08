// Review items as PUT /comments accepts them. The server rejects the whole list when one item is
// invalid, so a single bad item would block every later save.

export function newComment({ id, file, from, to, quote, text, author, createdAt = new Date().toISOString() }) {
  return { id, type: 'comment', file, from, to, quote: quote ?? '', text: text ?? '', author, createdAt, resolved: false, replies: [] };
}

const str = (v) => typeof v === 'string';
const pos = (v) => Number.isInteger(v) && v >= 0;

// Repairs what can be inferred (missing type, replies) and drops the rest, including duplicate ids.
export function sanitizeReview(list) {
  if (!Array.isArray(list)) return [];
  const seen = new Set();
  const out = [];
  for (const it of list) {
    if (!it || typeof it !== 'object' || !str(it.id) || !it.id || seen.has(it.id)) continue;
    if (!str(it.file) || !it.file || !pos(it.from) || !pos(it.to) || it.to < it.from) continue;
    const type = it.type ?? (it.kind ? 'change' : 'comment');
    if (type === 'change' && it.kind !== 'insert' && it.kind !== 'delete') continue;
    if (type !== 'change' && type !== 'comment') continue;
    seen.add(it.id);
    out.push({
      ...it,
      type,
      quote: str(it.quote) ? it.quote : '',
      text: str(it.text) ? it.text : '',
      replies: Array.isArray(it.replies) ? it.replies.filter((r) => r && str(r.id) && r.id) : [],
    });
  }
  return out;
}
