import type { Locator, Page } from '@playwright/test'
import { expect, test } from './fixtures/account'
import { judgeCodeRuntimes, preferredRuntime, runtimeGroups, savedJudgeCodeRuntimes, usableRuntimes } from '../app/utils/judge-catalog'

// Opens new checker and aggregator code and checks the runtime each starts in, the runtimes offered and the protocol.
async function expectNewCode(page: Page, runtime: string, options: string[], protocol: string) {
  await page.getByRole('group', { name: '生成・検証・判定の種類' }).getByRole('button', { name: '判定方法', exact: true }).click()
  await page.getByRole('combobox', { name: '判定方法', exact: true }).selectOption('special')
  await expect(page.getByLabel('検証コードの言語')).toHaveValue(runtime)
  await expect(page.getByLabel('検証コードの言語').locator('option')).toHaveText(options)
  await expect(page.getByLabel('判定コードの形式')).toHaveValue(protocol)
  await page.getByRole('button', { name: '採点', exact: true }).click()
  await page.getByRole('group', { name: '採点方式' }).getByRole('radio', { name: '部分点採点' }).check()
  await page.getByRole('switch', { name: '集計コードで採点する' }).check()
  await expect(page.getByLabel('集計コードの言語')).toHaveValue(runtime)
  await expect(page.getByLabel('集計コードの言語').locator('option')).toHaveText(options)
}

// Every screen that picks a judge runtime offers none while the judge cannot take work, and new judge code starts in
// C++23 (GCC) when it is offered. The catalog arrives after hydration, so each test waits until it shows.
const unavailable = [
  // The server lists no runtime in maintenance; listing some shows that the screens follow the flag themselves.
  { state: 'is in maintenance', status: 200, json: { items: [{ id: 'cpp23-gcc', label: 'C++23' }, { id: 'python314', label: 'Python' }], maintenance: true },
    banner: 'ジャッジ機能のメンテナンスを行っています。この期間中は提出等ができません。' },
  { state: 'cannot be reached', status: 502, json: {}, banner: 'ジャッジ機能の状態を確認できません。現在、提出等を利用できません。' },
]

for (const { state, status, json, banner } of unavailable) {
  test(`while the judge ${state}, the editors offer no runtime and new code names C++23 (GCC) as unavailable`, async ({ page }) => {
    await page.route('**/api/runtimes', route => route.fulfill({ status, json }))
    await Promise.all([page.waitForResponse('**/api/runtimes'), page.goto('/problems/new?fresh=1')])
    await expect(page.locator('.judge-banner')).toHaveText(banner)
    await page.getByRole('button', { name: '生成・検証・判定', exact: true }).click()
    await expect(page.locator('.generator-options select option')).toHaveText(['cpp23-gcc（現在利用できません）'])
    await expect(page.getByRole('button', { name: '生成する', exact: true })).toBeDisabled()
    await expectNewCode(page, 'cpp23-gcc', ['cpp23-gcc（現在利用できません）'], 'testlib')
  })

  test(`while the judge ${state}, the submission form offers no runtime`, async ({ page }) => {
    await page.route('**/api/runtimes', route => route.fulfill({ status, json }))
    await Promise.all([page.waitForResponse('**/api/runtimes'), page.goto('/problems/11111111-1111-4111-8111-111111111111')])
    await expect(page.locator('.judge-banner')).toHaveText(banner)
    await page.getByLabel('ソースコード', { exact: true }).fill('int main(){}')
    await expect(page.getByRole('combobox', { name: '言語' }).locator('option')).toHaveText(['-- 未選択 --'])
    await expect(page.getByText('現在、提出受付を停止しています。', { exact: true })).toBeVisible()
    await expect(page.getByRole('button', { name: '提出する', exact: true })).toBeDisabled()
  })
}

for (const { items, preferred, protocol, generator } of [
  { items: [{ id: 'python314', label: 'Python' }, { id: 'cpp23-gcc', label: 'C++23' }], preferred: 'cpp23-gcc', protocol: 'testlib', generator: ['Python', 'C++23'] },
  // New generator code is in C++23 (GCC), which this judge does not offer.
  { items: [{ id: 'cpp17', label: 'C++17' }, { id: 'python314', label: 'Python' }], preferred: 'cpp17', protocol: 'legacy', generator: ['cpp23-gcc（現在利用できません）', 'C++17', 'Python'] },
]) {
  test(`new checker and aggregator code start in ${preferred} when the judge offers ${items.map(item => item.id).join(', ')}`, async ({ page }) => {
    const labels = items.map(item => item.label)
    await page.route('**/api/runtimes', route => route.fulfill({ json: { items } }))
    await Promise.all([page.waitForResponse('**/api/runtimes'), page.goto('/problems/new?fresh=1')])
    await page.getByRole('button', { name: '生成・検証・判定', exact: true }).click()
    // These labels differ from the server-rendered catalog, so they show that the offered runtimes arrived.
    await expect(page.locator('.generator-options select option')).toHaveText(generator)
    await expect(page.getByRole('button', { name: '生成する', exact: true })).toBeEnabled()
    await expectNewCode(page, preferred, labels, protocol)
  })
}

test('no runtime is usable while the judge is in maintenance or its catalog could not be fetched', () => {
  const items = [{ id: 'cpp17', label: 'C++17' }, { id: 'python314', label: 'Python' }]
  expect(usableRuntimes({ items, maintenance: false }, undefined)).toBe(items)
  expect(usableRuntimes({ items }, null)).toBe(items)
  expect(usableRuntimes({ items, maintenance: true }, undefined)).toEqual([])
  expect(usableRuntimes({ items, maintenance: false }, new Error('502'))).toEqual([])
  for (const catalog of [undefined, null, {}]) expect(usableRuntimes(catalog, undefined)).toEqual([])
})

test('new judge code prefers C++23 (GCC), then the first runtime, and names C++23 (GCC) when none is offered', () => {
  expect(preferredRuntime([{ id: 'python314' }, { id: 'cpp23-gcc' }])).toBe('cpp23-gcc')
  expect(preferredRuntime([{ id: 'cpp17' }, { id: 'python314' }])).toBe('cpp17')
  expect(preferredRuntime([])).toBe('cpp23-gcc')
  expect(preferredRuntime([{ id: '' }, { id: 'cpp17' }])).toBe('')
})

// The saved runtime stays selected and is named as unavailable, as in the checker and aggregator selects.
test('the generator keeps a saved runtime the judge no longer offers and names it as unavailable', async ({ page }) => {
  const offered = [{ id: 'cpp23-gcc', label: 'C++23' }, { id: 'python314', label: 'Python' }]
  await page.route('**/api/runtimes', route => route.fulfill({ json: { items: offered } }))
  await Promise.all([page.waitForResponse('**/api/runtimes'), page.goto('/problems/new?fresh=1')])
  await page.locator('#problem-title').fill('生成の言語')
  await page.getByRole('button', { name: '生成・検証・判定', exact: true }).click()
  const language = page.locator('.generator-options select')
  await expect(language.locator('option')).toHaveText(['C++23', 'Python'])
  await language.selectOption('python314')
  await page.getByLabel('入力生成のコード', { exact: true }).fill('print(1)')
  await page.getByRole('button', { name: '保存', exact: true }).click()
  await expect(page.locator('[data-save-state]')).toHaveAttribute('data-save-state', 'saved')
  await page.route('**/api/runtimes', route => route.fulfill({ json: { items: offered.slice(0, 1) } }))
  await Promise.all([page.waitForResponse('**/api/runtimes'), page.reload()])
  await page.getByRole('button', { name: '生成・検証・判定', exact: true }).click()
  // The server-rendered catalog still offers Python; the options show that the narrowed one arrived.
  await expect(language.locator('option')).toHaveText(['python314（現在利用できません）', 'C++23'])
  await expect(language).toHaveValue('python314')
  await page.getByRole('button', { name: '生成する', exact: true }).click()
  await expect(page.locator('.generator [role=alert]')).toHaveText('利用できる言語を選択してください。')
  // Each mode keeps its own runtime; validation was left in C++23, which is still offered.
  await page.getByRole('button', { name: '入力検証', exact: true }).click()
  await expect(language.locator('option')).toHaveText(['C++23'])
  await page.getByRole('button', { name: '入力生成', exact: true }).click()
  await language.selectOption('cpp23-gcc')
  await expect(language.locator('option')).toHaveText(['C++23'])
})

// Text only prints its source: a checker would accept every output and a generator would only repeat itself.
test('Text is offered for submissions but not for checker, aggregator or generator code', async ({ page }) => {
  const items = [{ id: 'cpp23-gcc', label: 'C++23' }, { id: 'python314', label: 'Python' }, { id: 'text', label: 'Text (cat 9.4)' }]
  await page.route('**/api/runtimes', route => route.fulfill({ json: { items } }))
  await Promise.all([page.waitForResponse('**/api/runtimes'), page.goto('/problems/11111111-1111-4111-8111-111111111111')])
  await page.getByLabel('ソースコード', { exact: true }).fill('3')
  await expect(page.getByRole('combobox', { name: '言語' }).locator('option')).toHaveText(['-- 未選択 --', 'C++23', 'Python', 'Text (cat 9.4)'])
  await Promise.all([page.waitForResponse('**/api/runtimes'), page.goto('/problems/new?fresh=1')])
  await page.getByRole('button', { name: '生成・検証・判定', exact: true }).click()
  await expect(page.locator('.generator-options select option')).toHaveText(['C++23', 'Python'])
  await expectNewCode(page, 'cpp23-gcc', ['C++23', 'Python'], 'testlib')
})

test('judge code runtimes drop Text and keep the order', () => {
  const items = [{ id: 'text' }, { id: 'cpp17' }, { id: 'python314' }]
  expect(judgeCodeRuntimes(items)).toEqual([{ id: 'cpp17' }, { id: 'python314' }])
  expect(preferredRuntime(judgeCodeRuntimes([{ id: 'text' }]))).toBe('cpp23-gcc')
})

test('runtimes fall under their language in the order of the languages, and the rest follow under no heading', () => {
  const [gcc, node, clang, deno, old] = [{ id: 'cpp23-gcc' }, { id: 'javascript-node24' }, { id: 'cpp23-clang' }, { id: 'javascript-deno29' }, { id: 'cpp17' }]
  const languages = [
    { label: 'Rust', runtimes: [{ id: 'rust2024' }] },
    { label: 'JavaScript', runtimes: [{ id: 'javascript-node24' }, { id: 'javascript-deno29' }] },
    // cpp23-clang is listed first, but the runtimes on offer keep their own order.
    { label: 'C++', runtimes: [{ id: 'cpp23-clang' }, { id: 'cpp23-gcc' }] },
  ]
  expect(runtimeGroups([gcc, node, clang, deno, old], languages)).toEqual([
    { label: 'JavaScript', runtimes: [node, deno] },
    { label: 'C++', runtimes: [gcc, clang] },
    { label: '', runtimes: [old] },
  ])
  // An older API's catalogue lists no languages.
  expect(runtimeGroups([gcc, node], undefined)).toEqual([{ label: '', runtimes: [gcc, node] }])
  expect(runtimeGroups([], languages)).toEqual([])
})

// Each heading of a language select with the runtimes under it.
function groupsOf(select: Locator) {
  return select.locator('optgroup').evaluateAll(groups => groups.map(group => [(group as HTMLOptGroupElement).label, ...[...group.querySelectorAll('option')].map(option => option.textContent)]))
}
const fixtureGroups = [['C++', 'C++23 (GCC)', 'C++17 (GCC)'], ['Kizu', 'Kizu 0.35.0'], ['Python', 'Python 3.14']]

for (const { name, path } of [
  { name: 'submission form', path: '/problems/11111111-1111-4111-8111-111111111111' },
  { name: 'code runner', path: '/run' },
]) {
  test(`the ${name} lists each runtime under its language`, async ({ page }) => {
    await page.goto(path)
    const select = page.getByRole('combobox', { name: '言語', exact: true })
    await expect(select.locator('optgroup')).toHaveCount(fixtureGroups.length)
    expect(await groupsOf(select)).toEqual(fixtureGroups)
    // Runtimes no language lists stay pickable below the groups.
    await expect(select.locator(':scope > option')).toHaveText(['-- 未選択 --', 'Whitespace (whitespacers 1.3)', 'Text (cat 9.4)'])
    await select.selectOption('python314')
    await expect(select).toHaveValue('python314')
  })
}

test('the problem editor lists each judge code runtime under its language', async ({ page }) => {
  await page.goto('/problems/new?fresh=1')
  await page.getByRole('button', { name: '生成・検証・判定', exact: true }).click()
  const generator = page.locator('.generator-options select')
  await page.getByRole('group', { name: '生成・検証・判定の種類' }).getByRole('button', { name: '判定方法', exact: true }).click()
  await page.getByRole('combobox', { name: '判定方法', exact: true }).selectOption('special')
  const checker = page.getByLabel('検証コードの言語')
  await page.getByRole('button', { name: '採点', exact: true }).click()
  await page.getByRole('group', { name: '採点方式' }).getByRole('radio', { name: '部分点採点' }).check()
  await page.getByRole('switch', { name: '集計コードで採点する' }).check()
  const aggregator = page.getByLabel('集計コードの言語')
  for (const select of [generator, checker, aggregator]) {
    await expect(select.locator('optgroup')).toHaveCount(fixtureGroups.length)
    expect(await groupsOf(select)).toEqual(fixtureGroups)
    // Text cannot be judge code; Whitespace has no language in this catalogue.
    await expect(select.locator(':scope > option')).toHaveText(['Whitespace (whitespacers 1.3)'])
    await expect(select).toHaveValue('cpp23-gcc')
  }
})

test('Kizu 0.25.0 は保存済みのコードでだけ選択を維持する', { tag: '@ADR-0055' }, () => {
  const current = { id: 'kizu035' }
  const old = { id: 'kizu025' }
  const catalog = { items: [current], compatibility: [old] }
  expect(usableRuntimes(catalog, null)).toEqual([current])
  expect(savedJudgeCodeRuntimes(catalog, null)).toEqual([current])
  expect(savedJudgeCodeRuntimes(catalog, null, 'kizu035')).toEqual([current])
  expect(savedJudgeCodeRuntimes(catalog, null, 'kizu025')).toEqual([current, old])
  expect(savedJudgeCodeRuntimes(catalog, new Error('502'), 'kizu025')).toEqual([])
  expect(savedJudgeCodeRuntimes({ ...catalog, maintenance: true }, null, 'kizu025')).toEqual([])
})
