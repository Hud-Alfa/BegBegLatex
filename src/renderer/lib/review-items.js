// Review items as PUT /comments accepts them. The server rejects the whole list when one item is
// invalid, so a single bad item would block every later save.

export function newComment({ id, file, from, to, quote, text, author, createdAt = new Date().toISOString() }) {
  return { id, type: 'comment', file, from, to, quote: quote ?? '', text: text ?? '', author, createdAt, resolved: false, replies: [] };
}

const str = (v) => typeof v === 'string';
const pos = (v) => Number.isInteger(v) && v >= 0;

// Repairs what can be inferred (missing type, replies) and drops the rest, including duplicate ids.
export function sanitizeReview(list) {
  return sanitizeReport(list).items;
}

// Same as sanitizeReview, plus how many items were dropped or changed so the caller can warn.
export function sanitizeReport(list) {
  if (!Array.isArray(list)) return { items: [], dropped: 0, repaired: 0 };
  const seen = new Set();
  const out = [];
  let repaired = 0;
  for (const it of list) {
    if (!it || typeof it !== 'object' || !str(it.id) || !it.id || seen.has(it.id)) continue;
    if (!str(it.file) || !it.file || !pos(it.from) || !pos(it.to) || it.to < it.from) continue;
    const type = it.type ?? (it.kind ? 'change' : 'comment');
    if (type === 'change' && it.kind !== 'insert' && it.kind !== 'delete') continue;
    if (type !== 'change' && type !== 'comment') continue;
    seen.add(it.id);
    const fixed = {
      ...it,
      type,
      quote: str(it.quote) ? it.quote : '',
      text: str(it.text) ? it.text : '',
      replies: Array.isArray(it.replies) ? it.replies.filter((r) => r && str(r.id) && r.id) : [],
    };
    if (it.type !== fixed.type || it.quote !== fixed.quote || it.text !== fixed.text
      || !Array.isArray(it.replies) || it.replies.length !== fixed.replies.length) {
      repaired++;
    }
    out.push(fixed);
  }
  return { items: out, dropped: list.length - out.length, repaired };
}

export function sanitizeNotice(dropped, repaired) {
  const n = (c, rest) => `${c} comment${c === 1 ? '' : 's'} ${rest}`;
  const parts = [];
  if (dropped) parts.push(n(dropped, dropped === 1 ? 'could not be saved and was removed' : 'could not be saved and were removed'));
  if (repaired) parts.push(n(repaired, repaired === 1 ? 'was repaired before saving' : 'were repaired before saving'));
  return parts.join('; ');
}
