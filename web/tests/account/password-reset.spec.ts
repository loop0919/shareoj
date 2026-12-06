import { expect, test, type APIRequestContext } from '@playwright/test'
import { origin, signIn } from './helpers'

// A confirmed password account of its own, because the reset changes its password.
async function registered(request: APIRequestContext, email: string) {
  expect((await request.post('/api/auth/signup', { headers: { origin }, data: { email, password: 'OldPassword123!' } })).status()).toBe(200)
  expect((await request.post('/api/auth/confirm-signup', { headers: { origin }, data: { email, code: '123456' } })).status()).toBe(200)
}

test('resets a forgotten password from the login page and ends the session in this browser', async ({ page }) => {
  const email = `reset-${Date.now()}@example.test`
  await registered(page.request, email)
  // A session from before the reset, signed in with the old password.
  expect((await page.request.post('/api/auth/login', { headers: { origin }, data: { username: email, password: 'OldPassword123!' } })).status()).toBe(200)
  expect((await page.context().cookies()).some(c => c.name === 'openoj_access')).toBe(true)

  await page.setViewportSize({ width: 320, height: 740 })
  await page.goto('/login')
  await page.getByRole('link', { name: 'パスワードを忘れた方', exact: true }).click()
  await expect(page).toHaveURL('/password-reset')
  await expect(page.getByRole('heading', { name: 'パスワードを再設定', exact: true })).toBeVisible()
  await page.getByLabel('メールアドレス', { exact: true }).fill(email)
  await page.getByRole('button', { name: '確認コードを送信', exact: true }).click()
  await expect(page.getByRole('heading', { name: '新しいパスワードを設定', exact: true })).toBeVisible()
  await expect(page.getByRole('status')).toContainText('確認コードを送信しました')
  await expect(page.getByRole('button', { name: /再送まで/ })).toBeDisabled()

  await page.getByLabel('確認コード', { exact: true }).fill('000000')
  await page.getByLabel('新しいパスワード', { exact: true }).fill('NewPassword123!')
  await page.getByLabel('新しいパスワード（確認）').fill('OtherPassword123!')
  await page.getByRole('button', { name: 'パスワードを再設定', exact: true }).click()
  await expect(page.getByRole('alert')).toContainText('一致しません')
  await page.getByLabel('新しいパスワード（確認）').fill('NewPassword123!')
  await page.getByRole('button', { name: 'パスワードを再設定', exact: true }).click()
  await expect(page.getByRole('alert')).toContainText('確認コード')
  await page.getByLabel('確認コード', { exact: true }).fill('123456')
  await page.getByRole('button', { name: 'パスワードを再設定', exact: true }).click()
  await expect(page.getByRole('heading')).toHaveText('パスワードを再設定しました')
  await expect(page.getByRole('main')).toContainText('ほかの端末でのログインは、1時間以内に終了します。')
  expect((await page.context().cookies()).some(c => c.name === 'openoj_access' || c.name === 'openoj_refresh')).toBe(false)
  expect(await page.evaluate(() => JSON.stringify(localStorage) + JSON.stringify(sessionStorage))).not.toContain('Password123')
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)

  await page.getByRole('link', { name: 'ログインへ進む' }).click()
  await page.getByLabel('メールアドレス').fill(email)
  await page.getByLabel('パスワード', { exact: true }).fill('OldPassword123!')
  await page.getByRole('button', { name: 'ログイン', exact: true }).click()
  await expect(page.getByRole('alert')).toContainText('ログインできませんでした')
  await page.getByLabel('パスワード', { exact: true }).fill('NewPassword123!')
  await page.getByRole('button', { name: 'ログイン', exact: true }).click()
  await expect(page).toHaveURL('/onboarding')
})

test('reset endpoints reject cross-origin requests and answer unknown addresses like registered ones', async ({ request }) => {
  for (const action of ['forgot-password', 'confirm-forgot-password']) {
    expect((await request.post(`/api/auth/${action}`, { headers: { origin: 'https://attacker.example' }, data: {} })).status()).toBe(403)
  }
  const email = `known-${Date.now()}@example.test`
  await registered(request, email)
  const known = await request.post('/api/auth/forgot-password', { headers: { origin }, data: { email } })
  const unknown = await request.post('/api/auth/forgot-password', { headers: { origin }, data: { email: `unknown-${Date.now()}@example.test` } })
  expect(known.status()).toBe(200)
  expect(await unknown.json()).toEqual(await known.json())
  expect(unknown.status()).toBe(200)
  expect(known.headers()['cache-control']).toBe('no-store')
  expect(known.headers()['set-cookie']).toBeUndefined()
})

test('settings link a password account to the reset page', async ({ page }) => {
  await signIn(page)
  await page.goto('/my/settings')
  await page.getByRole('button', { name: '認証設定', exact: true }).click()
  await page.getByRole('link', { name: 'パスワードを再設定', exact: true }).click()
  await expect(page).toHaveURL('/password-reset')
})
