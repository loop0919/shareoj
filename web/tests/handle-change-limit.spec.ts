import { expect, test } from './fixtures/account'

test('the user ID change limit reaches the settings screen with the wait time', async ({ page, request }) => {
  const response = await request.put('/api/my/profile', {
    headers: { Cookie: 'openoj_access=valid-access', Origin: 'https://judge.example' },
    data: { handle: 'limited', avatar: '', version: 1, accounts: {} },
  })
  expect(response.status()).toBe(429)
  expect(response.headers()['retry-after']).toBe('9000')
  const failure = await response.json()
  expect(failure.data).toEqual({ code: 'handle_change_limit', retryAfter: 9000 })
  await page.route('**/api/my/profile', route => route.request().method() === 'PUT'
    ? route.fulfill({ status: 429, json: failure })
    : route.fallback())
  await page.goto('/my/settings')
  await page.getByLabel('ユーザーID', { exact: true }).fill('limited')
  await page.getByRole('button', { name: '変更を保存', exact: true }).click()
  await expect(page.getByRole('alert')).toHaveText('ユーザーIDは1日に3回まで変更できます。あと2時間30分で変更できます。')
})
