import { snippetCompletion, snippet } from '@codemirror/autocomplete';
import { COMMANDS, ENVIRONMENTS, REF_COMMANDS, CITE_COMMANDS } from '../lib/latex-data.js';

const IMAGE_EXT = /\.(png|jpe?g|pdf|eps|svg|gif)$/i;

const commandOptions = COMMANDS.map((c) => snippetCompletion(c.snippet, {
  label: `\\${c.name}`,
  detail: c.detail,
  type: c.snippet.includes('${') ? 'function' : 'keyword',
}));

// getIndex() -> {labels:[{key,file,line}], bib:[{key,title,author,year}], files:[path]}
export function latexCompletions(getIndex) {
  return (context) => {
    const before = context.state.sliceDoc(Math.max(0, context.pos - 200), context.pos);

    const env = /\\(begin|end)\{([A-Za-z*]*)$/.exec(before);
    if (env) {
      const from = context.pos - env[2].length;
      if (env[1] === 'end') {
        return { from, options: ENVIRONMENTS.map((e) => ({ label: e.name, type: 'type', apply: swallowBrace(`${e.name}}`) })), validFor: /^[A-Za-z*]*$/ };
      }
      // Replace what follows \begin{ so the snippet can add the closing brace and matching \end.
      const options = ENVIRONMENTS.map((e) => ({ label: e.name, type: 'type', detail: 'environment', apply: swallowBrace(snippet(`${e.name}}${e.rest}\\end{${e.name}}`)) }));
      return { from, options, validFor: /^[A-Za-z*]*$/ };
    }

    const arg = /\\([A-Za-z]+)\*?(?:\[[^\]]*\])*\{([^{}]*)$/.exec(before);
    if (arg) {
      const cmd = arg[1];
      const typed = arg[2];
      const lastComma = typed.lastIndexOf(',');
      const from = context.pos - typed.length + lastComma + 1;
      const index = getIndex();
      if (REF_COMMANDS.includes(cmd)) {
        return {
          from,
          options: index.labels.map((l) => ({ label: l.key, type: 'variable', detail: `${l.file}:${l.line}` })),
          validFor: /^[^{},\s]*$/,
        };
      }
      if (CITE_COMMANDS.includes(cmd)) {
        return {
          from,
          options: index.bib.map((b) => ({
            label: b.key,
            type: 'constant',
            detail: [b.author?.split(' and ')[0], b.year].filter(Boolean).join(', '),
            info: b.title || undefined,
          })),
          validFor: /^[^{},\s]*$/,
        };
      }
      const pathFrom = context.pos - typed.length;
      if (cmd === 'includegraphics') {
        return { from: pathFrom, options: index.files.filter((f) => IMAGE_EXT.test(f)).map((f) => ({ label: f, type: 'text' })), validFor: /^[^{}]*$/ };
      }
      if (cmd === 'input' || cmd === 'include' || cmd === 'subfile') {
        // \include must not carry the .tex extension.
        const opts = index.files.filter((f) => f.endsWith('.tex')).map((f) => ({ label: cmd === 'include' ? f.replace(/\.tex$/, '') : f, type: 'text' }));
        return { from: pathFrom, options: opts, validFor: /^[^{}]*$/ };
      }
      if (cmd === 'bibliography' || cmd === 'addbibresource') {
        const opts = index.files.filter((f) => f.endsWith('.bib')).map((f) => ({ label: cmd === 'bibliography' ? f.replace(/\.bib$/, '') : f, type: 'text' }));
        return { from: pathFrom, options: opts, validFor: /^[^{}]*$/ };
      }
      return null;
    }

    const word = context.matchBefore(/\\[A-Za-z]*\*?/);
    if (word && (word.to - word.from > 1 || context.explicit)) {
      return { from: word.from, options: commandOptions, validFor: /^\\[A-Za-z]*\*?$/ };
    }
    return null;
  };
}

// closeBrackets has usually inserted the "}" already; replace it instead of doubling it.
function swallowBrace(apply) {
  return (view, completion, from, to) => {
    const end = view.state.sliceDoc(to, to + 1) === '}' ? to + 1 : to;
    if (typeof apply === 'string') {
      view.dispatch({ changes: { from, to: end, insert: apply }, selection: { anchor: from + apply.length }, userEvent: 'input.complete' });
    } else {
      apply(view, completion, from, end);
    }
  };
}
