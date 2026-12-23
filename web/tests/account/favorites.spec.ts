import { expect, test } from '@playwright/test'
import { randomUUID } from 'node:crypto'
import { shortId } from '../../shared/utils/short-id'
import { origin, seedProblem, signIn, user } from './helpers'
import { moveContest, recordAccepted } from './schedule'

test('自分のお気に入りから公開問題と開催中の問題を開ける', { tag: '@ADR-0061' }, async ({ browser, page }, testInfo) => {
  const author = await user(browser, 'erin')
  const id = await seedProblem(author, 'もう一度解きたい問題')
  expect((await author.request.put(`/api/my/problems/${id}/publication`, { headers: { origin }, data: { version: 1, publish: true } })).ok()).toBe(true)
  const contest = randomUUID()
  const problem = await seedProblem(author, 'あとで解く問題')
  const start = Date.now() + 86400000
  expect((await author.request.put(`/api/my/contests/${contest}`, { headers: { origin }, data: {
    title: 'お気に入りの確認', version: 0, description: '', problems: [{ id: problem, points: 100 }],
    startsAt: new Date(start).toISOString(), endsAt: new Date(start + 3600000).toISOString(),
  } })).ok()).toBe(true)
  await moveContest(author.request, contest, { startsIn: 0 })

  await signIn(page, 'frank')
  await page.getByRole('button', { name: 'お気に入り', exact: true }).click()
  await expect(page).toHaveURL('/my?tab=favorites')
  const empty = page.getByText('お気に入りの問題はまだありません。')
  await expect(empty).toBeVisible()
  await recordAccepted(page.request, id, 'frank')
  const path = `/problems/${shortId(id)}`
  const contestPath = `/contests/${shortId(contest)}/A`
  const toggle = page.getByRole('button', { name: /お気に入り/ })
  for (const url of [path, contestPath]) {
    await page.goto(url)
    await toggle.click()
    await expect(toggle).toHaveAttribute('aria-pressed', 'true')
  }
  await author.goto('/users/frank')
  await expect(author.getByRole('navigation', { name: '公開コンテンツ' })).toBeVisible()
  await expect(author.getByRole('button', { name: 'お気に入り' })).toHaveCount(0)
  await author.context().close()

  await page.goto('/my?tab=favorites')
  const table = page.getByRole('table', { name: 'お気に入りの問題' })
  await expect(table.getByRole('row').filter({ hasText: 'もう一度解きたい問題' })).toContainText('AC 済み')
  await expect(table.getByText('Lv.3')).toHaveCount(1)
  for (const width of [1280, 320]) {
    await page.setViewportSize({ width, height: 900 })
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
    await page.screenshot({ path: testInfo.outputPath(`favorites-${width}.png`), fullPage: true })
  }
  for (const [name, url] of [['A - あとで解く問題', contestPath], ['もう一度解きたい問題', path]] as const) {
    await table.getByRole('link', { name }).click()
    await expect(page).toHaveURL(url)
    await toggle.click()
    await expect(toggle).toHaveAttribute('aria-pressed', 'false')
    await page.goBack()
  }
  await expect(empty).toBeVisible()
  await moveContest(page.request, contest, { endsIn: 0 })
})
