// Pure LaTeX text analysis. No DOM, no CodeMirror: unit tested in test/renderer.

export const SECTION_LEVELS = {
  part: 0, chapter: 1, section: 2, subsection: 3, subsubsection: 4, paragraph: 5, subparagraph: 6,
};

// Index of the first unescaped % on a line, or -1.
export function commentStart(line) {
  for (let i = 0; i < line.length; i++) {
    if (line[i] !== '%') continue;
    let bs = 0;
    for (let j = i - 1; j >= 0 && line[j] === '\\'; j--) bs++;
    if (bs % 2 === 0) return i;
  }
  return -1;
}

// Replaces comments with spaces so offsets stay valid.
export function maskComments(text) {
  return text.split('\n').map((line) => {
    const c = commentStart(line);
    return c < 0 ? line : line.slice(0, c) + ' '.repeat(line.length - c);
  }).join('\n');
}

// Reads a balanced {...} group starting at text[pos] === '{'. Returns {content, end} or null.
export function readGroup(text, pos, open = '{', close = '}') {
  if (text[pos] !== open) return null;
  let depth = 0;
  for (let i = pos; i < text.length; i++) {
    const ch = text[i];
    if (ch === '\\') { i++; continue; }
    if (ch === open) depth++;
    else if (ch === close && --depth === 0) return { content: text.slice(pos + 1, i), end: i + 1 };
  }
  return null;
}

function lineStarts(text) {
  const starts = [0];
  for (let i = 0; i < text.length; i++) if (text[i] === '\n') starts.push(i + 1);
  return starts;
}

function lineOf(starts, pos) {
  let lo = 0, hi = starts.length - 1;
  while (lo < hi) {
    const mid = (lo + hi + 1) >> 1;
    if (starts[mid] <= pos) lo = mid; else hi = mid - 1;
  }
  return lo + 1;
}

const SECTION_RE = /\\(part|chapter|section|subsection|subsubsection|paragraph|subparagraph)(\*?)\s*(\[[^\]]*\])?\s*(?=\{)/g;

export function extractSections(text, file = '') {
  const src = maskComments(text);
  const starts = lineStarts(src);
  const out = [];
  SECTION_RE.lastIndex = 0;
  let m;
  while ((m = SECTION_RE.exec(src))) {
    const g = readGroup(src, m.index + m[0].length);
    if (!g) continue;
    out.push({
      level: SECTION_LEVELS[m[1]],
      kind: m[1],
      starred: m[2] === '*',
      title: g.content.replace(/\s+/g, ' ').trim(),
      file,
      line: lineOf(starts, m.index),
      pos: m.index,
    });
  }
  return out;
}

const INCLUDE_RE = /\\(input|include|subfile)\s*\{([^}]+)\}/g;

export function extractIncludes(text) {
  const src = maskComments(text);
  const out = [];
  INCLUDE_RE.lastIndex = 0;
  let m;
  while ((m = INCLUDE_RE.exec(src))) out.push({ pos: m.index, target: m[2].trim() });
  return out;
}

export function resolveTexPath(target, files) {
  const clean = target.replace(/^\.\//, '');
  if (clean in files) return clean;
  if (!clean.endsWith('.tex') && clean + '.tex' in files) return clean + '.tex';
  return null;
}

// Outline across \input/\include starting at mainFile; falls back to every .tex file in order.
export function buildOutline(files, mainFile) {
  const visited = new Set();
  const walk = (path) => {
    if (visited.has(path) || !(path in files)) return [];
    visited.add(path);
    const text = files[path];
    const items = [
      ...extractSections(text, path).map((s) => ({ ...s, kindOf: 'section' })),
      ...extractIncludes(text).map((i) => ({ ...i, kindOf: 'include' })),
    ].sort((a, b) => a.pos - b.pos);
    const out = [];
    for (const it of items) {
      if (it.kindOf === 'section') {
        const { kindOf, pos, ...rest } = it;
        out.push(rest);
      } else {
        const child = resolveTexPath(it.target, files);
        if (child) out.push(...walk(child));
      }
    }
    return out;
  };
  if (mainFile && mainFile in files) return walk(mainFile);
  return Object.keys(files).filter((p) => p.endsWith('.tex')).sort().flatMap(walk);
}

export function extractLabels(text, file = '') {
  const src = maskComments(text);
  const starts = lineStarts(src);
  const out = [];
  const re = /\\label\s*\{([^}]+)\}/g;
  let m;
  while ((m = re.exec(src))) out.push({ key: m[1].trim(), file, line: lineOf(starts, m.index) });
  return out;
}

function readBibValue(text, pos) {
  while (/\s/.test(text[pos] || '')) pos++;
  if (text[pos] === '{') {
    const g = readGroup(text, pos);
    return g ? { value: g.content, end: g.end } : null;
  }
  if (text[pos] === '"') {
    const end = text.indexOf('"', pos + 1);
    return end < 0 ? null : { value: text.slice(pos + 1, end), end: end + 1 };
  }
  const m = /^[^,}\s]+/.exec(text.slice(pos));
  return m ? { value: m[0], end: pos + m[0].length } : null;
}

export function parseBib(text) {
  const out = [];
  const re = /@(\w+)\s*\{\s*([^,\s]+)\s*,/g;
  let m;
  while ((m = re.exec(text))) {
    const type = m[1].toLowerCase();
    if (type === 'comment' || type === 'string' || type === 'preamble') continue;
    const openBrace = text.indexOf('{', m.index);
    const body = readGroup(text, openBrace);
    const entry = { key: m[2], type };
    if (body) {
      const fieldRe = /([A-Za-z]+)\s*=\s*/g;
      const inner = body.content;
      let f;
      while ((f = fieldRe.exec(inner))) {
        const v = readBibValue(inner, f.index + f[0].length);
        if (!v) break;
        const name = f[1].toLowerCase();
        if (['title', 'author', 'year', 'journal', 'booktitle'].includes(name)) {
          entry[name] = v.value.replace(/[{}]/g, '').replace(/\s+/g, ' ').trim();
        }
        fieldRe.lastIndex = v.end;
      }
      re.lastIndex = body.end;
    }
    out.push(entry);
  }
  return out;
}

// Math regions: [{from, to, contentFrom, contentTo, display}]. Comments are masked first.
const MATH_ENVS = 'equation|equation\\*|align|align\\*|gather|gather\\*|multline|multline\\*|eqnarray|eqnarray\\*|displaymath|math';
const MATH_ENV_RE = new RegExp(`\\\\begin\\{(${MATH_ENVS})\\}`, 'g');

export function findMathRanges(text) {
  const src = maskComments(text);
  const out = [];
  let i = 0;
  const n = src.length;
  while (i < n) {
    const ch = src[i];
    if (ch === '\\') {
      const next = src[i + 1];
      if (next === '(' || next === '[') {
        const close = next === '(' ? '\\)' : '\\]';
        const end = src.indexOf(close, i + 2);
        if (end < 0) { i += 2; continue; }
        out.push({ from: i, to: end + 2, contentFrom: i + 2, contentTo: end, display: next === '[' });
        i = end + 2;
        continue;
      }
      if (src.startsWith('\\begin{', i)) {
        MATH_ENV_RE.lastIndex = i;
        const m = MATH_ENV_RE.exec(src);
        if (m && m.index === i) {
          const endTag = `\\end{${m[1]}}`;
          const end = src.indexOf(endTag, i + m[0].length);
          if (end >= 0) {
            out.push({ from: i, to: end + endTag.length, contentFrom: i + m[0].length, contentTo: end, display: true, env: m[1] });
            i = end + endTag.length;
            continue;
          }
        }
      }
      i += 2;
      continue;
    }
    if (ch === '$') {
      const dbl = src[i + 1] === '$';
      const delim = dbl ? '$$' : '$';
      let j = i + delim.length;
      let end = -1;
      while (j < n) {
        if (src[j] === '\\') { j += 2; continue; }
        if (src.startsWith(delim, j)) { end = j; break; }
        // A blank line ends a paragraph, so an unclosed inline $ never spans it.
        if (!dbl && src[j] === '\n' && src[j + 1] === '\n') break;
        j++;
      }
      if (end < 0) { i += delim.length; continue; }
      out.push({ from: i, to: end + delim.length, contentFrom: i + delim.length, contentTo: end, display: dbl });
      i = end + delim.length;
      continue;
    }
    i++;
  }
  return out;
}

export function mathAt(ranges, pos) {
  return ranges.find((r) => pos > r.from && pos < r.to) || null;
}

// Commands whose arguments are not running text.
const DROP_ARG_CMDS = new Set([
  'label', 'ref', 'eqref', 'pageref', 'autoref', 'cref', 'Cref', 'cite', 'citep', 'citet', 'parencite',
  'textcite', 'autocite', 'nocite', 'includegraphics', 'usepackage', 'documentclass', 'input', 'include',
  'bibliography', 'bibliographystyle', 'addbibresource', 'url', 'hspace', 'vspace', 'setlength', 'newcommand',
  'renewcommand', 'begin', 'end', 'graphicspath', 'pagestyle', 'thispagestyle', 'setcounter', 'hypersetup',
]);

const FLOAT_ENVS = /\\begin\{(figure|figure\*|wrapfigure)\}/g;
const TABLE_ENVS = /\\begin\{(table|table\*)\}/g;

export function wordCount(text) {
  let src = maskComments(text);
  const docStart = src.indexOf('\\begin{document}');
  if (docStart >= 0) src = src.slice(docStart + '\\begin{document}'.length);
  const docEnd = src.indexOf('\\end{document}');
  if (docEnd >= 0) src = src.slice(0, docEnd);

  const headers = extractSections(src).length;
  const figures = (src.match(FLOAT_ENVS) || []).length;
  const tables = (src.match(TABLE_ENVS) || []).length;
  const math = findMathRanges(src);
  const mathInline = math.filter((m) => !m.display).length;
  const mathDisplay = math.length - mathInline;

  let stripped = '';
  let last = 0;
  for (const m of math) { stripped += src.slice(last, m.from) + ' '; last = m.to; }
  stripped += src.slice(last);

  // Drop commands whose arguments are not prose, then unwrap the rest.
  stripped = stripped.replace(/\\([A-Za-z]+)\*?((?:\s*\[[^\]]*\])*)((?:\s*\{[^{}]*\})*)/g, (all, name, _opt, args) => {
    if (DROP_ARG_CMDS.has(name)) return ' ';
    return ' ' + args.replace(/[{}]/g, ' ') + ' ';
  });
  stripped = stripped.replace(/\\./g, ' ').replace(/[{}&~]/g, ' ');
  const words = stripped.match(/[\p{L}\p{N}]+(?:['’-][\p{L}\p{N}]+)*/gu) || [];
  return { words: words.length, headers, figures, tables, mathInline, mathDisplay };
}

// Fold target for the line starting at lineIndex (0-based) in lines[]. Returns {fromLine, toLine} (inclusive end line index) or null.
export function foldRangeForLine(lines, lineIndex) {
  const line = lines[lineIndex];
  const begin = /^\s*\\begin\{([^}]+)\}/.exec(line);
  if (begin && begin[1] !== 'document') {
    const env = begin[1];
    let depth = 0;
    for (let i = lineIndex; i < lines.length; i++) {
      const l = lines[i];
      const c = commentStart(l);
      const code = c < 0 ? l : l.slice(0, c);
      const opens = code.split(`\\begin{${env}}`).length - 1;
      const closes = code.split(`\\end{${env}}`).length - 1;
      depth += opens - closes;
      if (depth <= 0) return i > lineIndex ? { fromLine: lineIndex, toLine: i } : null;
    }
    return null;
  }
  const sec = /^\s*\\(part|chapter|section|subsection|subsubsection|paragraph|subparagraph)\*?[\s[{]/.exec(line);
  if (sec) {
    const level = SECTION_LEVELS[sec[1]];
    let i = lineIndex + 1;
    for (; i < lines.length; i++) {
      const s = /^\s*\\(part|chapter|section|subsection|subsubsection|paragraph|subparagraph)\*?[\s[{]/.exec(lines[i]);
      if (s && SECTION_LEVELS[s[1]] <= level) break;
      if (/^\s*\\end\{document\}/.test(lines[i]) || /^\s*\\(bibliography|printbibliography)\b/.test(lines[i])) break;
    }
    let end = i - 1;
    while (end > lineIndex && lines[end].trim() === '') end--;
    return end > lineIndex ? { fromLine: lineIndex, toLine: end } : null;
  }
  return null;
}

// Symbols that also work in running text; every other palette symbol is math-only.
const TEXT_SAFE_SYMBOLS = new Set(['\\ldots', '\\dagger']);

// Text the symbol palette inserts at pos: wrapped in $...$ when pos is outside math.
export function symbolInsertion(cmd, text, pos) {
  if (TEXT_SAFE_SYMBOLS.has(cmd) || mathAt(findMathRanges(text), pos)) return cmd.endsWith('{}') ? cmd : `${cmd} `;
  return `$${cmd}$`;
}
