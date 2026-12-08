import { mapPos, mapRange } from './ranges.js';

// Review items live in comments.json. Comments: {id, file, from, to, quote, text, ...}.
// Tracked changes: {id, type:'change', kind:'insert'|'delete', file, from, to, text, author, createdAt}.
// A delete mark is a point (from === to) that remembers the removed text.

export function isChange(item) {
  return item.type === 'change';
}

export function mapItems(items, changes) {
  return items.map((it) => {
    if (isChange(it) && it.kind === 'delete') {
      const p = mapPos(it.from, changes, -1);
      return { ...it, from: p, to: p };
    }
    return mapRange(it, changes);
  });
}

function uncoveredText(fromA, toA, deleted, inserts) {
  const segs = [[fromA, toA]];
  for (const m of inserts) {
    for (let i = segs.length - 1; i >= 0; i--) {
      const [a, b] = segs[i];
      const lo = Math.max(a, m.from), hi = Math.min(b, m.to);
      if (lo >= hi) continue;
      const repl = [];
      if (a < lo) repl.push([a, lo]);
      if (hi < b) repl.push([hi, b]);
      segs.splice(i, 1, ...repl);
    }
  }
  return segs.sort((x, y) => x[0] - y[0]).map(([a, b]) => deleted.slice(a - fromA, b - fromA)).join('');
}

// changes: [{fromA, toA, fromB, toB, deleted, inserted}] from one transaction, sorted.
export function recordChanges(items, file, changes, { author, now, newId }) {
  const simple = changes.map((c) => ({ fromA: c.fromA, toA: c.toA, insLen: c.toB - c.fromB }));
  const ownBefore = items.filter((it) => it.file === file && isChange(it) && it.kind === 'insert');
  let next = items.map((it) => (it.file === file ? mapItems([it], simple)[0] : it));

  for (const c of changes) {
    if (c.deleted) {
      const text = uncoveredText(c.fromA, c.toA, c.deleted, ownBefore);
      if (text) {
        const mergeIdx = next.findIndex((it) => it.file === file && isChange(it) && it.kind === 'delete' && it.from === c.fromB);
        if (mergeIdx >= 0) {
          const old = items.find((it) => it.id === next[mergeIdx].id);
          // Backspace removes text before the mark, forward delete removes text after it.
          const prepend = old && old.from === c.toA;
          const merged = prepend ? text + next[mergeIdx].text : next[mergeIdx].text + text;
          next[mergeIdx] = { ...next[mergeIdx], text: merged };
        } else {
          next.push({ id: newId(), type: 'change', kind: 'delete', file, from: c.fromB, to: c.fromB, text, author, createdAt: now });
        }
      }
    }
    if (c.inserted) {
      const ins = next.filter((it) => it.file === file && isChange(it) && it.kind === 'insert');
      if (ins.some((m) => m.from <= c.fromB && m.to >= c.toB && m.to > m.from)) continue;
      const adj = ins.find((m) => m.to === c.fromB || m.from === c.toB);
      if (adj) {
        const i = next.indexOf(adj);
        next[i] = { ...adj, from: Math.min(adj.from, c.fromB), to: Math.max(adj.to, c.toB) };
      } else {
        next.push({ id: newId(), type: 'change', kind: 'insert', file, from: c.fromB, to: c.toB, author, createdAt: now });
      }
    }
  }
  return next.filter((it) => !(it.file === file && isChange(it) && it.kind === 'insert' && it.from >= it.to));
}
