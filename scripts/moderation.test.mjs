import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { mkdtemp, rm, writeFile } from 'node:fs/promises'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { after, before, test } from 'node:test'
import { accessToken, moderate } from './moderation.mjs'

// Made-up token: the script must send it and print it nowhere.
const token = 'test-only-token'
const target = { owner: 'u1', handle: 'mallory', deleted: false, operator: false, createdAt: '2026-11-29T03:34:56Z', problems: 2, posts: 1, contests: 1, submissions: 3, suspension: 0 }
const outcome = { number: 7, owner: 'u1', handle: 'mallory', already: false, problems: 2, posts: 1, contests: 1 }

let server, base, directory
const requests = []
let reply = () => ({ status: 200, body: {} })

before(async () => {
  directory = await mkdtemp(join(tmpdir(), 'moderation-test-'))
  server = createServer((req, res) => {
    let body = ''
    req.on('data', chunk => body += chunk)
    req.on('end', () => {
      requests.push({ method: req.method, url: req.url, authorization: req.headers.authorization, body })
      const { status, body: out } = reply(req)
      res.writeHead(status, { 'Content-Type': 'application/json' }).end(JSON.stringify(out))
    })
  })
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve))
  base = `http://127.0.0.1:${server.address().port}`
})
after(async () => {
  server.close()
  await rm(directory, { recursive: true, force: true })
})

function run(args, env = {}, io = {}) {
  requests.length = 0
  const lines = []
  const log = { log: line => lines.push(String(line)), error: line => lines.push(String(line)) }
  const environment = { SHAREOJ_API_URL: base, SHAREOJ_ACCESS_TOKEN: token, ...env }
  return moderate(environment, args, fetch, { log, ...io }).then(code => ({ code, lines }))
}

test('show looks at the target', async () => {
  reply = () => ({ status: 200, body: { target } })
  const { code, lines } = await run(['show', 'https://share-oj.net/users/mallory?x=1'])
  assert.equal(code, 0)
  assert.deepEqual(requests.map(r => [r.method, r.url, r.authorization]), [['GET', `/my/moderation/targets?target=${encodeURIComponent('https://share-oj.net/users/mallory?x=1')}`, `Bearer ${token}`]])
  assert.deepEqual(lines, ['mallory', '登録: 2026-11-29T03:34:56Z', '公開中: 問題 2、記事 1、コンテスト 1', '提出: 3'])
})

test('ban shows the target, waits for y, then suspends', async () => {
  reply = req => req.method === 'GET' ? { status: 200, body: { target } } : { status: 200, body: { suspension: outcome } }
  const asked = []
  const { code, lines } = await run(['ban', 'mallory'], {}, { confirm: async question => (asked.push(question), 'y') })
  assert.equal(code, 0)
  assert.equal(asked.length, 1)
  assert.deepEqual(requests.map(r => [r.method, r.url, r.authorization]), [
    ['GET', '/my/moderation/targets?target=mallory', `Bearer ${token}`],
    ['POST', '/my/moderation/suspensions', `Bearer ${token}`]])
  assert.deepEqual(JSON.parse(requests[1].body), { target: 'mallory' })
  assert.match(lines.at(-1), /^#7 mallory を停止しました。問題 2、記事 1、コンテスト 1 /)
})

test('ban without y suspends nothing', async () => {
  reply = () => ({ status: 200, body: { target } })
  const { code, lines } = await run(['ban', 'mallory'], {}, { confirm: async () => 'n' })
  assert.equal(code, 0)
  assert.deepEqual(requests.map(r => r.method), ['GET'])
  assert.equal(lines.at(-1), 'やめました。')
})

test('ban --yes does not ask', async () => {
  reply = req => req.method === 'GET' ? { status: 200, body: { target } } : { status: 200, body: { suspension: outcome } }
  const { code } = await run(['ban', 'mallory', '--yes'], {}, { confirm: async () => assert.fail('asked') })
  assert.equal(code, 0)
  assert.deepEqual(requests.map(r => r.method), ['GET', 'POST'])
})

test('ban refuses an operator', async () => {
  reply = () => ({ status: 200, body: { target: { ...target, operator: true } } })
  assert.equal((await run(['ban', 'op', '--yes'])).code, 1)
  assert.deepEqual(requests.map(r => r.method), ['GET'])
})

test('ban on an account already suspended takes down what it published since, without asking', async () => {
  const suspended = { ...target, problems: 1, posts: 0, contests: 0, suspension: 7 }
  for (const [taken, want] of [
    [{ problems: 1, posts: 0, contests: 0 }, 'mallory はすでに停止しています（#7）。追加で問題 1、記事 0、コンテスト 0 を非公開にしました。取り消すには unban 7'],
    [{ problems: 0, posts: 0, contests: 0 }, 'mallory はすでに停止しています（#7）。取り消すには unban 7'],
  ]) {
    reply = req => req.method === 'GET' ? { status: 200, body: { target: suspended } } : { status: 200, body: { suspension: { ...outcome, already: true, ...taken } } }
    const { code, lines } = await run(['ban', 'mallory'], {}, { confirm: async () => assert.fail('asked') })
    assert.equal(code, 0)
    assert.deepEqual(requests.map(r => [r.method, r.url]), [['GET', '/my/moderation/targets?target=mallory'], ['POST', '/my/moderation/suspensions']])
    assert.deepEqual(JSON.parse(requests[1].body), { target: 'mallory' })
    assert.equal(lines.at(-1), want)
  }
})

test('unban lifts the suspension', async () => {
  reply = () => ({ status: 200, body: { suspension: outcome } })
  const { code, lines } = await run(['unban', '7'])
  assert.equal(code, 0)
  assert.deepEqual(requests.map(r => [r.method, r.url, r.authorization]), [['DELETE', '/my/moderation/suspensions/7', `Bearer ${token}`]])
  assert.match(lines.at(-1), /^#7 mallory の停止を取り消しました。コンテスト 1 を戻しました。/)
})

test('list prints the suspensions in force', async () => {
  reply = () => ({ status: 200, body: { suspensions: [outcome, { ...outcome, number: 6, handle: '' }] } })
  const { code, lines } = await run(['list'])
  assert.equal(code, 0)
  assert.deepEqual(requests.map(r => [r.method, r.url, r.authorization]), [['GET', '/my/moderation/suspensions', `Bearer ${token}`]])
  assert.deepEqual(lines, ['#7 mallory', '#6 退会したユーザー'])
})

test('an API refusal exits 1 with its code and no token', async () => {
  reply = () => ({ status: 404, body: { error: 'target_not_found' } })
  const { code, lines } = await run(['show', 'nobody'])
  assert.equal(code, 1)
  assert.deepEqual(lines, ['失敗しました: target_not_found（404）'])
  assert.ok(!lines.join('\n').includes(token))
})

test('wrong usage sends nothing', async () => {
  for (const args of [[], ['show'], ['unban', 'x'], ['unban', '0'], ['list', 'extra'], ['show', 'a', '--yes'], ['nuke', 'a']]) {
    const { code } = await run(args)
    assert.equal(code, 2, args.join(' '))
    assert.equal(requests.length, 0)
  }
})

// The saved session: the file the authoring CLI writes, named after the SHA-256 of the API address.
const saved = (address, expiresAt) => writeFile(join(directory, `${createHash('sha256').update(address).digest('hex')}.json`),
  JSON.stringify({ access_token: 'saved-token', refresh_token: 'refresh-token', expires_at: expiresAt }))

test('reads the saved token, and ignores one that expires within 60 seconds', async () => {
  const env = { SHAREOJ_ACCESS_TOKEN: '', SHAREOJ_CONFIG_DIR: directory }
  const now = 1_800_000_000_000
  await saved(base, now / 1000 + 120)
  assert.equal(await accessToken({ ...env, SHAREOJ_API_URL: base }, base, now), 'saved-token')
  // A trailing slash on the address names the same file, as in the CLI.
  reply = () => ({ status: 200, body: { suspensions: [] } })
  assert.equal((await run(['list'], { ...env, SHAREOJ_API_URL: base + '/' })).code, 0)
  assert.equal(requests[0].authorization, 'Bearer saved-token')
  await saved(base, now / 1000 + 30)
  assert.equal(await accessToken(env, base, now), '')
  await saved(base, now / 1000 - 1000)
  assert.equal(await accessToken(env, base, now), '')
})

test('without a token asks to log in and sends nothing', async () => {
  const empty = await mkdtemp(join(tmpdir(), 'moderation-test-'))
  try {
    const { code, lines } = await run(['list'], { SHAREOJ_ACCESS_TOKEN: '', SHAREOJ_CONFIG_DIR: empty })
    assert.equal(code, 1)
    assert.deepEqual(lines, ['shareoj login を実行してください。'])
    assert.equal(requests.length, 0)
  }
  finally {
    await rm(empty, { recursive: true, force: true })
  }
})

test('finds the CLI directory the way Go does', async () => {
  const file = (dir, address) => join(dir, 'shareoj', `${createHash('sha256').update(address).digest('hex')}.json`)
  const home = await mkdtemp(join(tmpdir(), 'moderation-test-'))
  try {
    const { mkdir } = await import('node:fs/promises')
    await mkdir(join(home, '.config', 'shareoj'), { recursive: true })
    await writeFile(file(join(home, '.config'), base), JSON.stringify({ access_token: 'xdg-token', expires_at: 4_000_000_000 }))
    const env = { HOME: home }
    assert.equal(await accessToken(env, base, 0, 'linux'), 'xdg-token')
    await mkdir(join(home, 'elsewhere', 'shareoj'), { recursive: true })
    await writeFile(file(join(home, 'elsewhere'), base), JSON.stringify({ access_token: 'xdg-set', expires_at: 4_000_000_000 }))
    assert.equal(await accessToken({ ...env, XDG_CONFIG_HOME: join(home, 'elsewhere') }, base, 0, 'linux'), 'xdg-set')
    await mkdir(join(home, 'Library', 'Application Support', 'shareoj'), { recursive: true })
    await writeFile(file(join(home, 'Library', 'Application Support'), base), JSON.stringify({ access_token: 'mac-token', expires_at: 4_000_000_000 }))
    assert.equal(await accessToken(env, base, 0, 'darwin'), 'mac-token')
  }
  finally {
    await rm(home, { recursive: true, force: true })
  }
})
