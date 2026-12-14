import { expect, test } from './fixtures/account'
import { shortId } from '../shared/utils/short-id'

const id = '11111111-1111-4111-8111-111111111111'
const date = new Date(Date.now() + 9 * 3600000).toISOString().slice(0, 10)
const statistics = {
  values: { solved: 1, languages: 2, highest: 3, activeDays: 1, acDays: 1, longest: 1, published: 1, rounds: 1, easy: 1, competitions: 1 },
  ranks: { solved: 2, languages: 1, acDays: 12, longest: 6, published: 3, rounds: 2, easy: 1 },
  historyVisible: true,
  activity: [{ date, submitted: 4, accepted: 1, first: 1, published: 0, problems: [id] }],
  problems: [{ id, title: 'A + B', level: 3, published: false, languages: ['C++', 'Python'] },
    { id: '22222222-2222-4222-8222-222222222222', title: '数列', level: 4, published: true, languages: [] }],
  rounds: [{ at: '2026-10-01T13:00:00Z', easy: { id, result: 'ac' }, hard: { id: '', result: '' } }],
  contests: [{ id, title: 'Practice', startsAt: '2026-09-03T10:00:00Z', rank: 3, participants: 8, score: '100', solved: 1, problems: 3 }],
}

test('実績で活動日と言語から問題を開き、匿名を含む月間順位を確認できる', { tag: '@ADR-0058' }, async ({ page }) => {
  await page.route('**/api/users/alice/statistics', route => route.fulfill({ json: statistics }))
  await page.route('**/api/rankings?*', route => route.fulfill({ json: {
    items: [{ handle: '', rank: 1, value: 3 }, { handle: 'alice', rank: 2, value: 1 }], total: 2,
  } }))
  await page.goto('/users/alice')
  await page.getByRole('button', { name: '実績', exact: true }).click()
  await expect(page).toHaveURL(/tab=statistics/)
  await expect(page.getByRole('link', { name: 'Practice' })).toBeVisible()
  await page.getByRole('button', { name: /提出数 4件/ }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.getByRole('link', { name: 'A + B' })).toHaveAttribute('href', '/problems/' + shortId(id))
  await page.keyboard.press('Escape')
  await page.getByRole('button', { name: /Python/ }).click()
  await expect(dialog).toContainText('A + B')
  await page.keyboard.press('Escape')
  await page.getByRole('button', { name: 'AC問題数ランキング 2位', exact: true }).click()
  await expect(dialog.getByText('匿名ユーザー')).toBeVisible()
  await expect(dialog.getByRole('link')).toHaveCount(1)
  const request = page.waitForRequest(req => req.url().includes('rankings?') && new URL(req.url()).searchParams.get('period') === date.slice(0, 7))
  await dialog.getByRole('button', { name: '月間' }).click()
  expect(new URL((await request).url()).searchParams.get('metric')).toBe('solved')
  await expect(dialog.getByRole('combobox', { name: '年' })).toHaveValue(date.slice(0, 4))
  await expect(dialog.getByRole('combobox', { name: '月' })).toHaveValue(String(Number(date.slice(5, 7))))
  await page.keyboard.press('Escape')
  for (const width of [320, 768, 1200]) {
    await page.setViewportSize({ width, height: 800 })
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  }
})

test('定期便は日本時間の出題年月で絞り込み、年月と出題日を昇順に表示する', { tag: '@ADR-0058' }, async ({ page }) => {
  const dates = ['2025-01-02T13:00:00Z', '2025-12-29T13:00:00Z', '2025-12-31T15:00:00Z', '2026-01-05T13:00:00Z']
  const rounds = dates.map(at => ({ ...statistics.rounds[0], at }))
  await page.route('**/api/users/alice/statistics', route => route.fulfill({ json: { ...statistics, rounds } }))
  await page.goto('/users/alice?tab=statistics')
  const period = page.getByRole('group', { name: '出題年月' })
  const year = period.getByRole('combobox', { name: '年', exact: true })
  const month = period.getByRole('combobox', { name: '月', exact: true })
  await expect(year.locator('option')).toHaveText(['2025年', '2026年'])
  await expect(month.locator('option')).toHaveText(Array.from({ length: 12 }, (_, i) => `${i + 1}月`))
  await expect(year).toHaveValue('2026')
  await expect(month).toHaveValue('1')
  await expect(page.getByRole('table', { name: /の定期便/ })).toHaveCount(1)
  const january = page.getByRole('table', { name: '2026年1月' })
  await expect(january.locator('thead th')).toHaveText(['出題日', '1 (木)', '5 (月)'])
  const standings = january.getByRole('link', { name: '2026年1月1日木曜日の順位表' })
  const url = new URL((await standings.getAttribute('href'))!, page.url())
  expect(url.pathname).toBe('/featured/standings')
  expect(url.searchParams.get('at')).toBe(dates[2])
  await expect(january.getByRole('link', { name: 'AC' }).last()).toHaveAttribute('href', '/problems/' + shortId(id))
  await month.selectOption('12')
  await expect(january).toHaveCount(0)
  await expect(page.getByText('この月の定期便に集計済みの回はありません。')).toBeVisible()
  await year.selectOption('2025')
  await expect(page.getByRole('table', { name: '2025年12月' }).locator('thead th')).toHaveText(['出題日', '29 (月)'])
  await month.selectOption('1')
  await expect(page.getByRole('table', { name: '2025年1月' }).locator('thead th')).toHaveText(['出題日', '2 (木)'])
})

test('集計済みの定期便がなければ出題年月と表を表示しない', async ({ page }) => {
  await page.route('**/api/my/statistics', route => route.fulfill({ json: { ...statistics, rounds: [] } }))
  await page.goto('/my?tab=statistics')
  await expect(page.getByRole('heading', { name: '定期便', exact: true })).toBeVisible()
  await expect(page.getByRole('group', { name: '出題年月' })).toHaveCount(0)
  await expect(page.getByRole('table', { name: /の定期便/ })).toHaveCount(0)
})

test('実績の問題一覧とランキングは狭い画面でも右上の×で閉じられる', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 720 })
  await page.route('**/api/users/alice/statistics', route => route.fulfill({ json: statistics }))
  await page.route('**/api/rankings?*', route => route.fulfill({ json: { items: [], total: 0 } }))
  await page.goto('/users/alice?tab=statistics')
  const dialog = page.getByRole('dialog')
  const close = dialog.getByRole('button', { name: '閉じる', exact: true })
  for (const name of [/Python/, /最長連続AC日数ランキング/]) {
    await page.getByRole('button', { name }).click()
    await expect(close.locator('svg')).toBeVisible()
    const title = await dialog.getByRole('heading').boundingBox()
    const button = await close.boundingBox()
    expect(button!.x).toBeGreaterThan(title!.x + title!.width)
    expect(button!.y).toBeLessThanOrEqual(title!.y)
    await close.click()
    await expect(dialog).toBeHidden()
  }
})

test('公開設定で実績を隠すとヒートマップもユーザー名もオフになる', { tag: '@ADR-0058' }, async ({ page }) => {
  let values = { public: true, activity: true, named: true }
  await page.route('**/api/my/visibility', route => {
    if (route.request().method() === 'PUT') values = route.request().postDataJSON()
    return route.fulfill({ json: values })
  })
  await page.goto('/my/settings')
  await page.getByRole('button', { name: '公開設定', exact: true }).click()
  await expect(page).toHaveURL('/my/settings?tab=visibility')
  const section = page.getByRole('region', { name: '実績', exact: true })
  await section.getByLabel('実績を公開する').uncheck()
  for (const name of ['活動ヒートマップを公開する', 'ランキングにユーザー名を表示する']) {
    await expect(section.getByLabel(name)).toBeDisabled()
    await expect(section.getByLabel(name)).not.toBeChecked()
  }
  await section.getByRole('button', { name: '変更を保存' }).click()
  await expect(section.getByText('保存しました。')).toBeVisible()
  expect(values).toEqual({ public: false, activity: false, named: false })
  await page.goto('/users/bob?tab=statistics')
  await expect(page.getByRole('button', { name: '実績', exact: true })).toHaveCount(0)
  await expect(page.getByRole('button', { name: '問題', exact: true })).toHaveAttribute('aria-pressed', 'true')
})
