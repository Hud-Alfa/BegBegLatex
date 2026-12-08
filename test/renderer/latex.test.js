import { describe, it, expect } from 'vitest';
import {
  commentStart, symbolInsertion, extractSections, buildOutline, extractLabels, parseBib, wordCount,
  findMathRanges, mathAt, foldRangeForLine,
} from '../../src/renderer/lib/latex.js';

describe('commentStart', () => {
  it('ignores escaped percent signs', () => {
    expect(commentStart('50\\% done % note')).toBe(10);
    expect(commentStart('a\\\\% real')).toBe(3);
    expect(commentStart('no comment')).toBe(-1);
  });
});

describe('outline', () => {
  it('extracts sections with nested braces, skipping comments', () => {
    const text = '\\section{Intro to {\\LaTeX}}\n% \\section{Hidden}\n\\subsection*[short]{Details}\n';
    const s = extractSections(text, 'main.tex');
    expect(s.map((x) => [x.level, x.title, x.line])).toEqual([[2, 'Intro to {\\LaTeX}', 1], [3, 'Details', 3]]);
    expect(s[1].starred).toBe(true);
  });

  it('follows \\input and \\include in document order and avoids cycles', () => {
    const files = {
      'main.tex': '\\section{A}\n\\input{chapters/one}\n\\section{C}\n\\include{loop}',
      'chapters/one.tex': '\\subsection{B}',
      'loop.tex': '\\input{main}\\section{D}',
      'unused.tex': '\\section{Nope}',
    };
    const out = buildOutline(files, 'main.tex');
    expect(out.map((x) => `${x.file}:${x.title}`)).toEqual([
      'main.tex:A', 'chapters/one.tex:B', 'main.tex:C', 'loop.tex:D',
    ]);
  });
});

describe('labels and bib', () => {
  it('finds labels with line numbers', () => {
    expect(extractLabels('x\n\\label{eq:1}\n%\\label{no}\n\\label{ fig:a }', 'a.tex'))
      .toEqual([{ key: 'eq:1', file: 'a.tex', line: 2 }, { key: 'fig:a', file: 'a.tex', line: 4 }]);
  });

  it('parses bib entries and skips @string/@comment', () => {
    const bib = `@string{x = "y"}
@article{knuth84,
  author = {Donald E. Knuth},
  title = {Literate {P}rogramming},
  year = 1984,
}
@comment{ignored, nothing}
@book{lamport, title = "LaTeX: A Document Preparation System"}`;
    const e = parseBib(bib);
    expect(e.map((x) => x.key)).toEqual(['knuth84', 'lamport']);
    expect(e[0]).toMatchObject({ type: 'article', author: 'Donald E. Knuth', title: 'Literate Programming', year: '1984' });
    expect(e[1].title).toBe('LaTeX: A Document Preparation System');
  });
});

describe('math ranges', () => {
  it('finds inline, display and environment math', () => {
    const t = 'a $x^2$ b \\(y\\) \\[z\\] $$w$$ \\begin{align*}q\\end{align*} 5\\$ $';
    const r = findMathRanges(t);
    expect(r.map((m) => t.slice(m.contentFrom, m.contentTo))).toEqual(['x^2', 'y', 'z', 'w', 'q']);
    expect(r.map((m) => m.display)).toEqual([false, false, true, true, true]);
    expect(mathAt(r, t.indexOf('x'))?.contentFrom).toBe(3);
    expect(mathAt(r, 0)).toBeNull();
  });

  it('does not let an unclosed $ swallow following paragraphs', () => {
    expect(findMathRanges('costs $5\n\nnext $a$')).toHaveLength(1);
  });
});

describe('wordCount', () => {
  it('counts prose words only inside the document body', () => {
    const t = `\\documentclass{article}
\\usepackage{amsmath}
\\begin{document}
\\section{Intro}
Hello \\textbf{bold} world, it's fine. % not counted
See \\ref{fig:a} and \\cite{knuth}. Math $a+b$ and
\\begin{equation}x=1\\end{equation}
\\begin{figure}\\includegraphics{a.png}\\caption{A cat}\\end{figure}
\\end{document}`;
    expect(wordCount(t)).toEqual({ words: 12, headers: 1, figures: 1, tables: 0, mathInline: 1, mathDisplay: 1 });
  });
});

describe('foldRangeForLine', () => {
  const lines = [
    '\\section{A}', 'text', '\\begin{itemize}', '\\item x', '\\begin{itemize}', '\\item y', '\\end{itemize}',
    '\\end{itemize}', '', '\\subsection{B}', 'more', '', '\\section{C}', 'end',
  ];
  it('folds nested environments to their matching end', () => {
    expect(foldRangeForLine(lines, 2)).toEqual({ fromLine: 2, toLine: 7 });
    expect(foldRangeForLine(lines, 4)).toEqual({ fromLine: 4, toLine: 6 });
  });
  it('folds sections to the next section of the same or higher level', () => {
    expect(foldRangeForLine(lines, 0)).toEqual({ fromLine: 0, toLine: 10 });
    expect(foldRangeForLine(lines, 9)).toEqual({ fromLine: 9, toLine: 10 });
    expect(foldRangeForLine(lines, 1)).toBeNull();
  });
});

describe('symbolInsertion', () => {
  it('wraps a math symbol in $...$ outside math', () => {
    expect(symbolInsertion('\\alpha', 'Text here', 4)).toBe('$\\alpha$');
  });

  it('inserts the bare command inside inline math and math environments', () => {
    expect(symbolInsertion('\\alpha', 'a $x + $ b', 7)).toBe('\\alpha ');
    const env = '\\begin{equation}\n\n\\end{equation}';
    expect(symbolInsertion('\\sum', env, env.indexOf('\n') + 1)).toBe('\\sum ');
    expect(symbolInsertion('\\sqrt{}', 'see \\(  \\)', 7)).toBe('\\sqrt{}');
  });

  it('treats a commented-out $ as text', () => {
    expect(symbolInsertion('\\beta', '% $x$\nplain', 9)).toBe('$\\beta$');
  });

  it('leaves text-safe symbols unwrapped', () => {
    expect(symbolInsertion('\\ldots', 'and so on', 9)).toBe('\\ldots ');
  });
});
