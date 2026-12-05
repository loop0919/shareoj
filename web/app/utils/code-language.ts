import { completeAnyWord } from '@codemirror/autocomplete'
import { cpp } from '@codemirror/lang-cpp'
import { StreamLanguage } from '@codemirror/language'
import { c, java, csharp } from '@codemirror/legacy-modes/mode/clike'
import { python } from '@codemirror/legacy-modes/mode/python'
import { rust } from '@codemirror/legacy-modes/mode/rust'
import { nim } from './nim-mode'
import { goose } from './goose-mode'
import { kizu } from './kizu-mode'
import { go } from '@codemirror/legacy-modes/mode/go'
import { haskell } from '@codemirror/legacy-modes/mode/haskell'
import { commonLisp } from '@codemirror/legacy-modes/mode/commonlisp'
import { fSharp } from '@codemirror/legacy-modes/mode/mllike'
import { gleam } from './gleam-mode'
import { fix } from './fix-mode'
import { javascript, typescript } from '@codemirror/legacy-modes/mode/javascript'
import { ruby } from '@codemirror/legacy-modes/mode/ruby'
import { Prec } from '@codemirror/state'
import { keymap } from '@codemirror/view'
import { insertNewline, insertTab } from '@codemirror/commands'
import { pythonEnter } from './code-enter'

const modes = {
  c, java, csharp, python, rust, nim, goose, kizu, go, haskell, commonlisp: commonLisp, fsharp: fSharp, gleam, fix,
  javascript, typescript, ruby,
}

export function codeLanguage(runtime: string): string {
  if (runtime.startsWith('clay')) return 'cpp'
  if (runtime.startsWith('whitespace')) return 'whitespace'
  if (/^(python|pypy|codon)/.test(runtime)) return 'python'
  return runtime.match(/^(cpp|csharp|javascript|typescript|java|rust|nim|goose|kizu|go|haskell|commonlisp|fsharp|gleam|fix|ruby|c)(?=\d|-|$)/)?.[1] ?? ''
}

export function codeLanguageSupport(language: string) {
  if (language === 'cpp') return cpp()
  if (language === 'whitespace') return Prec.highest(keymap.of([
    { key: 'Tab', run: insertTab }, { key: 'Enter', run: insertNewline },
  ]))
  const mode = modes[language as keyof typeof modes]
  if (!mode) return []
  const support = StreamLanguage.define(mode)
  return [
    support,
    // A language that completes keywords also completes the names written in the code (issue #39).
    mode.languageData?.autocomplete ? support.data.of({ autocomplete: completeAnyWord }) : [],
    language === 'python' ? pythonEnter : [],
  ]
}
