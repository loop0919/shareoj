import { expect, test } from '@playwright/test'
import { origin, seedProblem, user } from './helpers'
import { recordAccepted } from './schedule'

test('実績を非公開にしても本人には表示し、匿名で順位を残す', { tag: '@ADR-0058' }, async ({ browser, page }, testInfo) => {
  const author = await user(browser, 'erin')
  const owner = await user(browser, 'frank')
  const id = await seedProblem(author, '実績の公開設定')
  expect((await author.request.put(`/api/my/problems/${id}/publication`, { headers: { origin }, data: { version: 1, publish: true } })).ok()).toBe(true)
  await recordAccepted(owner.request, id, 'frank')
  const path = '/users/frank?tab=statistics'
  await page.goto(path)
  await expect(page.getByRole('heading', { name: '活動記録' })).toBeVisible()
  const rank = page.getByRole('button', { name: /^AC問題数ランキング/ })
  const label = await rank.getAttribute('aria-label')
  await page.screenshot({ path: testInfo.outputPath('statistics.png'), fullPage: true })
  await rank.click()
  await expect(page.getByRole('dialog').getByRole('link', { name: 'frank' })).toBeVisible()

  try {
    await owner.goto('/my/settings?tab=visibility')
    await owner.getByLabel('実績を公開する').uncheck()
    await owner.getByRole('button', { name: '変更を保存' }).click()
    await expect(owner.getByText('保存しました。')).toBeVisible()
    await page.reload()
    await expect(page.getByRole('button', { name: '実績', exact: true })).toHaveCount(0)
    expect((await page.request.get('/api/users/frank/statistics')).status()).toBe(404)
    await owner.goto('/my')
    await owner.getByRole('button', { name: '実績', exact: true }).click()
    await expect(owner).toHaveURL('/my?tab=statistics')
    await expect(owner.getByRole('heading', { name: '活動記録' })).toBeVisible()
    await expect(owner.getByRole('button', { name: label!, exact: true })).toBeVisible()
    await owner.getByRole('link', { name: '公開設定', exact: true }).click()
    await expect(owner).toHaveURL('/my/settings?tab=visibility')
    await expect(owner.getByRole('region', { name: '実績', exact: true }).getByLabel('実績を公開する')).not.toBeChecked()
    await owner.goto(path)
    await expect(owner.getByRole('heading', { name: '活動記録' })).toBeVisible()
    await owner.getByRole('button', { name: label!, exact: true }).click()
    await expect(owner.getByRole('dialog').getByText('匿名ユーザー')).toBeVisible()
    await expect(owner.getByRole('dialog').getByRole('link', { name: 'frank' })).toHaveCount(0)
  } finally {
    await owner.request.put('/api/my/visibility', { headers: { origin }, data: { public: true, activity: true, named: true } })
    await author.context().close()
    await owner.context().close()
  }
})
