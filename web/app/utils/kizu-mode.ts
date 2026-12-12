import type { StreamParser } from '@codemirror/language'
import type { HLJSApi, Language } from 'highlight.js'

// The keywords shared by the Kizu 0.25 and 0.35 lexers (token.kizu); words the parser reads in place, such as region and error, stay plain.
const keywords = new Set('fn import pub let var return defer errdefer if else while for break continue match struct enum union and or unsafe extern export comptime try move orelse catch with'.split(' '))
const types = new Set('i8 i16 i32 i64 isize u8 u16 u32 u64 usize f32 f64 bool void'.split(' '))

// ponytail: lexical highlighting; `//` and `///` comments, `\\` multiline string lines, c"..." strings and byte literals.
export const kizu: StreamParser<null> = {
  name: 'kizu',
  startState: () => null,
  token(stream) {
    if (stream.eatSpace()) return null
    if (stream.match('//')) { stream.skipToEnd(); return 'comment' }
    if (stream.match('\\\\')) { stream.skipToEnd(); return 'string' }
    if (stream.match(/c?"(?:[^"\\]|\\.)*"?|'(?:[^'\\]|\\.)*'?/)) return 'string'
    if (stream.match(/0[xb][\da-fA-F_]*|\d[\d_]*(?:\.\d[\d_]*)?(?:[eE][+-]?\d+)?/)) return 'number'
    const word = stream.match(/[A-Za-z_]\w*/)
    if (Array.isArray(word)) {
      if (keywords.has(word[0])) return 'keyword'
      if (types.has(word[0]) || /^[A-Z]/.test(word[0])) return 'type'
      if (['true', 'false', 'null'].includes(word[0])) return 'atom'
      return 'variable'
    }
    stream.next()
    return null
  },
  languageData: { commentTokens: { line: '//' } },
}

// The same words for code blocks in guides and statements (highlight.js).
export function kizuHighlight(hljs: HLJSApi): Language {
  return {
    name: 'Kizu',
    keywords: { keyword: [...keywords], type: [...types], literal: ['true', 'false', 'null'] },
    contains: [
      hljs.C_LINE_COMMENT_MODE,
      { scope: 'string', begin: /c?"/, end: /"/, illegal: /\n/, contains: [hljs.BACKSLASH_ESCAPE] },
      { scope: 'string', begin: /'/, end: /'/, illegal: /\n/, contains: [hljs.BACKSLASH_ESCAPE] },
      { scope: 'string', begin: /\\\\/, end: /$/ },
      { scope: 'number', begin: /\b(?:0[xb][\da-fA-F_]+|\d[\d_]*(?:\.\d[\d_]*)?(?:[eE][+-]?\d+)?)/, relevance: 0 },
    ],
  }
}
