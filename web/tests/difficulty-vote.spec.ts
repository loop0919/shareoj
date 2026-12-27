import { expect, test } from './fixtures/account'
import { shortId } from '../shared/utils/short-id'

const contestId = '88888888-8888-4888-8888-888888888888'
const problemId = '11111111-1111-4111-8111-111111111111'
const contestPath = `/contests/${shortId(contestId)}/A`
const totals = { difficultyAverage: 6, difficultyVoteCount: 2, difficultyDistribution: [0, 0, 0, 1, 0, 0, 0, 1, 0, 0] }

test('contest voting shows only my vote until the contest ends', { tag: '@ADR-0064' }, async ({ page }) => {
  let difficulty: number | null = null
  const methods: string[] = []
  await page.route('**/api/my/favorites/*', route => route.fulfill({ json: { favorited: false, favoriteCount: 0 } }))
  await page.route(`**/api/my/difficulty-votes/${problemId}`, route => {
    const method = route.request().method()
    methods.push(method)
    if (method === 'PUT') difficulty = route.request().postDataJSON().difficulty
    if (method === 'DELETE') difficulty = null
    // Even a stale response with totals must not show through during the contest.
    return route.fulfill({ json: { difficulty, ...totals } })
  })
  await page.goto(contestPath, { waitUntil: 'networkidle' })
  const trigger = page.getByRole('button', { name: '難易度評価' })
  const panel = page.getByRole('dialog', { name: '難易度評価' })
  const select = panel.getByLabel('あなたの評価')
  expect(methods).toEqual([])
  await trigger.click()
  await expect(select).toBeEnabled()
  await expect(panel).toContainText('コンテスト終了後に公開')
  await expect(panel).not.toContainText('Lv.6.0')
  await expect(panel).not.toContainText('2票')
  await expect(panel.locator('details')).toHaveCount(0)
  await select.click()
  await page.getByRole('option', { name: 'Lv.4', exact: true }).click()
  await panel.getByRole('button', { name: '投票する' }).click()
  await expect(panel).not.toBeVisible()
  await expect(page.locator('.problem-meta')).not.toContainText('難易度（投票）')
  await page.reload()
  await expect(page.getByRole('button', { name: /お気に入り/ })).toBeEnabled()
  await trigger.click()
  await expect(select).toContainText('Lv.4')
  await select.click()
  await page.getByRole('option', { name: 'Lv.5', exact: true }).click()
  await panel.getByRole('button', { name: '投票を変更' }).click()
  await trigger.click()
  await expect(select).toContainText('Lv.5')
  await panel.getByRole('button', { name: '投票を取り消す' }).click()
  await expect(panel).not.toBeVisible()
  expect(methods).toEqual(['GET', 'PUT', 'GET', 'PUT', 'DELETE'])
})

test('a guest returns to the contest after login and sees totals only after the end', { tag: '@ADR-0064' }, async ({ page }) => {
  await page.clock.install()
  await page.route('**/api/auth/me', route => route.fulfill({ json: { user: null } }))
  await page.setViewportSize({ width: 320, height: 800 })
  await page.goto(contestPath, { waitUntil: 'networkidle' })
  await page.getByRole('button', { name: '難易度評価' }).click()
  const panel = page.getByRole('dialog', { name: '難易度評価' })
  const href = await panel.getByRole('link', { name: 'ログインして難易度を投票' }).getAttribute('href')
  expect(new URL(href!, page.url()).searchParams.get('next')).toBe(contestPath)
  await expect(panel.locator('details')).toHaveCount(0)
  await expect(panel.getByRole('combobox')).toHaveCount(0)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  await page.route(`**/api/contests/${contestId}**`, async route => {
    const response = await route.fetch()
    const update = route.request().url().includes('/problems/') ? totals : { status: 'ended' }
    return route.fulfill({ json: { ...await response.json(), ...update } })
  })
  await page.clock.fastForward(61_000)
  await expect(page.locator('.problem-meta')).toContainText('Lv.6.0')
  await expect(panel).toContainText('（2票）')
  await panel.getByText('投票の分布', { exact: true }).click()
  await expect(panel.getByRole('listitem').nth(3)).toContainText('1票')
  await expect(panel.getByRole('listitem').nth(7)).toContainText('1票')
})

test('difficulty voting supports reload, changes, failed saves, and withdrawal', async ({ page }) => {
  let difficulty: number | null = null
  let fail = false
  await page.route('**/api/my/favorites/*', route => route.fulfill({ json: { favorited: false, favoriteCount: 0 } }))
  await page.route('**/api/my/difficulty-votes/*', route => {
    const method = route.request().method()
    if (method !== 'GET') {
      if (fail) return route.fulfill({ status: 503, json: {} })
      difficulty = method === 'DELETE' ? null : route.request().postDataJSON().difficulty
    }
    return route.fulfill({ json: { difficulty, difficultyAverage: difficulty, difficultyVoteCount: difficulty === null ? 0 : 1, difficultyDistribution: Array.from({ length: 10 }, (_, i) => i + 1 === difficulty ? 1 : 0) } })
  })
  await page.goto('/problems/11111111-1111-4111-8111-111111111111')
  const panel = page.getByRole('dialog', { name: '難易度評価', exact: true })
  const open = () => page.getByRole('button', { name: '難易度評価', exact: true }).click()
  await open()
  const select = panel.getByLabel('あなたの評価')
  await expect(panel).toContainText('未投票')
  await expect(select).toBeEnabled()
  await select.click()
  await page.getByRole('option', { name: 'Lv.3', exact: true }).click()
  await panel.getByRole('button', { name: '投票する', exact: true }).click()
  await expect(page.locator('.problem-meta')).toContainText('Lv.3.0')
  await expect(page.locator('.problem-meta')).toContainText('（1票）')
  await page.reload()
  await open()
  await expect(select).toContainText('Lv.3')
  await panel.getByText('投票の分布', { exact: true }).click()
  await expect(panel.getByRole('region', { name: '難易度の投票分布' }).getByRole('listitem').nth(2)).toContainText('1票')
  await select.click()
  await page.getByRole('option', { name: 'Lv.10', exact: true }).click()
  fail = true
  await panel.getByRole('button', { name: '投票を変更', exact: true }).click()
  await expect(panel.getByRole('alert')).toContainText('投票を保存できませんでした')
  await expect(panel).toContainText('Lv.3.0')
  await expect(panel.getByRole('region', { name: '難易度の投票分布' }).getByRole('listitem').nth(2)).toContainText('1票')
  fail = false
  await panel.getByRole('button', { name: '投票を変更', exact: true }).click()
  await expect(panel).not.toBeVisible()
  await expect(page.locator('.problem-meta')).toContainText('Lv.10.0')
  await open()
  await expect(page.locator('.problem-meta')).toContainText('（1票）')
  await panel.getByRole('button', { name: '投票を取り消す', exact: true }).click()
  await expect(panel).not.toBeVisible()
  await expect(page.locator('.problem-meta')).toContainText('（0票）')
  await open()
  await expect(panel.getByRole('button', { name: '投票する', exact: true })).toBeDisabled()
  await panel.getByText('投票の分布', { exact: true }).click()
  await expect(panel.getByRole('region', { name: '難易度の投票分布' }).getByRole('listitem')).toHaveCount(10)
  await expect(panel.getByRole('region', { name: '難易度の投票分布' })).toContainText('まだ投票はありません。')
})

test('vote loading can be retried and signed-out users see a login link', async ({ page }) => {
  let fail = true
  await page.route('**/api/my/difficulty-votes/*', route => route.fulfill(fail
    ? { status: 503, json: {} }
    : { json: { difficulty: 5, difficultyAverage: 5, difficultyVoteCount: 1, difficultyDistribution: [0, 0, 0, 0, 1, 0, 0, 0, 0, 0] } }))
  await page.goto('/problems/11111111-1111-4111-8111-111111111111')
  const panel = page.getByRole('dialog', { name: '難易度評価', exact: true })
  const open = () => page.getByRole('button', { name: '難易度評価', exact: true }).click()
  await open()
  await expect(panel.getByLabel('あなたの評価')).toBeDisabled()
  fail = false
  await panel.getByRole('button', { name: '再試行' }).click()
  await expect(panel.getByLabel('あなたの評価')).toContainText('Lv.5')
  await page.route('**/api/auth/me', route => route.fulfill({ json: { user: null } }))
  await page.reload()
  await open()
  await expect(panel.getByRole('link', { name: 'ログインして難易度を投票' })).toHaveAttribute('href', /\/login\?next=/)
  await expect(panel.getByRole('combobox')).toHaveCount(0)
})

for (const width of [320, 375, 414, 768]) {
  test(`difficulty modal fits ${width}px and restores focus on Escape`, async ({ page }, testInfo) => {
    await page.emulateMedia({ colorScheme: 'dark' })
    await page.setViewportSize({ width, height: 900 })
    await page.goto('/problems/11111111-1111-4111-8111-111111111111')
    const trigger = page.getByRole('button', { name: '難易度評価', exact: true })
    const dialog = page.getByRole('dialog', { name: '難易度評価', exact: true })
    await expect(dialog).not.toBeVisible()
    await trigger.click()
    await expect(dialog.getByLabel('あなたの評価')).toBeEnabled()
    await dialog.getByLabel('あなたの評価').click()
    await expect(dialog.locator('.difficulty-options .difficulty-dot')).toHaveCount(9)
    await expect(dialog.getByRole('option', { name: 'Lv.10', exact: true }).locator('svg')).toHaveCount(1)
    await page.screenshot({ path: testInfo.outputPath(`difficulty-options-${width}.png`) })
    await page.keyboard.press('Escape')
    await expect(dialog).toBeVisible()
    await expect(dialog.getByRole('listbox')).toHaveCount(0)
    await dialog.getByRole('combobox').press('ArrowDown')
    await dialog.getByRole('combobox').press('End')
    await dialog.getByRole('combobox').press('Enter')
    await expect(dialog.getByRole('combobox')).toContainText('Lv.10')
    await dialog.getByRole('combobox').click()
    await page.getByRole('option', { name: 'Lv.8', exact: true }).click()
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
    const bounds = await dialog.boundingBox()
    expect(bounds!.x).toBeGreaterThanOrEqual(0)
    expect(bounds!.x + bounds!.width).toBeLessThanOrEqual(width)
    await page.screenshot({ path: testInfo.outputPath(`difficulty-modal-${width}.png`) })
    await page.keyboard.press('Escape')
    await expect(dialog).not.toBeVisible()
    await expect(trigger).toBeFocused()
    await trigger.click()
    await expect(dialog.getByLabel('あなたの評価')).not.toContainText('Lv.8')
    await dialog.getByRole('button', { name: '閉じる', exact: true }).click()
    await expect(dialog).not.toBeVisible()
  })
}

for (const width of [320, 375, 414, 768]) {
  test(`vote distribution expands on demand at ${width}px`, async ({ page }, testInfo) => {
    await page.emulateMedia({ colorScheme: 'dark' })
    await page.setViewportSize({ width, height: 900 })
    await page.route('**/api/my/difficulty-votes/*', route => route.fulfill({ json: {
      difficulty: 4, difficultyAverage: 5, difficultyVoteCount: 6,
      difficultyDistribution: [0, 0, 0, 3, 0, 3, 0, 0, 0, 0],
    } }))
    await page.goto('/problems/11111111-1111-4111-8111-111111111111')
    const trigger = page.getByRole('button', { name: '難易度評価', exact: true })
    await trigger.click()
    const dialog = page.getByRole('dialog', { name: '難易度評価', exact: true })
    await expect(dialog.getByRole('combobox')).toBeEnabled()
    const distribution = dialog.getByRole('region', { name: '難易度の投票分布' })
    await expect(distribution).not.toBeVisible()
    const summary = dialog.getByText('投票の分布', { exact: true })
    await summary.focus()
    await page.keyboard.press('Enter')
    await expect(distribution).toBeVisible()
    await expect(distribution.getByRole('listitem')).toHaveCount(10)
    await expect(distribution.getByRole('listitem').nth(3)).toContainText('3票')
    await expect(distribution.getByRole('listitem').nth(5)).toContainText('3票')
    await expect(distribution.getByRole('listitem').nth(0)).toContainText('0票')
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
    await page.screenshot({ path: testInfo.outputPath(`distribution-${width}.png`) })
    await summary.click()
    await expect(distribution).not.toBeVisible()
    await summary.click()
    await page.keyboard.press('Escape')
    await trigger.click()
    await expect(distribution).not.toBeVisible()
  })
}
