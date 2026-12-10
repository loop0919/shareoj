import type { BrowserContext, Page } from '@playwright/test'
import { expect, test } from './fixtures/account'
import { fakeNotifications, shown } from './fixtures/notifications'
import { shortId } from '../shared/utils/short-id'

const problemId = '11111111-1111-4111-8111-111111111111'
const contestId = '88888888-8888-4888-8888-888888888888'
const submissionId = 'dddddddd-dddd-4ddd-8ddd-dddddddddddd'
const storageKey = 'openoj-watched-submissions'
const resultPath = `/my/submissions/${shortId(submissionId)}`

const judged = (verdict: string, extra: Record<string, unknown> = {}) => ({
  id: submissionId, problemId, problemVersion: 1, problemTitle: '足し算', runtime: 'cpp23-gcc', source: 'int main(){}', createdAt: '2026-11-29T03:00:00Z',
  status: 'DONE', result: { verdict, passed: 0, total: 1, cases: [] }, ...extra,
})
// The judgement stays queued until the test sets `state.answer`; `state.reads` counts the reads of the result.
async function serveSubmission(page: Page) {
  const state: { answer: Record<string, unknown> | number | null, reads: number } = { answer: null, reads: 0 }
  const queued = { ...judged(''), status: 'QUEUED', result: null }
  await page.route('**/api/my/submissions', route => route.fulfill({ status: 202, json: queued }))
  await page.route(`**/api/my/submissions/${submissionId}`, (route) => {
    state.reads++
    if (typeof state.answer === 'number') return route.fulfill({ status: state.answer, json: {} })
    return route.fulfill({ json: state.answer ?? queued })
  })
  return state
}
async function submit(page: Page) {
  await page.goto(`/problems/${shortId(problemId)}`)
  await page.getByLabel('ソースコード', { exact: true }).fill('int main(){}')
  await page.getByRole('button', { name: '提出する', exact: true }).click()
  await expect(page).toHaveURL(resultPath)
}
// A submission this browser is already waiting for, as after a reload or from another tab.
async function waitingFor(page: Page, url = resultPath, at = Date.now()) {
  await page.addInitScript(({ key, value }) => { if (!localStorage.getItem(key)) localStorage.setItem(key, value) }, { key: storageKey, value: JSON.stringify({ user: 'ui-test-user', items: [{ id: submissionId, url, at }] }) })
}
async function receiving(context: BrowserContext, baseURL: string, kinds: Record<string, boolean>) {
  await context.addCookies([{ name: 'openoj-browser-notifications', value: encodeURIComponent(JSON.stringify({ enabled: true, kinds })), url: baseURL }])
}
const toast = (page: Page) => page.locator('.toast')
const leave = (page: Page) => page.getByRole('link', { name: 'ホーム', exact: true }).click()
const watched = (page: Page) => page.evaluate(key => (JSON.parse(localStorage.getItem(key) ?? '{"items":[]}') as { items: unknown[] }).items.length, storageKey)

test('a result that comes after leaving its page is shown on the page being read', { tag: '@ADR-0047' }, async ({ page }) => {
  const state = await serveSubmission(page)
  await submit(page)
  await leave(page)
  await expect(page).toHaveURL('/')
  state.answer = judged('WA')
  await expect(toast(page)).toContainText('足し算：WA')
  await expect(toast(page)).toHaveAttribute('data-type', 'warn')
  await toast(page).getByRole('link', { name: '結果を見る', exact: true }).click()
  await expect(page).toHaveURL(resultPath)
  expect(await watched(page)).toBe(0)
})

test('an accepted result reads as good news, with the score of a partially scored problem', async ({ page }) => {
  const state = await serveSubmission(page)
  await waitingFor(page)
  state.answer = judged('AC', { result: { verdict: 'AC', passed: 1, total: 1, scoring: { score: 5000, maxScore: 10000 } } })
  await page.goto('/')
  await expect(toast(page)).toContainText('足し算：AC（50点）')
  await expect(toast(page)).toHaveAttribute('data-type', 'info')
})

test('a contest submission names the problem by its letter', async ({ page }) => {
  const state = await serveSubmission(page)
  const url = `/contests/${shortId(contestId)}/my-submissions/${shortId(submissionId)}?from=team`
  await waitingFor(page, url)
  state.answer = judged('TLE', { contestId, problemIndex: 1 })
  await page.goto('/')
  await expect(toast(page)).toContainText('B - 足し算：TLE')
  await expect(toast(page).getByRole('link', { name: '結果を見る', exact: true })).toHaveAttribute('href', url)
})

test('the result page shows its own result without a toast', { tag: '@ADR-0047' }, async ({ page }) => {
  const state = await serveSubmission(page)
  await submit(page)
  state.answer = judged('WA')
  await expect(page.getByRole('heading', { name: '提出結果', exact: true })).toBeVisible()
  await expect(page.locator('.verdict-badge', { hasText: 'WA' }).first()).toBeVisible()
  await expect.poll(() => watched(page)).toBe(0)
  await leave(page)
  await expect(page).toHaveURL('/')
  const reads = state.reads
  await page.waitForTimeout(4000)
  await expect(toast(page)).toHaveCount(0)
  // Seeing the result ended the wait, so nothing reads it any more.
  expect(state.reads).toBe(reads)
})

test('a browser set to receive results gets a notification instead, also in a hidden tab', { tag: '@ADR-0047' }, async ({ page, context, baseURL }) => {
  await receiving(context, baseURL!, { submissions: true, clarifications: true, contests: true, featured: true, editorials: true })
  await fakeNotifications(page, { permission: 'granted', answer: 'granted' })
  const state = await serveSubmission(page)
  await submit(page)
  await page.evaluate(() => {
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => true })
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'hidden' })
    document.dispatchEvent(new Event('visibilitychange'))
  })
  state.answer = judged('RE')
  await expect.poll(() => shown(page), { timeout: 10_000 }).toEqual([{ title: '提出の結果：RE', body: '足し算', tag: `submission:${submissionId}` }])
  await expect(toast(page)).toHaveCount(0)
  await page.evaluate(() => (window as unknown as { __instances: { onclick: () => void }[] }).__instances[0]!.onclick())
  await expect(page).toHaveURL(resultPath)
})

test('a browser that chose its kinds before results existed receives them', async ({ page, context, baseURL }) => {
  await receiving(context, baseURL!, { clarifications: true, contests: true, featured: true, editorials: true })
  await fakeNotifications(page, { permission: 'granted', answer: 'granted' })
  const state = await serveSubmission(page)
  await waitingFor(page)
  state.answer = judged('WA')
  await page.goto('/')
  await expect.poll(() => shown(page), { timeout: 10_000 }).toHaveLength(1)
  await page.goto('/my/settings?tab=notifications')
  await expect(page.getByRole('switch', { name: '提出の結果', exact: true })).toBeChecked()
})

test('with the kind switched off the result still shows on the page', async ({ page, context, baseURL }) => {
  await receiving(context, baseURL!, { submissions: false, clarifications: true, contests: true, featured: true, editorials: true })
  await fakeNotifications(page, { permission: 'granted', answer: 'granted' })
  const state = await serveSubmission(page)
  await waitingFor(page)
  state.answer = judged('WA')
  await page.goto('/')
  await expect(toast(page)).toContainText('足し算：WA')
  expect(await shown(page)).toEqual([])
})

test('a hidden tab that receives no notifications waits until it is shown again', async ({ page }) => {
  const state = await serveSubmission(page)
  await waitingFor(page)
  await page.goto('/')
  await expect.poll(() => state.reads).toBeGreaterThan(0)
  const hide = (hidden: boolean) => page.evaluate((value) => {
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => value })
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => value ? 'hidden' : 'visible' })
    document.dispatchEvent(new Event('visibilitychange'))
  }, hidden)
  await hide(true)
  // A read already on its way may still land.
  await page.waitForTimeout(500)
  const reads = state.reads
  state.answer = judged('WA')
  await page.waitForTimeout(4000)
  expect(state.reads).toBe(reads)
  await hide(false)
  await expect(toast(page)).toContainText('足し算：WA')
})

test('a sample check is not waited for', async ({ page }) => {
  const state = await serveSubmission(page)
  state.answer = judged('WA', { easyTest: true })
  await page.goto(`/problems/${shortId(problemId)}`)
  await page.getByLabel('ソースコード', { exact: true }).fill('int main(){}')
  await page.getByRole('button', { name: 'サンプル検証', exact: true }).click()
  await expect.poll(() => state.reads).toBeGreaterThan(0)
  expect(await watched(page)).toBe(0)
})

test('a submission that can no longer be read, or is an hour old, is dropped', async ({ page }) => {
  const state = await serveSubmission(page)
  state.answer = 404
  await waitingFor(page)
  await page.goto('/')
  await expect.poll(() => watched(page)).toBe(0)
  await expect(toast(page)).toHaveCount(0)
  await page.evaluate(({ key, id, url }) => localStorage.setItem(key, JSON.stringify({ user: 'ui-test-user', items: [{ id, url, at: Date.now() - 61 * 60_000 }] })), { key: storageKey, id: submissionId, url: resultPath })
  const reads = state.reads
  await page.waitForTimeout(4000)
  expect(state.reads).toBe(reads)
})

test('another user\'s waiting submissions are left alone', async ({ page }) => {
  const state = await serveSubmission(page)
  state.answer = judged('WA')
  await page.addInitScript(({ key, id, url }) => localStorage.setItem(key, JSON.stringify({ user: 'someone-else', items: [{ id, url, at: Date.now() }] })), { key: storageKey, id: submissionId, url: resultPath })
  await page.goto('/')
  await page.waitForTimeout(4000)
  expect(state.reads).toBe(0)
  await expect(toast(page)).toHaveCount(0)
})

test('streaming mode announces no result', async ({ page, context, baseURL }) => {
  await context.addCookies([{ name: 'openoj-streaming', value: '1', url: baseURL! }])
  const state = await serveSubmission(page)
  state.answer = judged('WA')
  await waitingFor(page)
  await page.goto('/')
  await page.waitForTimeout(4000)
  expect(state.reads).toBe(0)
  await expect(toast(page)).toHaveCount(0)
})

test('several tabs of one browser read a waiting result once per interval between them', async ({ page, context }) => {
  const times: number[] = []
  const queued = { ...judged(''), status: 'QUEUED', result: null }
  await context.route(`**/api/my/submissions/${submissionId}`, (route) => { times.push(Date.now()); return route.fulfill({ json: queued }) })
  await waitingFor(page)
  const second = await context.newPage()
  await second.route('**/api/auth/me', route => route.fulfill({ json: { user: { id: 'ui-test-user' } } }))
  await second.route('**/api/my/profile', route => route.fulfill({ json: { profile: { handle: 'ui_test', avatar: '', version: 1, createdAt: '2026-09-10T00:00:00Z' } } }))
  await Promise.all([page.goto('/'), second.goto('/')])
  await expect.poll(() => times.length, { timeout: 15_000 }).toBeGreaterThanOrEqual(3)
  const gaps = times.slice(1).map((time, index) => time - times[index]!)
  expect(Math.min(...gaps)).toBeGreaterThanOrEqual(2000)
})
