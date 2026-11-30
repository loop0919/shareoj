import { test, expect } from '@playwright/test'

const base = 'http://127.0.0.1:13000'
const notice = 'このアカウントは停止されています。'
const generic = 'ログインできませんでした。入力内容と接続を確認して、もう一度お試しください。'

async function login(page: import('@playwright/test').Page, username: string, password: string, visit = true) {
  // The BFF accepts only the site's own origin, which the test server does not have.
  await page.route('**/api/auth/login', async route => {
    await route.fulfill({ response: await route.fetch({ headers: { ...route.request().headers(), origin: 'https://judge.example' } }) })
  })
  if (visit) await page.goto('/login')
  await page.getByLabel('メールアドレス').fill(username)
  await page.getByLabel('パスワード').fill(password)
  await page.getByRole('button', { name: 'ログイン', exact: true }).click()
}

test('password login of a suspended account shows the notice and keeps no session', async ({ page, context }) => {
  await login(page, 'suspended@example.com', 'password')
  const alert = page.getByRole('alert')
  await expect(alert).toContainText(notice)
  await expect(alert.getByRole('link', { name: '問い合わせ窓口' })).toHaveAttribute('href', '/privacy#article-12')
  await expect(page).toHaveURL(/\/login$/)
  expect((await context.cookies()).filter(c => c.name.startsWith('openoj_'))).toEqual([])
})

test('a failed login of another kind keeps the generic message', async ({ page }) => {
  await login(page, 'user@example.com', 'wrong-password')
  await expect(page.getByRole('alert')).toHaveText(generic)
})

test('a stored session of a suspended account is signed out without a refresh', async ({ page, context, request }) => {
  const before = (await (await request.get('http://127.0.0.1:18080/fixture/hits?key=refresh-suspended')).json()).hits
  await context.addCookies([
    { name: 'openoj_access', value: 'suspended-access', url: base },
    { name: 'openoj_refresh', value: 'suspended-refresh', url: base },
  ])
  await page.goto('/problems')
  await expect(page).toHaveURL(/\/login\?suspended=1$/)
  await expect(page.getByRole('alert')).toContainText(notice)
  expect((await context.cookies()).filter(c => c.name.startsWith('openoj_'))).toEqual([])
  const after = (await (await request.get('http://127.0.0.1:18080/fixture/hits?key=refresh-suspended')).json()).hits
  expect(after).toBe(before)
})

const suspendedSession = [
  { name: 'openoj_access', value: 'suspended-access', url: base },
  { name: 'openoj_refresh', value: 'suspended-refresh', url: base },
]

test('the BFF answers a suspended account with its code and clears the cookies', async ({ context }) => {
  await context.addCookies(suspendedSession)
  const response = await context.request.get('/api/my/problems')
  expect(response.status()).toBe(401)
  expect((await response.json()).data.code).toBe('account_suspended')
  // Only the short-lived mark that tells the next page why the session ended is left.
  const cookies = (await context.cookies()).filter(c => c.name.startsWith('openoj_'))
  expect(cookies.map(c => [c.name, c.value, c.httpOnly, c.sameSite, c.path])).toEqual([['openoj_suspended', '1', true, 'Lax', '/']])
  expect(cookies[0]!.expires).toBeGreaterThan(Date.now() / 1000 + 240)
  expect(cookies[0]!.expires).toBeLessThan(Date.now() / 1000 + 360)
})

test('a refused call that falls back to the public answer still leads to the notice', async ({ page, context }) => {
  await context.addCookies(suspendedSession)
  const list = await context.request.get('/api/problems?solved=unsolved')
  expect(list.status()).toBe(200)
  expect((await list.json()).solved).toBe('')
  await page.goto('/problems')
  await expect(page).toHaveURL(/\/login\?suspended=1$/)
  await expect(page.getByRole('alert')).toContainText(notice)
  expect((await context.cookies()).filter(c => c.name.startsWith('openoj_'))).toEqual([])
})

test('a page whose server load falls back to the public answer still leads to the notice', async ({ page, context }) => {
  await context.addCookies(suspendedSession)
  await page.goto('/problems?solved=unsolved')
  await expect(page).toHaveURL(/\/login\?suspended=1$/)
  await expect(page.getByRole('alert')).toContainText(notice)
  expect((await context.cookies()).filter(c => c.name.startsWith('openoj_'))).toEqual([])
})

test('a session signed in after the mark is asked about, and the mark goes', async ({ context }) => {
  await context.addCookies([{ name: 'openoj_suspended', value: '1', url: base }, { name: 'openoj_access', value: 'valid-access', url: base }])
  expect(await (await context.request.get('/api/auth/me')).json()).toEqual({ user: { id: 'session-user' } })
  expect((await context.cookies()).find(c => c.name === 'openoj_suspended')).toBeUndefined()
})

test('the mark is told once', async ({ context }) => {
  await context.addCookies([{ name: 'openoj_suspended', value: '1', url: base }])
  expect(await (await context.request.get('/api/auth/me')).json()).toEqual({ user: null, suspended: true })
  expect(await (await context.request.get('/api/auth/me')).json()).toEqual({ user: null })
})

test('opening the login page with a suspended session shows the notice', async ({ page, context }) => {
  await context.addCookies(suspendedSession)
  await page.goto('/login')
  await expect(page).toHaveURL(/\/login\?suspended=1$/)
  await expect(page.getByRole('alert')).toContainText(notice)
  await expect(page.getByRole('alert')).toHaveCount(1)
})

test('a failed login after the suspended notice replaces it with the generic message', async ({ page }) => {
  await page.goto('/login?suspended=1')
  await expect(page.getByRole('alert')).toContainText(notice)
  await login(page, 'user@example.com', 'wrong-password', false)
  await expect(page.getByRole('alert')).toHaveText(generic)
  await expect(page.getByRole('alert')).toHaveCount(1)
})

test('a suspended login from a clean page shows only the suspended notice', async ({ page }) => {
  await login(page, 'suspended@example.com', 'password')
  await expect(page.getByRole('alert')).toHaveCount(1)
  await expect(page.getByRole('alert')).toContainText(notice)
})
