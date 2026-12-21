import { renderProblemMarkdown } from './markdown.js'

const themeToggle = document.querySelector('.theme-toggle')
const systemDark = matchMedia('(prefers-color-scheme: dark)')
let theme
try { theme = sessionStorage.getItem('preview-theme') } catch { /* Storage is optional. */ }

function applyTheme() {
  const dark = theme === 'dark' || (theme !== 'light' && systemDark.matches)
  document.documentElement.dataset.theme = dark ? 'dark' : 'light'
  themeToggle.title = dark ? 'ライトモードに切り替え' : 'ダークモードに切り替え'
  themeToggle.setAttribute('aria-label', themeToggle.title)
}
themeToggle.onclick = () => {
  theme = document.documentElement.dataset.theme === 'dark' ? 'light' : 'dark'
  applyTheme()
  try { sessionStorage.setItem('preview-theme', theme) } catch { /* Keep the in-memory choice. */ }
}
systemDark.addEventListener('change', applyTheme)
applyTheme()

const body = document.querySelector('.markdown-body')
const error = document.querySelector('[role=alert]')
const tabs = document.querySelectorAll('[data-page]')
const editorial = document.querySelector('[data-page=editorial]')
let page = 'statement'
let draft = {}
let tag = ''

function show(next, data) {
  editorial.hidden = data.editorial == null
  if (editorial.hidden) next = 'statement'
  const title = data.title || '無題'
  document.querySelector('h1').textContent = title
  document.title = title + ' | ShareOJ プレビュー'
  for (const tab of tabs) tab.setAttribute('aria-pressed', String(tab.dataset.page === next))

  // Keep the current scroll position and open folds while editing.
  if (next !== page || data[next] !== draft[page]) {
    const open = next === page ? [...body.querySelectorAll('details')].map(fold => fold.open) : []
    body.innerHTML = renderProblemMarkdown(data[next] ?? '', { offline: true })
    body.querySelectorAll('details').forEach((fold, i) => { fold.open = open[i] ?? false })
    if (!body.childElementCount) body.textContent = '本文はまだありません。'
  }
  draft = data
  page = next
}

for (const tab of tabs) tab.onclick = () => show(tab.dataset.page, draft)

async function refresh() {
  try {
    const response = await fetch('data', { headers: { 'If-None-Match': tag } })
    if (response.status === 304) {
      error.textContent = ''
    } else if (!response.ok) {
      error.textContent = await response.text()
    } else {
      show(page, await response.json())
      tag = response.headers.get('ETag')
      error.textContent = ''
    }
  } catch (err) {
    error.textContent = 'プレビューを更新できません。' + err.message
  }
  setTimeout(refresh, 800)
}
refresh()

const message = document.querySelector('[role=status]')
let timer
body.onclick = async event => {
  const code = event.target.closest('.code-copy')?.parentElement.querySelector('pre > code')
  if (!code) return
  clearTimeout(timer)
  try {
    await navigator.clipboard.writeText(code.textContent)
    message.textContent = 'コピーしました。'
  } catch {
    message.textContent = 'コピーできませんでした。コードを選択してコピーしてください。'
  }
  timer = setTimeout(() => { message.textContent = '' }, 3000)
}
