import { expect, test } from './fixtures/account'

const problemId = '11111111-1111-4111-8111-111111111111'
const postId = '77777777-7777-4777-8777-777777777777'
const tagsLoaded = (page: import('@playwright/test').Page) => page.waitForResponse(response => new URL(response.url()).pathname === '/api/tags')

// Problem tags are hidden on every visit; these tests turn them on for the page in view.
const showProblemTags = (page: import('@playwright/test').Page) => page.getByRole('switch', { name: 'タグを表示' }).check()
// The problem list keeps its tag search in the panel of conditions, which every visit opens closed.
const openConditions = (page: import('@playwright/test').Page) => page.getByRole('button', { name: /^絞り込み・並び替え/ }).click()

test('problem tags link to the problems that carry them', { tag: '@ADR-0029' }, async ({ page }, testInfo) => {
  await page.goto(`/problems/${problemId}`)
  await showProblemTags(page)
  const tags = page.locator('.problem-meta').getByRole('list', { name: 'タグ' })
  await expect(tags.getByRole('link')).toHaveText(['DP', 'グラフ'])
  await tags.getByRole('link', { name: 'DP', exact: true }).click()
  await expect(page).toHaveURL('/problems?tag=DP')
  await expect(page).toHaveTitle('タグ「DP」の問題 | ShareOJ')
  // The search box shows the tag in use, with a button beside it to clear the filter.
  await openConditions(page)
  const search = page.getByRole('combobox', { name: 'タグで絞り込む' })
  await expect(search).toHaveValue('DP')
  // The filtered list is another page, so its tags start hidden again.
  const table = page.getByRole('table')
  await expect(table.getByRole('link', { name: 'A + B', exact: true })).toBeVisible()
  await expect(table.getByRole('list', { name: 'タグ' })).toHaveCount(0)
  await showProblemTags(page)
  await expect(table.getByRole('list', { name: 'タグ' }).getByRole('link')).toHaveText(['DP', 'グラフ'])
  await page.screenshot({ path: testInfo.outputPath('problems-filtered.png') })
  await page.getByRole('link', { name: '絞り込みを解除' }).click()
  await expect(page).toHaveURL('/problems')
  await expect(page.getByRole('switch', { name: 'タグを表示' })).not.toBeChecked()
  await expect(page.getByRole('search')).toHaveCount(0)
})

test('problem tags stay hidden until the viewer turns them on for the page', { tag: '@ADR-0029' }, async ({ page }, testInfo) => {
  await page.goto(`/problems/${problemId}`)
  await expect(page.getByRole('heading', { name: 'A + B', level: 1 })).toBeVisible()
  await expect(page.getByRole('list', { name: 'タグ' })).toHaveCount(0)
  // The server renders them hidden too, so tags never flash before hydration.
  expect(await (await page.request.get(`/problems/${problemId}`)).text()).not.toContain('aria-label="タグ"')
  const toggle = page.getByRole('switch', { name: 'タグを表示' })
  await expect(toggle).not.toBeChecked()
  await expect(toggle).toHaveAccessibleDescription('解法のヒントになることがあります。')
  await page.screenshot({ path: testInfo.outputPath('problem-tags-off.png') })
  await toggle.click()
  await expect(page.locator('.problem-meta').getByRole('list', { name: 'タグ' }).getByRole('link')).toHaveText(['DP', 'グラフ'])
  await expect(page.getByText('解法のヒントになることがあります。')).toHaveCount(0)
  await page.screenshot({ path: testInfo.outputPath('problem-tags-on.png') })
  await page.emulateMedia({ colorScheme: 'dark' })
  await page.screenshot({ path: testInfo.outputPath('problem-tags-on-dark.png') })
  await page.emulateMedia({ colorScheme: 'light' })
  // The choice lasts while the problem stays open, across its tabs.
  await page.getByRole('navigation', { name: '問題メニュー' }).getByRole('link', { name: '解説' }).click()
  await page.getByRole('navigation', { name: '問題メニュー' }).getByRole('link', { name: '問題文' }).click()
  await expect(toggle).toBeChecked()
  await expect(page.locator('.problem-meta').getByRole('list', { name: 'タグ' })).toBeVisible()

  // Other pages, and the same page opened again, start with the tags hidden.
  await page.goto('/problems')
  await expect(page.getByRole('table').getByRole('link', { name: 'A + B', exact: true })).toBeVisible()
  await expect(toggle).not.toBeChecked()
  await expect(page.getByRole('list', { name: 'タグ' })).toHaveCount(0)
  await page.goto(`/problems/${problemId}`)
  await expect(toggle).not.toBeChecked()
  await expect(page.getByRole('list', { name: 'タグ' })).toHaveCount(0)
  // Post tags are not spoilers and are always shown.
  await page.goto(`/blog/${postId}`)
  await expect(page.getByRole('list', { name: 'タグ' }).getByRole('link')).toHaveText(['DP', 'Rust'])
  // Display settings are back for the contest timer, but tags still belong to each page.
  await page.goto('/my/settings?tab=display')
  await expect(page.getByRole('button', { name: '表示設定' })).toHaveAttribute('aria-pressed', 'true')
  await expect(toggle).toHaveCount(0)
})

test('signed-out viewers can show problem tags from the problem list', { tag: ['@ADR-0026', '@ADR-0029'] }, async ({ page }, testInfo) => {
  await page.route('**/api/auth/me', route => route.fulfill({ json: { user: null } }))
  await page.goto('/problems')
  await expect(page.getByRole('link', { name: 'ログイン', exact: true }).first()).toBeVisible()
  const toggle = page.getByRole('switch', { name: 'タグを表示' })
  await expect(toggle).not.toBeChecked()
  await expect(toggle).toHaveAccessibleDescription('解法のヒントになることがあります。')
  await page.screenshot({ path: testInfo.outputPath('problems-tags-off.png') })
  await toggle.click()
  const row = page.getByRole('row').filter({ has: page.getByRole('link', { name: 'A + B', exact: true }) })
  await expect(row.getByRole('list', { name: 'タグ' }).getByRole('link')).toHaveText(['DP', 'グラフ'])
  await openConditions(page)
  await expect(page.getByRole('search', { name: '問題をタグで絞り込む' })).toBeVisible()
  await expect(page.getByText('解法のヒントになることがあります。')).toHaveCount(0)
  await page.screenshot({ path: testInfo.outputPath('problems-tags-on.png') })
  await page.emulateMedia({ colorScheme: 'dark' })
  await page.screenshot({ path: testInfo.outputPath('problems-tags-on-dark.png') })
  await page.emulateMedia({ colorScheme: 'light' })
  await page.setViewportSize({ width: 390, height: 844 })
  await page.screenshot({ path: testInfo.outputPath('problems-tags-on-390.png') })

  // The problem page has a switch of its own.
  await row.getByRole('link', { name: 'A + B', exact: true }).click()
  await expect(page.getByRole('heading', { name: 'A + B', level: 1 })).toBeVisible()
  await expect(page.getByRole('list', { name: 'タグ' })).toHaveCount(0)
  await toggle.click()
  await expect(page.locator('.problem-meta').getByRole('list', { name: 'タグ' }).getByRole('link')).toHaveText(['DP', 'グラフ'])
  await page.screenshot({ path: testInfo.outputPath('problem-tags-on-390.png') })
})

test('contest problems never show tags', async ({ page }) => {
  await page.goto(`/contests/88888888-8888-4888-8888-888888888888/problems/${problemId}`)
  await expect(page.getByRole('heading', { name: 'A + B', level: 1 })).toBeVisible()
  await expect(page.getByRole('list', { name: 'タグ' })).toHaveCount(0)
  await expect(page.getByRole('switch', { name: 'タグを表示' })).toHaveCount(0)
})

test('post tags link to the posts that carry them', async ({ page }) => {
  await page.goto(`/blog/${postId}`)
  await page.getByRole('list', { name: 'タグ' }).getByRole('link', { name: 'Rust', exact: true }).click()
  await expect(page).toHaveURL('/blog?tag=Rust')
  await expect(page).toHaveTitle('タグ「Rust」の記事 | ShareOJ')
  const row = page.getByRole('row').filter({ hasText: '公開記事' })
  await expect(row.getByRole('list', { name: 'タグ' }).getByRole('link')).toHaveText(['DP', 'Rust'])
  await page.goto('/blog?tag=Go')
  await expect(page.getByText('「Go」のタグが付いた記事はまだありません。')).toBeVisible()
})

test('the tag filter normalizes width and preserves case', { tag: '@ADR-0057' }, async ({ page }, testInfo) => {
  // The filtered list answers late, so the old page is still shown when the URL changes.
  await page.route(url => url.pathname === '/api/problems' && url.searchParams.get('tag') === 'DP', async route => {
    await new Promise(resolve => setTimeout(resolve, 50))
    await route.continue()
  })
  await page.goto('/problems')
  const loaded = tagsLoaded(page)
  await showProblemTags(page)
  await openConditions(page)
  await loaded
  await expect(page.locator('#problem-tag-filter-options option')).toHaveCount(3)
  const search = page.getByRole('combobox', { name: 'タグで絞り込む' })
  await search.fill('ＤＰ')
  await page.getByRole('button', { name: '絞り込む', exact: true }).click()
  await expect(page).toHaveURL('/problems?tag=DP')
  // The h1 reads 問題 on both pages; only the filtered page's form offers to clear the tag.
  await expect(page.getByRole('link', { name: '絞り込みを解除' })).toBeVisible()
  await page.emulateMedia({ colorScheme: 'dark' })
  await page.getByRole('search').screenshot({ path: testInfo.outputPath('tag-filter-dark.png') })
  await page.emulateMedia({ colorScheme: 'light' })
  await search.fill('ｄｐ')
  await search.press('Enter')
  await expect(page).toHaveURL('/problems?tag=dp')
  await expect(page).toHaveTitle('タグ「dp」の問題 | ShareOJ')
  // Emptying the box and pressing Enter clears the filter too.
  await search.fill('')
  await search.press('Enter')
  await expect(page).toHaveURL('/problems')
  expect((await page.goto('/problems?tag=a,b'))?.status()).toBe(404)
})

test('viewers who hide problem tags get no problem tag search', { tag: '@ADR-0026' }, async ({ page }) => {
  await page.goto('/problems')
  await expect(page.getByRole('table').getByRole('link', { name: 'A + B', exact: true })).toBeVisible()
  await openConditions(page)
  await expect(page.getByRole('combobox', { name: '並び順' })).toBeVisible()
  await expect(page.getByRole('search')).toHaveCount(0)
  // A link to a filtered list still shows the tag and a way to clear it.
  await page.goto('/problems?tag=DP')
  await openConditions(page)
  await expect(page.getByRole('combobox', { name: 'タグで絞り込む' })).toHaveValue('DP')
  await page.getByRole('link', { name: '絞り込みを解除' }).click()
  await expect(page).toHaveURL('/problems')
  await expect(page.getByRole('search')).toHaveCount(0)
  // Post tags are not spoilers, so the post list keeps its search.
  await page.goto('/blog')
  await expect(page.getByRole('search', { name: '記事をタグで絞り込む' })).toBeVisible()
})

test('post editor suggests the tags in use without changing letter case', { tag: '@ADR-0057' }, async ({ page }, testInfo) => {
  const saved: { tags?: string[] }[] = []
  await page.route('**/api/my/posts/*', route => {
    const request = route.request()
    if (request.method() !== 'PUT') return route.fulfill({ status: 404, json: {} })
    const body = request.postDataJSON()
    saved.push(body)
    return route.fulfill({ json: {
      id: new URL(request.url()).pathname.split('/').pop(), title: body.title, markdown: body.markdown, version: saved.length,
      publishedVersion: 0, publishedAt: null, updatedAt: '2026-10-11T00:00:00Z', isOperator: false, problems: [], tags: body.tags,
    } })
  })
  const loaded = tagsLoaded(page)
  await page.goto('/blog/new')
  await loaded
  const input = page.getByRole('combobox', { name: /^タグ/ })
  const options = page.getByRole('listbox', { name: 'タグの候補' }).getByRole('option')
  const chips = page.getByRole('list', { name: 'タグ' }).getByRole('listitem')

  // A different case is suggested, but Enter keeps the typed spelling.
  await input.fill('dp')
  await expect(options).toHaveText([/^DP/, /^dp新しいタグ$/])
  await expect(options.first()).toHaveAttribute('aria-selected', 'false')
  await input.press('Enter')
  await expect(chips).toHaveText(['dp'])
  await input.fill('ＤＰ')
  await expect(options).toHaveText([/^DP/])
  await expect(options.first()).toHaveAttribute('aria-selected', 'true')
  await input.press('Enter')
  await expect(chips).toHaveText(['dp', 'DP'])
  await input.fill('ｄｐ')
  await expect(options).toHaveCount(0)
  await input.press('Enter')
  await expect(page.getByRole('alert')).toHaveText('「dp」はすでに追加されています。')

  // Half-width kana find a similar tag; creating a new spelling is the last choice.
  await input.fill('ｾｸﾞﾒﾝﾄ')
  await expect(options).toHaveText([/^セグメント木問題 2$/, /^セグメント新しいタグ$/])
  await expect(options.first()).toHaveAttribute('aria-selected', 'false')
  await input.press('ArrowDown')
  await expect(options.first()).toHaveAttribute('aria-selected', 'true')
  await input.press('Enter')
  await expect(chips).toHaveText(['dp', 'DP', 'セグメント木'])

  // Commas separate pasted tags; the text after the last comma stays in the field.
  await input.fill('rust, 新しい　 タグ,グ')
  await expect(chips).toHaveText(['dp', 'DP', 'セグメント木', 'rust', '新しい タグ'])
  await expect(input).toHaveValue('グ')
  await input.fill('')
  await page.getByRole('list', { name: 'タグ' }).getByRole('button', { name: '新しい タグを外す' }).click()

  // A post or problem has five tags at most.
  await input.fill('x,y,')
  await expect(chips).toHaveText(['dp', 'DP', 'セグメント木', 'rust', 'x'])
  await expect(page.getByRole('alert')).toHaveText('タグは5個までです。')
  await page.screenshot({ path: testInfo.outputPath('post-editor-five-tags.png') })
  await page.getByRole('list', { name: 'タグ' }).getByRole('button', { name: 'xを外す', exact: true }).click()

  await page.getByLabel('タイトル', { exact: true }).fill('タグ付きの記事')
  await page.getByRole('button', { name: '保存', exact: true }).click()
  await expect(page.getByRole('status')).toHaveText('保存済み')
  expect(saved.at(-1)?.tags).toEqual(['dp', 'DP', 'セグメント木', 'rust'])
})

test('an exact tag spelling takes priority over a more popular variant', { tag: '@ADR-0057' }, async ({ page }) => {
  await page.route('**/api/tags', route => route.fulfill({ json: { items: [
    { name: 'DP', problemCount: 10, postCount: 0 },
    { name: 'dp', problemCount: 1, postCount: 0 },
  ] } }))
  const loaded = tagsLoaded(page)
  await page.goto('/blog/new')
  await loaded
  const input = page.getByRole('combobox', { name: /^タグ/ })
  await input.fill('dp')
  const options = page.getByRole('listbox', { name: 'タグの候補' }).getByRole('option')
  await expect(options).toHaveText([/^dp問題 1$/, /^DP問題 10$/])
  await input.press('Enter')
  await expect(page.getByRole('list', { name: 'タグ' }).getByRole('listitem')).toHaveText(['dp'])
  await input.fill('dp')
  await expect(options).toHaveText([/^DP問題 10$/])
  await input.press('Enter')
  await expect(page.getByRole('alert')).toHaveText('「dp」はすでに追加されています。')
  await options.first().click()
  await expect(page.getByRole('list', { name: 'タグ' }).getByRole('listitem')).toHaveText(['dp', 'DP'])
})

test('problem editor saves tags from problem management', { tag: '@ADR-0057' }, async ({ page }) => {
  await page.goto('/problems/new')
  await expect(page.locator('#problem-title')).toBeEnabled()
  // The statement view leaves the room to the title, limits and source.
  await expect(page.getByRole('combobox', { name: /^タグ/ })).toHaveCount(0)
  const loaded = tagsLoaded(page)
  await page.getByRole('button', { name: '問題管理', exact: true }).click()
  await loaded
  const input = page.getByRole('region', { name: 'タグ' }).getByRole('combobox', { name: /^タグ/ })
  const saved = page.waitForRequest(request => request.method() === 'PUT' && request.url().includes('/api/my/problems/'))
  await input.fill('ぐらふ')
  await page.getByRole('listbox', { name: 'タグの候補' }).getByRole('option', { name: /^グラフ/ }).click()
  await input.fill('DP,dp')
  await input.blur()
  await expect(page.getByRole('list', { name: 'タグ' }).getByRole('listitem')).toHaveText(['グラフ', 'DP', 'dp'])
  await page.getByRole('button', { name: '保存', exact: true }).click()
  expect((await saved).postDataJSON().draft.tags).toEqual(['グラフ', 'DP', 'dp'])
})

test('wide post editors put the tags beside the title', async ({ page }, testInfo) => {
  const top = async (selector: string) => (await page.locator(selector).boundingBox())!.y
  const height = async (selector: string) => (await page.locator(selector).boundingBox())!.height
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/blog/new')
  await expect(page.locator('#post-title')).toBeEnabled()
  expect(Math.abs(await top('.tag-box') - await top('#post-title'))).toBeLessThan(2)
  expect(Math.abs(await height('.tag-box') - await height('#post-title'))).toBeLessThan(2)
  await page.screenshot({ path: testInfo.outputPath('blog-1440.png') })
  // Narrower screens give the tags a row of their own instead of squeezing the title.
  await page.setViewportSize({ width: 800, height: 768 })
  expect(await top('.tag-box')).toBeGreaterThan(await top('#post-title') + 20)
})
