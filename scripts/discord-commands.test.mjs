import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { fileURLToPath } from 'node:url'
import { test } from 'node:test'
import { registerCommands } from './discord-commands.mjs'

// Made-up values: the script must send them as given and print the token nowhere.
const env = { DISCORD_APPLICATION_ID: '333333333333333333', DISCORD_GUILD_ID: '111111111111111111', DISCORD_BOT_TOKEN: 'test-only-token' }

function output() {
  const lines = []
  return { lines, log: { log: line => lines.push(String(line)), error: line => lines.push(String(line)) } }
}

test('puts the commands in the server', async () => {
  const calls = []
  const fetch = async (url, init) => {
    calls.push({ url, init })
    return Response.json(JSON.parse(init.body).map((command, i) => ({ id: String(i + 1), ...command })))
  }
  const { lines, log } = output()
  assert.equal(await registerCommands(env, fetch, log), 0)
  assert.equal(calls.length, 1)
  const [{ url, init }] = calls
  assert.equal(url, 'https://discord.com/api/v10/applications/333333333333333333/guilds/111111111111111111/commands')
  assert.equal(init.method, 'PUT')
  assert.deepEqual(init.headers, { 'Authorization': 'Bot test-only-token', 'Content-Type': 'application/json' })
  assert.deepEqual(JSON.parse(init.body), [
    { name: 'ban', description: 'アカウントを停止する', options: [
      { type: 3, name: 'target', description: 'ユーザーIDか、公開物のURL', required: true }] },
    { name: 'unban', description: '停止を取り消す', options: [
      { type: 4, name: 'number', description: '停止の番号', required: true, min_value: 1 }] },
    { name: 'capacity', description: '採点台の台数を決める', options: [
      { type: 1, name: 'set', description: 'コンテストの台数を設定する', options: [
        { type: 3, name: 'contest', description: 'コンテストのURLかID', required: true },
        { type: 4, name: 'max', description: '台数。min があれば始めの台数', required: true, min_value: 1, max_value: 7 },
        { type: 4, name: 'min', description: '負荷が下がったときの最小の台数', required: false, min_value: 1, max_value: 7 }] },
      { type: 1, name: 'clear', description: '設定を消して自動に戻す', options: [
        { type: 3, name: 'contest', description: 'コンテストのURLかID', required: true }] },
      { type: 1, name: 'list', description: '終わっていないコンテストの設定を見る' }] },
  ])
  assert.deepEqual(lines, ['Registered /ban, /unban, /capacity'])
})

for (const name of Object.keys(env)) {
  test(`sends nothing without ${name}`, async () => {
    let sent = false
    const { lines, log } = output()
    assert.equal(await registerCommands({ ...env, [name]: '' }, async () => { sent = true }, log), 1)
    assert.equal(sent, false)
    assert.match(lines.join('\n'), new RegExp(name))
  })
}

test('a refusal fails without printing the token', async () => {
  const { lines, log } = output()
  const fetch = async () => Response.json({ message: 'Missing Access test-only-token', code: 50001 }, { status: 403 })
  assert.equal(await registerCommands(env, fetch, log), 1)
  assert.match(lines.join('\n'), /403/)
  assert.doesNotMatch(lines.join('\n'), /test-only-token/)
})

test('a network failure fails without printing the token', async () => {
  const { lines, log } = output()
  const fetch = async () => { throw new Error('connect failed for test-only-token') }
  assert.equal(await registerCommands(env, fetch, log), 1)
  assert.doesNotMatch(lines.join('\n'), /test-only-token/)
})

test('the script exits with 1 when a variable is missing', () => {
  const script = fileURLToPath(new URL('./discord-commands.mjs', import.meta.url))
  const run = spawnSync(process.execPath, [script], { env: { PATH: process.env.PATH, DISCORD_APPLICATION_ID: env.DISCORD_APPLICATION_ID }, encoding: 'utf8' })
  assert.equal(run.status, 1)
  assert.equal(run.stdout, '')
  assert.match(run.stderr, /DISCORD_GUILD_ID, DISCORD_BOT_TOKEN/)
})
