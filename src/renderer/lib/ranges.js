// Maps document positions through a set of changes expressed in the pre-change document
// (CodeMirror's iterChanges shape): [{fromA, toA, insLen}], sorted and non-overlapping.

export function mapPos(pos, changes, assoc = -1) {
  let offset = 0;
  for (const c of changes) {
    if (c.fromA > pos) break;
    const delLen = c.toA - c.fromA;
    if (c.toA < pos) { offset += c.insLen - delLen; continue; }
    if (delLen === 0) {
      // Pure insertion exactly at pos.
      if (assoc < 0) break;
      offset += c.insLen;
      continue;
    }
    if (pos === c.fromA) break;
    if (pos === c.toA) { offset += c.insLen - delLen; continue; }
    return c.fromA + offset + (assoc < 0 ? 0 : c.insLen);
  }
  return pos + offset;
}

// Ranges do not grow when text is typed at either edge.
export function mapRange(range, changes) {
  const from = mapPos(range.from, changes, 1);
  let to = mapPos(range.to, changes, -1);
  if (to < from) to = from;
  return { ...range, from, to };
}

// After an external change, find the quoted text again, preferring the occurrence nearest the old position.
export function reanchor(range, text) {
  if (range.quote == null) return range;
  if (text.slice(range.from, range.to) === range.quote) return range;
  if (!range.quote) return null;
  let best = -1;
  let idx = text.indexOf(range.quote);
  while (idx >= 0) {
    if (best < 0 || Math.abs(idx - range.from) < Math.abs(best - range.from)) best = idx;
    idx = text.indexOf(range.quote, idx + 1);
  }
  if (best < 0) return null;
  return { ...range, from: best, to: best + range.quote.length };
}

export function changesFromCodeMirror(changeSet) {
  const out = [];
  changeSet.iterChanges((fromA, toA, fromB, toB) => out.push({ fromA, toA, insLen: toB - fromB }));
  return out;
}
