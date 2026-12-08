export const TEXT_EXT = /\.(tex|bib|cls|sty|bst|bbx|cbx|cfg|def|ltx|dtx|ins|txt|md|csv|tsv|json|ya?ml|xml|lua|py|r|tikz|pgf|latexmkrc|gitignore)$/i;

export const isTextPath = (p) => TEXT_EXT.test(p);

export const joinPath = (dir, name) => (dir ? `${dir}/${name}` : name);
export const baseName = (p) => p.slice(p.lastIndexOf('/') + 1);
export const dirName = (p) => (p.includes('/') ? p.slice(0, p.lastIndexOf('/')) : '');
