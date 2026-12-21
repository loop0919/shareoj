import { expect, test } from '@playwright/test'
import { shortId } from '../shared/utils/short-id'

const id = 'cacacaca-caca-4aca-8aca-cacacacacaca'
const path = `/contests/${shortId(id)}`
const api = `/api/my/contests/${id}/watch`
const session = { name: 'openoj_access', value: 'valid-access', url: 'http://127.0.0.1:13000' }

test('staff can show the three-column feed alongside public standings in streaming mode', { tag: '@ADR-0042' }, async ({ page, context }) => {
  await context.addCookies([session, { ...session, name: 'openoj-streaming', value: '1' }])
  const response = await page.request.get(api)
  expect(response.headers()['cache-control']).toBe('no-store')
  expect(await response.json()).toEqual([{ author: 'bob', problemIndex: 0, verdict: 'WJ' }, { author: 'carol', problemIndex: 0, verdict: 'AC' }])
  await page.goto(`${path}?view=standings`)
  await expect(page.getByText('すべての提出', { exact: true })).toHaveCount(0)
  const feed = page.getByRole('table', { name: '最新の提出' })
  await expect(feed).toHaveCount(0)
  await page.getByRole('switch', { name: '最新の提出を表示' }).check()
  await expect(feed.getByRole('rowheader')).toHaveText(['bob', 'carol'])
  await expect(feed.getByRole('cell')).toHaveText(['A', 'WJ', 'A', 'AC'])
  await page.getByRole('switch', { name: 'オンサイトのみ表示' }).check()
  await expect(feed.getByRole('rowheader')).toHaveText(['carol'])
  await expect(page.getByRole('link', { name: '観戦用画面を別タブで開く' })).toHaveAttribute('href', `${path}/watch?scope=onsite`)
})

test('the separate watch window updates in place and clears results when access ends', async ({ page, context }) => {
  await context.addCookies([session])
  await page.goto(`${path}?view=standings`)
  await page.getByText('提出', { exact: true }).click()
  const popup = page.waitForEvent('popup')
  await page.getByRole('navigation', { name: 'コンテストメニュー' }).getByRole('link', { name: /^観戦用画面/ }).click()
  const watch = await popup
  await expect(watch.locator('td')).toHaveText(['A', 'WJ', 'A', 'AC'])
  await expect(watch.locator('a, .site-header, .contest-clock')).toHaveCount(0)
  await watch.setViewportSize({ width: 320, height: 720 })
  await watch.clock.install()
  await watch.reload()
  await expect(watch.locator('td')).toHaveText(['A', 'WJ', 'A', 'AC'])
  await watch.route(`**${api}`, route => route.fulfill({
    json: [{ author: 'abcdefghijklmnopqrst', problemIndex: 26, verdict: 'TLE' }, { author: 'bob', problemIndex: 1, verdict: 'WA' }, { author: 'carol', problemIndex: 2, verdict: 'CE' }],
  }))
  await watch.clock.fastForward(5000)
  await expect(watch.locator('td')).toHaveText(['AA', 'TLE', 'B', 'WA', 'C', 'CE'])
  expect(await watch.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  await watch.route(`**${api}`, route => route.fulfill({ status: 404, json: {} }))
  await watch.clock.fastForward(5000)
  await expect(watch.getByRole('alert')).toContainText('スタッフだけ')
  await expect(watch.locator('table')).toHaveCount(0)
})

test('a participant and a signed-out viewer cannot open watch results', async ({ page, context }) => {
  expect((await page.request.get(api)).status()).toBe(401)
  await context.addCookies([session])
  const other = `/contests/${shortId('88888888-8888-4888-8888-888888888888')}`
  await page.goto(`${other}?view=standings`)
  await expect(page.getByRole('heading', { name: '公式順位表' })).toBeVisible()
  await expect(page.locator('a[href*="/watch"]')).toHaveCount(0)
  await page.goto(`${other}/watch`)
  await expect(page.getByRole('alert')).toContainText('スタッフだけ')
  await expect(page.locator('table')).toHaveCount(0)
})
