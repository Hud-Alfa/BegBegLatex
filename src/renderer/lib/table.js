// Builds LaTeX table and figure environments.
export function generateTable(rows, cols, opts = {}) {
  const { borders = true, header = true, caption = '', label = '', align = 'c', cells = null, float = true } = opts;
  if (!Number.isInteger(rows) || !Number.isInteger(cols) || rows < 1 || cols < 1) {
    throw new RangeError('rows and cols must be positive integers');
  }
  const spec = Array(cols).fill(align);
  const colSpec = borders ? `|${spec.join('|')}|` : spec.join('');
  const body = [];
  if (borders) body.push('\\hline');
  for (let r = 0; r < rows; r++) {
    const row = [];
    for (let c = 0; c < cols; c++) {
      const v = cells?.[r]?.[c];
      row.push(v != null && v !== '' ? String(v) : (header && r === 0 ? `Header ${c + 1}` : ''));
    }
    body.push(row.join(' & ') + ' \\\\');
    const isHeaderRow = header && r === 0 && rows > 1;
    if (borders && (r === rows - 1 || isHeaderRow)) body.push('\\hline');
    else if (!borders && isHeaderRow) body.push('\\hline');
  }
  const tabular = [`\\begin{tabular}{${colSpec}}`, ...body.map((l) => '  ' + l), '\\end{tabular}'];
  if (!float) return tabular.join('\n');
  const out = ['\\begin{table}[h]', '  \\centering', ...tabular.map((l) => '  ' + l)];
  if (caption || label) out.push(`  \\caption{${caption}}`);
  if (label) out.push(`  \\label{${label}}`);
  out.push('\\end{table}');
  return out.join('\n');
}

export function generateFigure({ path, caption = '', label = '', width = '0.8' }) {
  const out = ['\\begin{figure}[h]', '  \\centering', `  \\includegraphics[width=${width}\\linewidth]{${path}}`];
  if (caption || label) out.push(`  \\caption{${caption}}`);
  if (label) out.push(`  \\label{${label}}`);
  out.push('\\end{figure}');
  return out.join('\n');
}
