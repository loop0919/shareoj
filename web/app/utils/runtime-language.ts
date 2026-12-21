export function codeLanguage(runtime: string): string {
  if (runtime.startsWith('clay')) return 'cpp'
  if (runtime.startsWith('whitespace')) return 'whitespace'
  if (/^(python|pypy|codon)/.test(runtime)) return 'python'
  return runtime.match(/^(cpp|csharp|javascript|typescript|java|rust|nim|goose|kizu|go|haskell|commonlisp|fsharp|gleam|fix|ruby|c)(?=\d|-|$)/)?.[1] ?? ''
}
