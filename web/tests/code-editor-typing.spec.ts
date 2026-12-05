import type { Locator, Page } from '@playwright/test'
import { expect, test } from './fixtures/account'

const problem = '/problems/11111111-1111-4111-8111-111111111111'
const runtimes = ['python314', 'ruby40', 'c23-gcc', 'java25', 'csharp14']

async function openEditor(page: Page, runtime: string) {
  await page.route('**/api/runtimes', route => route.fulfill({ json: { items: runtimes.map(id => ({ id, label: id })) } }))
  await page.goto(problem)
  await page.getByLabel('言語', { exact: true }).selectOption(runtime)
  return page.getByLabel('ソースコード', { exact: true })
}
const lines = (editor: Locator) => editor.locator('.cm-line').allTextContents()

// Issue #39: Python indented the line that Enter moved down into the block above.
test('Enter at the start of a line moves the line down as it is', async ({ page }) => {
  const editor = await openEditor(page, 'python314')
  await editor.fill('ans = 0\nfor i in range(100):\n    ans += i\nprint(ans)')
  await editor.press('Control+End')
  await editor.press('Home')
  await editor.press('Enter')
  expect(await lines(editor)).toEqual(['ans = 0', 'for i in range(100):', '    ans += i', '', 'print(ans)'])
  await page.keyboard.type('#')
  expect((await lines(editor)).at(-1)).toBe('#print(ans)')
  // Enter elsewhere still indents the new line.
  await editor.press('ArrowUp')
  await editor.press('ArrowUp')
  await editor.press('End')
  await editor.press('Enter')
  expect(await lines(editor)).toEqual(['ans = 0', 'for i in range(100):', '    ans += i', '    ', '', '#print(ans)'])
})

// Issue #39: Enter on a blank line after a block indented the new line into the block.
test('Python Enter on a blank line keeps the indentation left of the cursor', async ({ page }) => {
  const editor = await openEditor(page, 'python314')
  await editor.fill('ans = 0\nfor i in range(100):\n    ans += i\n')
  await editor.press('Control+End')
  await editor.press('Enter')
  expect(await lines(editor)).toEqual(['ans = 0', 'for i in range(100):', '    ans += i', '', ''])
  // Inside the block, Enter keeps the block's indentation until it is deleted.
  await editor.fill('for i in range(100):\n    ans += i')
  await editor.press('Control+End')
  await editor.press('Enter')
  await editor.press('Enter')
  expect(await lines(editor)).toEqual(['for i in range(100):', '    ans += i', '', '    '])
  await editor.press('Backspace')
  await editor.press('Enter')
  await page.keyboard.type('#')
  expect(await lines(editor)).toEqual(['for i in range(100):', '    ans += i', '', '', '#'])
})

// Issue #39: completion offered only keywords and built-ins, so Enter after `ans += i` gave `ans += id`.
test('Python completion offers names in the code, and Enter after a whole name starts a new line', async ({ page }) => {
  const editor = await openEditor(page, 'python314')
  await editor.fill('n = int(input())\nans = 0\nfor i in range(n):\n    ans += ')
  await editor.press('Control+End')
  await page.keyboard.type('i')
  await expect(page.getByRole('option', { name: 'i', exact: true })).toHaveAttribute('aria-selected', 'true')
  await editor.press('Enter')
  expect((await lines(editor)).slice(-2)).toEqual(['    ans += i', '    '])
})

for (const runtime of runtimes) {
  test(`${runtime} completion offers a name in the code and Enter accepts it`, async ({ page }) => {
    const editor = await openEditor(page, runtime)
    await editor.fill('total = 0\nprint(')
    await editor.press('Control+End')
    await page.keyboard.type('tot')
    await expect(page.getByRole('option', { name: 'total', exact: true })).toHaveAttribute('aria-selected', 'true')
    // The editor ignores Enter for 75 ms after the list opens.
    await page.waitForTimeout(100)
    await editor.press('Enter')
    expect(await lines(editor)).toEqual(['total = 0', 'print(total'])
  })
}
