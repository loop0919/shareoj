import { expect, test } from './fixtures/account'
import { shortId } from '../shared/utils/short-id'

const problemId = '11111111-1111-4111-8111-111111111111'
const items = [{ id: 'cpp23-gcc', label: 'C++23' }, { id: 'python314', label: 'Python' }, { id: 'kizu035', label: 'Kizu 0.35.0' }]
const replacements = { cpp17: 'cpp23-gcc', python313: 'python314', kizu025: 'kizu035' }

for (const [saved, current] of Object.entries(replacements)) {
  test(`保存した ${saved} を ${current} に移す`, { tag: '@ADR-0055' }, async ({ page }) => {
    await page.route('**/api/runtimes', route => route.fulfill({ json: { items, replacements } }))
    await page.addInitScript(id => {
      localStorage.setItem('openoj.submission-runtime', id)
      localStorage.setItem('openoj.code-run-draft', JSON.stringify({ runtime: id, source: 'abc', stdin: '1' }))
    }, saved)
    await page.goto(`/problems/${shortId(problemId)}`)
    const language = page.getByRole('combobox', { name: '言語' })
    await expect(language).toHaveValue(current)
    await expect.poll(() => page.evaluate(() => localStorage.getItem('openoj.submission-runtime'))).toBe(current)
    await page.goto('/run')
    await expect(language).toHaveValue(current)
    await expect.poll(() => page.evaluate(() => JSON.parse(localStorage.getItem('openoj.code-run-draft')!))).toEqual({ runtime: current, source: 'abc', stdin: '1' })
  })
}

test('言語移行でコンパイルできない問題はベルから編集できる', { tag: '@ADR-0055' }, async ({ page }) => {
  const item = { id: problemId, problemId, title: '問題', actor: 'alice', kind: 'runtime_replacement', createdAt: '2026-10-22T11:00:00Z' }
  await page.route('**/api/my/notifications**', route => route.fulfill({ json: { notifications: [item] } }))
  await page.goto('/', { waitUntil: 'networkidle' })
  await page.locator('summary[title="通知"]').click()
  const link = page.locator('.notification-panel li a')
  await expect(link).toContainText('aliceが言語の版を上げました。この問題に、新しい版でコンパイルできないコードがあります')
  await expect(link).toHaveAttribute('href', `/problems/new?problem=${problemId}`)
})
