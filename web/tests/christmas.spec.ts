import { expect, test } from '@playwright/test'

// Japan time decides the season: 2026-12-31T15:30Z is already New Year's Day in Tokyo.
const december = new Date('2026-12-15T12:00:00+09:00')

test('in December the top page snows behind its content and the wordmarks wear a Santa hat', async ({ page }) => {
  await page.clock.setFixedTime(december)
  await page.emulateMedia({ reducedMotion: 'no-preference' })
  await page.goto('/')
  const home = page.getByRole('link', { name: 'ShareOJ ホーム' })
  const snow = page.locator('.home-snow')
  await expect(snow).toBeVisible()
  await expect(home.locator('.christmas-hat')).toBeVisible()
  await expect(page.locator('.hero-name .christmas-hat')).toBeVisible()
  // The hat is decoration: the names stay the same.
  await expect(home).toHaveText('ShareOJ(β)')
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('ShareOJ')
  expect(await snow.evaluate(el => getComputedStyle(el).pointerEvents)).toBe('none')
  expect(await snow.evaluate(el => el.getAnimations({ subtree: true }).length)).toBeGreaterThan(0)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  // The snow takes no clicks, and only the top page has it.
  await page.getByRole('link', { name: '問題を見る' }).click()
  await expect(page).toHaveURL(/\/problems$/)
  await expect(snow).toHaveCount(0)
  await expect(home.locator('.christmas-hat')).toBeVisible()
})

test('reduced motion keeps the hat but hides the snow', async ({ page }) => {
  await page.clock.setFixedTime(december)
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await page.goto('/')
  await expect(page.getByRole('link', { name: 'ShareOJ ホーム' }).locator('.christmas-hat')).toBeVisible()
  await expect(page.locator('.home-snow')).toBeHidden()
  await page.emulateMedia({ reducedMotion: 'no-preference' })
  await expect(page.locator('.home-snow')).toBeVisible()
})

for (const [label, at] of [['November 30 in Japan', '2026-11-30T23:59:00+09:00'], ['New Year in Japan', '2026-12-31T15:30:00Z']]) {
  test(`outside December nothing changes: ${label}`, async ({ page }) => {
    await page.clock.setFixedTime(new Date(at))
    await page.emulateMedia({ reducedMotion: 'no-preference' })
    await page.goto('/')
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('ShareOJ')
    await page.waitForFunction(() => (document.querySelector('#__nuxt') as any)?.__vue_app__?.config.globalProperties.$nuxt.isHydrating === false)
    await expect(page.locator('.christmas-hat')).toHaveCount(0)
    await expect(page.locator('.home-snow')).toHaveCount(0)
  })
}
