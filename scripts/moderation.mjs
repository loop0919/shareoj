// The operator's terminal commands for suspending accounts. They call the operator-only routes of the API.
//   bun scripts/moderation.mjs show <target> | ban <target> [--yes] | unban <number> | list
// A target is a handle, or the address of a user page, problem, post or contest.
// The API address is SHAREOJ_API_URL. The access token is SHAREOJ_ACCESS_TOKEN, or else the one `shareoj login`
// saved. It is never refreshed here and printed nowhere.
import { createHash } from 'node:crypto'
import { readFile } from 'node:fs/promises'
import { homedir } from 'node:os'
import { join } from 'node:path'
import { createInterface } from 'node:readline/promises'

const usage = '使い方: bun scripts/moderation.mjs show <対象> | ban <対象> [--yes] | unban <番号> | list'
const loginHint = 'shareoj login を実行してください。'

// configDirectory is where the authoring CLI keeps its saved sessions, as Go's os.UserConfigDir names it.
function configDirectory(env, platform = process.platform) {
  if (env.SHAREOJ_CONFIG_DIR) return env.SHAREOJ_CONFIG_DIR
  const home = env.HOME || env.USERPROFILE || homedir()
  const base = platform === 'win32' ? env.AppData
    : platform === 'darwin' ? join(home, 'Library', 'Application Support')
    : env.XDG_CONFIG_HOME || join(home, '.config')
  return join(base, 'shareoj')
}

// accessToken is the token of the environment, or the saved one while it has at least 60 seconds left. '' if none.
export async function accessToken(env, base, now = Date.now(), platform = process.platform) {
  if (env.SHAREOJ_ACCESS_TOKEN) return env.SHAREOJ_ACCESS_TOKEN
  // The CLI names the file after the address without its trailing slashes.
  const file = join(configDirectory(env, platform), `${createHash('sha256').update(base).digest('hex')}.json`)
  try {
    const saved = JSON.parse(await readFile(file, 'utf8'))
    if (saved.access_token && saved.expires_at > now / 1000 + 60) return saved.access_token
  }
  catch {}
  return ''
}

function describeTarget(t) {
  const name = t.handle || '退会したユーザー'
  const lines = [
    `${name}${t.operator ? '（運営者）' : ''}`,
    `登録: ${t.createdAt}`,
    `公開中: 問題 ${t.problems}、記事 ${t.posts}、コンテスト ${t.contests}`,
    `提出: ${t.submissions}`,
  ]
  if (t.suspension) lines.push(`停止中: #${t.suspension}`)
  return lines
}

async function askYes(question) {
  const reader = createInterface({ input: process.stdin, output: process.stdout })
  try {
    return (await reader.question(question)).trim().toLowerCase()
  }
  finally {
    reader.close()
  }
}

// moderate returns the exit code. io.confirm asks the question and returns the answer typed.
export async function moderate(env, args, fetch, io = {}) {
  const log = io.log ?? console
  const confirm = io.confirm ?? askYes
  const [command, ...rest] = args
  const yes = rest.includes('--yes')
  const operands = rest.filter(arg => arg !== '--yes')
  const valid = { show: operands.length === 1 && !yes, ban: operands.length === 1, unban: operands.length === 1 && !yes && /^[1-9][0-9]*$/.test(operands[0]), list: operands.length === 0 && !yes }
  if (!valid[command]) {
    log.error(usage)
    return 2
  }
  const base = (env.SHAREOJ_API_URL || 'https://api.share-oj.net').replace(/\/+$/, '')
  const token = await accessToken(env, base, io.now ?? Date.now(), io.platform)
  if (!token) {
    log.error(loginHint)
    return 1
  }
  // call returns the decoded body, or null after printing why the API refused or could not be reached.
  const call = async (method, path, body) => {
    try {
      const headers = { 'Authorization': `Bearer ${token}` }
      if (body) headers['Content-Type'] = 'application/json'
      const response = await fetch(base + path, { method, headers, body: body && JSON.stringify(body) })
      const data = await response.json().catch(() => ({}))
      if (response.ok) return data
      log.error(`失敗しました: ${data.error ?? 'unknown'}（${response.status}）`)
    }
    catch (error) {
      log.error(`APIに接続できません: ${error.message}`)
    }
    return null
  }

  switch (command) {
    case 'show':
    case 'ban': {
      const found = await call('GET', `/my/moderation/targets?target=${encodeURIComponent(operands[0])}`)
      if (!found) return 1
      for (const line of describeTarget(found.target)) log.log(line)
      if (command === 'show') return 0
      if (found.target.operator) {
        log.error('運営者は停止できません。')
        return 1
      }
      // Suspending an account suspended already takes down what it published since, which needs no confirmation.
      if (!found.target.suspension && !yes && await confirm('停止しますか？ [y/N] ') !== 'y') {
        log.log('やめました。')
        return 0
      }
      const done = await call('POST', '/my/moderation/suspensions', { target: operands[0] })
      if (!done) return 1
      const s = done.suspension
      const name = s.handle || '退会したユーザー'
      if (s.already) {
        const swept = s.problems + s.posts + s.contests > 0 ? `追加で問題 ${s.problems}、記事 ${s.posts}、コンテスト ${s.contests} を非公開にしました。` : ''
        log.log(`${name} はすでに停止しています（#${s.number}）。${swept}取り消すには unban ${s.number}`)
        return 0
      }
      log.log(`#${s.number} ${name} を停止しました。問題 ${s.problems}、記事 ${s.posts}、コンテスト ${s.contests} を非公開にしました。取り消すには unban ${s.number}`)
      return 0
    }
    case 'unban': {
      const done = await call('DELETE', `/my/moderation/suspensions/${operands[0]}`)
      if (!done) return 1
      const s = done.suspension
      log.log(s.already
        ? `#${s.number} はすでに取り消しています。`
        : `#${s.number} ${s.handle || '退会したユーザー'} の停止を取り消しました。コンテスト ${s.contests} を戻しました。問題と記事は非公開のままです。`)
      return 0
    }
    default: {
      const listed = await call('GET', '/my/moderation/suspensions')
      if (!listed) return 1
      if (!listed.suspensions.length) log.log('停止中のアカウントはありません。')
      for (const s of listed.suspensions) log.log(`#${s.number} ${s.handle || '退会したユーザー'}`)
      return 0
    }
  }
}

if (import.meta.main) process.exitCode = await moderate(process.env, process.argv.slice(2), fetch)
