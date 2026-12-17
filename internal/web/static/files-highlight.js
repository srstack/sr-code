import { esc } from './state.js';

const cComment = /\/\/[^\n]*|\/\*[\s\S]*?(?:\*\/|(?![\s\S]))/;
const doubleQuote = /"(?:\\[^\n]|[^"\\\n])*"?/;
const singleQuote = /'(?:\\[^\n]|[^'\\\n])*'?/;
const quoted = `${doubleQuote.source}|${singleQuote.source}`;
const identifierChar = String.raw`[\p{L}\p{M}\p{N}_$]`;
const word = pattern => `(?<!${identifierChar})(?:${pattern})(?!${identifierChar})`;
const literals = list => word(list.replaceAll(' ', '|'));
const number = word(String.raw`0[xX][\da-fA-F_]+|0[bB][01_]+|0[oO][0-7_]+|\d[\d_]*(?:\.\d[\d_]*)?(?:[eE][+-]?\d[\d_]*)?`);

function grammar(rules) {
  const patterns = Object.entries(rules).map(([kind, pattern]) => `(?<${kind}>${pattern.source ?? pattern})`);
  return new RegExp(patterns.join('|'), 'gmu');
}

const go = grammar({
  comment: cComment,
  string: `${quoted}|\x60[^\x60]*\x60?`,
  keyword: literals('break case chan const continue default defer else fallthrough for func go goto if import interface map package range return select struct switch type var'),
  type: literals('any bool byte comparable complex64 complex128 error float32 float64 int int8 int16 int32 int64 rune string uint uint8 uint16 uint32 uint64 uintptr'),
  number,
  key: literals('true false nil iota'),
});
const template = /`(?:\\[\s\S]|[^`\\])*`?/;
const javascript = grammar({
  comment: cComment,
  string: `${quoted}|${template.source}`,
  keyword: literals('abstract as async await break case catch class const continue debugger declare default delete do else enum export extends finally for from function if implements import in instanceof interface let new of private protected public readonly return satisfies static super switch this throw try type typeof var void while with yield'),
  type: literals('any bigint boolean never number object string symbol unknown'),
  number,
  key: literals('true false null undefined'),
});
const json = grammar({
  comment: cComment,
  key: /"(?:\\[^\n]|[^"\\\n])*"(?=[ \t]*:)/,
  string: doubleQuote,
  keyword: literals('true false null'),
  number,
});
const yaml = grammar({
  comment: /(?<!\S)#[^\n]*/,
  key: /(?<![\w.-])[\w.-]+(?=[ \t]*:(?:[ \t]|$))/,
  string: quoted,
  keyword: literals('true false null True False Null TRUE FALSE NULL'),
  number,
});
const toml = grammar({
  comment: /#[^\n]*/,
  key: /(?<![\w.-])[\w.-]+(?=[ \t]*=)/,
  string: quoted,
  keyword: literals('true false inf nan'),
  number,
});
const shell = grammar({
  comment: /(?<![^\s;|&()])#[^\n]*/,
  string: quoted,
  keyword: literals('case do done elif else esac export fi for function if in local readonly return select then until while'),
  key: /\$(?:\{[\w]+\}|[\w]+|[?#!$*@-])/,
});
const python = grammar({
  comment: /#[^\n]*/,
  string: `${/"""[\s\S]*?(?:"""|(?![\s\S]))|'''[\s\S]*?(?:'''|(?![\s\S]))/.source}|${quoted}`,
  keyword: literals('and as assert async await break case class continue def del elif else except finally for from global if import in is lambda match nonlocal not or pass raise return try while with yield'),
  key: literals('True False None'),
  number,
});

const byExtension = new Map([
  ['go', go],
  ['js', javascript], ['mjs', javascript], ['cjs', javascript], ['jsx', javascript],
  ['ts', javascript], ['mts', javascript], ['cts', javascript], ['tsx', javascript],
  ['json', json], ['jsonc', json],
  ['yaml', yaml], ['yml', yaml], ['toml', toml],
  ['sh', shell], ['bash', shell], ['zsh', shell],
  ['py', python], ['pyw', python],
]);

// Split multiline tokens across numbered rows. File preview renders the
// original line endings separately and retains the source for copying.
export function highlightFileLines(source, path) {
  const extension = path.match(/\.([^./]+)$/)?.[1].toLowerCase();
  const syntax = byExtension.get(extension);
  if (!syntax) return null;

  const lines = [''];
  function append(text, kind) {
    const pieces = text.split('\n');
    for (let i = 0; i < pieces.length; i++) {
      if (i) lines.push('');
      if (!pieces[i]) continue;
      const escaped = esc(pieces[i]);
      lines[lines.length - 1] += kind ? `<span class="files-syntax-${kind}">${escaped}</span>` : escaped;
    }
  }

  const normalized = source.replace(/\r\n?/g, '\n');
  let offset = 0;
  let tokens = 0;
  for (const match of normalized.matchAll(syntax)) {
    // Keep the number of extra DOM nodes bounded in large previews.
    if (tokens++ === 12000) break;
    append(normalized.slice(offset, match.index));
    const kind = Object.keys(match.groups).find(name => match.groups[name] !== undefined);
    append(match[0], kind);
    offset = match.index + match[0].length;
  }
  append(normalized.slice(offset));
  return lines;
}
