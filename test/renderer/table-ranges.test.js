import { describe, it, expect } from 'vitest';
import { generateTable, generateFigure } from '../../src/renderer/lib/table.js';
import { mapPos, mapRange, reanchor } from '../../src/renderer/lib/ranges.js';
import { recordChanges } from '../../src/renderer/lib/track.js';

describe('generateTable', () => {
  it('builds a bordered table with header row, caption and label', () => {
    expect(generateTable(2, 2, { caption: 'Results', label: 'tab:r' })).toBe([
      '\\begin{table}[h]',
      '  \\centering',
      '  \\begin{tabular}{|c|c|}',
      '    \\hline',
      '    Header 1 & Header 2 \\\\',
      '    \\hline',
      '     &  \\\\',
      '    \\hline',
      '  \\end{tabular}',
      '  \\caption{Results}',
      '  \\label{tab:r}',
      '\\end{table}',
    ].join('\n'));
  });

  it('builds a plain tabular without borders', () => {
    expect(generateTable(1, 3, { borders: false, header: false, float: false, cells: [['a', 'b', 'c']] }))
      .toBe('\\begin{tabular}{ccc}\n  a & b & c \\\\\n\\end{tabular}');
  });

  it('rejects invalid sizes', () => {
    expect(() => generateTable(0, 2)).toThrow(RangeError);
  });

  it('builds a figure', () => {
    expect(generateFigure({ path: 'img/a.png', caption: 'A', label: 'fig:a', width: '0.5' })).toContain(
      '\\includegraphics[width=0.5\\linewidth]{img/a.png}',
    );
  });
});

describe('range mapping', () => {
  // Comment over "world" in "hello world!"
  const range = { from: 6, to: 11, quote: 'world' };

  it('shifts with edits before the range and ignores edits after it', () => {
    expect(mapRange(range, [{ fromA: 0, toA: 0, insLen: 3 }])).toMatchObject({ from: 9, to: 14 });
    expect(mapRange(range, [{ fromA: 11, toA: 12, insLen: 0 }])).toMatchObject({ from: 6, to: 11 });
  });

  it('does not grow when typing at either edge, grows when typing inside', () => {
    expect(mapRange(range, [{ fromA: 6, toA: 6, insLen: 2 }])).toMatchObject({ from: 8, to: 13 });
    expect(mapRange(range, [{ fromA: 11, toA: 11, insLen: 2 }])).toMatchObject({ from: 6, to: 11 });
    expect(mapRange(range, [{ fromA: 8, toA: 8, insLen: 2 }])).toMatchObject({ from: 6, to: 13 });
  });

  it('collapses when the whole range is deleted and clamps partial deletes', () => {
    expect(mapRange(range, [{ fromA: 4, toA: 12, insLen: 0 }])).toMatchObject({ from: 4, to: 4 });
    expect(mapRange(range, [{ fromA: 0, toA: 8, insLen: 0 }])).toMatchObject({ from: 0, to: 3 });
  });

  it('handles several changes in one transaction', () => {
    const changes = [{ fromA: 0, toA: 5, insLen: 2 }, { fromA: 7, toA: 7, insLen: 1 }];
    expect(mapRange(range, changes)).toMatchObject({ from: 3, to: 9 });
    expect(mapPos(12, changes)).toBe(10);
  });

  it('reanchors by quote after an external edit', () => {
    expect(reanchor(range, 'say: hello world!')).toMatchObject({ from: 11, to: 16 });
    expect(reanchor(range, 'gone')).toBeNull();
  });
});

describe('track changes', () => {
  let n = 0;
  const ctx = { author: 'Me', now: 't', newId: () => `id${++n}` };

  it('merges consecutive typing into one insert mark', () => {
    let items = recordChanges([], 'a.tex', [{ fromA: 2, toA: 2, fromB: 2, toB: 3, deleted: '', inserted: 'x' }], ctx);
    items = recordChanges(items, 'a.tex', [{ fromA: 3, toA: 3, fromB: 3, toB: 4, deleted: '', inserted: 'y' }], ctx);
    expect(items).toHaveLength(1);
    expect(items[0]).toMatchObject({ kind: 'insert', from: 2, to: 4 });
  });

  it('removes own insertions without leaving a delete mark', () => {
    let items = [{ id: 'i', type: 'change', kind: 'insert', file: 'a.tex', from: 2, to: 4 }];
    items = recordChanges(items, 'a.tex', [{ fromA: 2, toA: 4, fromB: 2, toB: 2, deleted: 'xy', inserted: '' }], ctx);
    expect(items).toEqual([]);
  });

  it('merges repeated backspaces into one delete mark in reading order', () => {
    // "abc" -> backspace c -> backspace b
    let items = recordChanges([], 'a.tex', [{ fromA: 2, toA: 3, fromB: 2, toB: 2, deleted: 'c', inserted: '' }], ctx);
    items = recordChanges(items, 'a.tex', [{ fromA: 1, toA: 2, fromB: 1, toB: 1, deleted: 'b', inserted: '' }], ctx);
    expect(items).toHaveLength(1);
    expect(items[0]).toMatchObject({ kind: 'delete', from: 1, text: 'bc' });
  });

  it('keeps items of other files untouched', () => {
    const other = { id: 'o', file: 'b.tex', from: 0, to: 3, quote: 'abc' };
    const items = recordChanges([other], 'a.tex', [{ fromA: 0, toA: 0, fromB: 0, toB: 1, deleted: '', inserted: 'z' }], ctx);
    expect(items[0]).toBe(other);
  });
});
