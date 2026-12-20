import MarkdownIt, { type Token } from 'markdown-it'
import container from 'markdown-it-container'
import { katex } from '@mdit/plugin-katex'
import hljs from 'highlight.js/lib/core'
import c from 'highlight.js/lib/languages/c'
import cpp from 'highlight.js/lib/languages/cpp'
import python from 'highlight.js/lib/languages/python'
import rust from 'highlight.js/lib/languages/rust'
import csharp from 'highlight.js/lib/languages/csharp'
import java from 'highlight.js/lib/languages/java'
import nim from 'highlight.js/lib/languages/nim'
import go from 'highlight.js/lib/languages/go'
import haskell from 'highlight.js/lib/languages/haskell'
import javascript from 'highlight.js/lib/languages/javascript'
import typescript from 'highlight.js/lib/languages/typescript'
import ruby from 'highlight.js/lib/languages/ruby'
import { fullId, isUuid } from '../../shared/utils/short-id'
import { kizuHighlight } from './kizu-mode'
import { katexStrictness, renderMathText } from './math-text'

hljs.registerLanguage('c', c)
hljs.registerLanguage('cpp', cpp)
hljs.registerLanguage('python', python)
hljs.registerLanguage('rust', rust)
hljs.registerLanguage('csharp', csharp)
hljs.registerLanguage('java', java)
hljs.registerLanguage('nim', nim)
hljs.registerLanguage('go', go)
hljs.registerLanguage('haskell', haskell)
hljs.registerLanguage('javascript', javascript)
hljs.registerLanguage('typescript', typescript)
hljs.registerLanguage('ruby', ruby)
hljs.registerLanguage('kizu', kizuHighlight)

const codeLanguages = new Map([
  ['c', 'c'], ['cpp', 'cpp'], ['c++', 'cpp'],
  ['python', 'python'], ['py', 'python'],
  ['rust', 'rust'], ['rs', 'rust'],
  ['csharp', 'csharp'], ['cs', 'csharp'], ['c#', 'csharp'],
  ['java', 'java'], ['nim', 'nim'], ['go', 'go'], ['golang', 'go'],
  ['haskell', 'haskell'], ['hs', 'haskell'],
  ['javascript', 'javascript'], ['js', 'javascript'],
  ['typescript', 'typescript'], ['ts', 'typescript'],
  ['ruby', 'ruby'], ['rb', 'ruby'],
  ['kizu', 'kizu'],
])

const markdown = new MarkdownIt({ html: false, linkify: false, typographer: false })
  .use(katex, {
    mathFence: true,
    trust: false,
    // The plugin replaces strict with logger, so logger sets the strictness.
    logger: katexStrictness,
    throwOnError: false,
    maxExpand: 1000,
    maxSize: 20,
  })
  .use(container, 'details')

markdown.renderer.rules.link_open = (tokens, index, options, env, renderer) => {
  const token = tokens[index]!
  const href = token.attrGet('href')
  if (typeof href === 'string' && !href.startsWith('#')) {
    token.attrSet('target', '_blank')
    token.attrSet('rel', 'noopener noreferrer')
  }
  return renderer.renderToken(tokens, index, options)
}

// Explicit heading anchors keep published guide links stable when titles change.
markdown.core.ruler.before('inline', 'heading_ids', (state) => {
  for (let index = 0; index < state.tokens.length - 1; index++) {
    const heading = state.tokens[index]!
    const content = state.tokens[index + 1]!
    if (heading.type !== 'heading_open' || content.type !== 'inline') continue
    const anchor = /\s+\{#([a-zA-Z][a-zA-Z0-9_-]*)\}$/.exec(content.content)
    if (!anchor) continue
    heading.attrSet('id', anchor[1]!)
    content.content = content.content.slice(0, anchor.index)
  }
})

// The editor preview marks blocks with their source lines so it can scroll with the editor.
// Renderers that ignore token attributes add the marks to their first tag instead.
type RenderEnv = { sourceLines?: boolean, offline?: boolean }
const selfMarked = new Set(['inline', 'fence', 'math_block'])
markdown.core.ruler.push('source_lines', (state) => {
  if (!(state.env as RenderEnv).sourceLines) return
  for (const token of state.tokens) {
    if (!token.map || token.nesting < 0 || selfMarked.has(token.type)) continue
    token.attrSet('data-source-line', String(token.map[0]))
    token.attrSet('data-source-end', String(token.map[1]))
  }
})
function markSourceLines(html: string, token: Token, env: unknown) {
  if (!(env as RenderEnv | undefined)?.sourceLines || !token.map) return html
  return html.replace(/^<[a-z][a-z0-9]*/i, tag => `${tag} data-source-line="${token.map![0]}" data-source-end="${token.map![1]}"`)
}

// Only a standalone line at column one can request a submission. A code fence or
// a comment consumes its own lines before this rule gets a chance to see them.
markdown.block.ruler.before('paragraph', 'submission', (state, startLine, _endLine, silent) => {
  const start = state.bMarks[startLine]!
  if ((start && state.src[start - 1] !== '\n') || !state.src.startsWith('::submission', start)) return false
  const match = /^::submission[ \t]+([^ \t]+)(?:[ \t]+(.*))?$/.exec(state.src.slice(start, state.eMarks[startLine]))
  if (!match || !isUuid(fullId(match[1]))) return false
  if (silent) return true
  const token = state.push('submission', 'div', 0)
  token.map = [startLine, startLine + 1]
  token.content = match[1]!
  token.attrSet('data-submission', fullId(match[1]))
  token.attrSet('data-title', match[2]?.trim() || '実装例')
  state.line = startLine + 1
  return true
}, { alt: ['paragraph', 'reference'] })
markdown.renderer.rules.submission = (tokens, index, _options, env, renderer) => {
  const token = tokens[index]!
  if ((env as RenderEnv).offline) {
    const title = markdown.utils.escapeHtml(String(token.attrGet('data-title')))
    const id = markdown.utils.escapeHtml(token.content)
    return `<details><summary>${title}</summary><p>提出 ID　<code>${id}</code></p><p>コードと判定は Web のプレビューで確認できます。</p></details>\n`
  }
  return `<div${renderer.renderAttrs(token)}></div>\n`
}

// Discard comments without allowing general HTML; code rules keep literal examples intact.
markdown.block.ruler.before('html_block', 'html_comment', (state, startLine, endLine, silent) => {
  const start = state.bMarks[startLine]! + state.tShift[startLine]!
  if (state.sCount[startLine]! - state.blkIndent >= 4 || !state.src.startsWith('<!--', start)) return false
  if (silent) return true
  let nextLine = startLine
  while (nextLine < endLine) {
    if (nextLine > startLine && state.sCount[nextLine]! < state.blkIndent && !state.isEmpty(nextLine)) break
    const line = state.src.slice(state.bMarks[nextLine]! + state.tShift[nextLine]!, state.eMarks[nextLine])
    nextLine++
    if (line.includes('-->')) break
  }
  state.line = nextLine
  return true
}, { alt: ['paragraph', 'reference', 'blockquote', 'list'] })

markdown.inline.ruler.before('html_inline', 'html_comment', (state) => {
  if (!state.src.startsWith('<!--', state.pos)) return false
  const end = state.src.indexOf('-->', state.pos + 4)
  if (end < 0 || end + 3 > state.posMax) return false
  state.pos = end + 3
  return true
})

markdown.inline.ruler.before('text', 'colored_text', (state, silent) => {
  if (state.src[state.pos] !== '%') return false
  const match = /^%([^%\r\n]+)%\{([a-zA-Z]+|#(?:[\da-fA-F]{8}|[\da-fA-F]{6}|[\da-fA-F]{4}|[\da-fA-F]{3}))\}/.exec(state.src.slice(state.pos, state.posMax))
  if (!match) return false
  if (!silent) {
    const token = state.push('colored_text', 'span', 0)
    token.content = match[1]!
    token.attrSet('style', `color: ${match[2]}`)
  }
  state.pos += match[0].length
  return true
})
markdown.renderer.rules.colored_text = (tokens, index, options, env, renderer) => {
  const token = tokens[index]!
  return `<span${renderer.renderAttrs(token)}>${markdown.utils.escapeHtml(token.content)}</span>`
}

// Accept only an attribute-free line break; keep general HTML disabled.
markdown.inline.ruler.before('html_inline', 'line_break_tag', (state, silent) => {
  if (state.src[state.pos] !== '<') return false
  const match = /^<br[ \t]*\/?>/i.exec(state.src.slice(state.pos))
  if (!match) return false
  if (!silent) state.push('hardbreak', 'br', 0)
  state.pos += match[0].length
  return true
})

markdown.inline.ruler.before('text', 'judge_status', (state, silent) => {
  if (state.src[state.pos] !== ':') return false
  const match = /^:(AC|WA|TLE|MLE|OLE|RE|CE|JE|WJ):/.exec(state.src.slice(state.pos))
  if (!match) return false
  if (!silent) {
    const token = state.push('judge_status', 'span', 0)
    token.content = match[1]!
  }
  state.pos += match[0].length
  return true
})
markdown.renderer.rules.judge_status = (tokens, index) => {
  const verdict = tokens[index]!.content
  return `<span class="verdict-badge"${verdict === 'WJ' ? '' : ` data-verdict="${verdict}"`}>${verdict}</span>`
}

// Same markup as DifficultyBadge.vue, so a level reads the same in prose as in the problem list.
markdown.inline.ruler.before('text', 'difficulty_level', (state, silent) => {
  if (state.src[state.pos] !== ':') return false
  const match = /^:lv([1-9]|10):/.exec(state.src.slice(state.pos))
  if (!match) return false
  if (!silent) {
    const token = state.push('difficulty_level', 'span', 0)
    token.content = match[1]!
  }
  state.pos += match[0].length
  return true
})
markdown.renderer.rules.difficulty_level = (tokens, index) => {
  const level = tokens[index]!.content
  const mark = level === '10'
    ? '<svg class="difficulty-crown" viewBox="0 0 24 24" aria-hidden="true"><path d="M3 6l5 4 4-7 4 7 5-4-2 12H5Z" /><path d="M5 21h14" /></svg>'
    : '<span class="difficulty-dot" aria-hidden="true"></span>'
  return `<span class="difficulty" data-level="${level}">${mark}Lv.${level}</span>`
}

// The title is inline Markdown too, so math and code render in the summary. Links keep only their text:
// a link inside <summary> would navigate instead of toggling the fold.
function renderFoldTitle(title: string) {
  const [line] = markdown.parseInline(title, {})
  const children = (line?.children ?? []).filter(child => child.type !== 'link_open' && child.type !== 'link_close')
  return markdown.renderer.renderInline(children, markdown.options, {})
}

markdown.renderer.rules.container_details_open = (tokens, index, options, env) => {
  const title = tokens[index]!.info.trim().slice('details'.length).trim() || '詳細'
  return markSourceLines(`<details><summary>${renderFoldTitle(title)}</summary>\n`, tokens[index]!, env)
}
markdown.renderer.rules.container_details_close = () => '</details>\n'

const defaultMathBlock = markdown.renderer.rules.math_block!
markdown.renderer.rules.math_block = (tokens, index, options, env, renderer) =>
  markSourceLines(defaultMathBlock(tokens, index, options, env, renderer), tokens[index]!, env)

// Submitted code is already the entire block. Never parse its contents as Markdown.
export function renderCode(source: string, language: string, fallback = () => `<pre><code>${markdown.utils.escapeHtml(source)}</code></pre>`) {
  const registeredLanguage = codeLanguages.get(language)
  const button = '<button type="button" class="code-copy" aria-label="コードをコピー" title="コードをコピー"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" aria-hidden="true"><rect x="8" y="8" width="12" height="12" rx="2"/><path d="M16 8V4H4v12h4"/></svg></button>'
  if (!registeredLanguage) {
    const rendered = fallback()
    return rendered.startsWith('<pre') ? `<div class="copyable-code">${button}${rendered}</div>\n` : rendered
  }
  const highlighted = hljs.highlight(source, { language: registeredLanguage, ignoreIllegals: true }).value
  const lineCount = source.replace(/\n$/, '').split('\n').length
  const lineNumbers = Array.from({ length: lineCount }, (_, line) => line + 1).join('\n')
  return `<div class="copyable-code">${button}<pre class="highlighted-code"><span class="code-line-numbers" aria-hidden="true">${lineNumbers}</span><code class="language-${registeredLanguage}">${highlighted}</code></pre></div>\n`
}

const defaultFence = markdown.renderer.rules.fence!
const renderFence: typeof defaultFence = (tokens, index, options, env, renderer) => {
  const token = tokens[index]!
  const language = token.info.trim().split(/\s+/, 1)[0]!.toLowerCase()
  if (language !== 'input') return renderCode(token.content, language, () => defaultFence(tokens, index, options, env, renderer))
  const content = renderMathText(token.content.trimEnd()).map(part => {
    if (part.kind === 'text') return markdown.utils.escapeHtml(part.text)
    return `<span class="math-expression${part.display ? ' math-expression--display' : ''}">${part.html}</span>`
  }).join('')
  return `<div class="input-format">${content}</div>\n`
}
markdown.renderer.rules.fence = (tokens, index, options, env, renderer) =>
  markSourceLines(renderFence(tokens, index, options, env, renderer), tokens[index]!, env)

// User-authored markup cannot supply general HTML or executable link protocols.
// Each render gets fresh state; macros must not leak between documents.
export function renderProblemMarkdown(source: string, options: RenderEnv = {}): string {
  if (source.length > 100_000) return '<p>本文は100,000文字以内で入力してください。</p>'
  return markdown.render(source, { ...options })
}
