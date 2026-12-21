import { createServer } from 'node:http'
const problem = {
  id: '11111111-1111-4111-8111-111111111111', title: 'A + B', author: 'alice', testers: ['bob', 'carol'], publishedAt: '2026-09-10T00:00:00Z',
  timeLimitMs: 2000, memoryLimitMb: 256, hasSamples: true,
  markdown: '2 つの整数 $A$ と $B$ の和を求めてください。\n\n## 制約\n\n$1 \\le A,B \\le 10^9$\n\n## 入出力例\n\n```\n3 5\n```\n\n```\n8\n```\n\n最大の答えは 2000000000 です。',
  editorial: '## 解説\n\n$A+B$ を計算します。',
  tags: ['DP', 'グラフ'],
}
// A partially scored problem shows its full score and its groups' points (ADR 0025), here in a contest of its own.
const partialProblem = { ...problem, id: 'abababab-abab-4bab-8bab-abababababab', title: '部分点の問題', scoring: { fullScore: 100, groups: [{ name: '小課題1', points: 30 }, { name: '小課題2', points: 70 }] } }
const partialContest = {
  id: 'acacacac-acac-4cac-8cac-acacacacacac', title: '部分点のコンテスト', author: 'alice', description: '', startsAt: '2026-09-10T00:00:00Z', endsAt: '2026-09-10T02:00:00Z', penaltyMinutes: 5,
  status: 'running', canEdit: false, official: true, participating: false, canViewSubmissions: false, partialScoring: true,
  problems: [{ id: partialProblem.id, title: partialProblem.title, points: 100, partial: true }, { id: problem.id, title: problem.title, points: 200 }],
}
// A run-twice problem, on its own and in a contest of its own.
const runTwiceProblem = { ...problem, id: 'adadadad-adad-4dad-8dad-adadadadadad', title: '2ステップの問題', runTwice: true }
const runTwiceContest = {
  id: 'aeaeaeae-aeae-4eae-8eae-aeaeaeaeaeae', title: '2ステップのコンテスト', author: 'alice', description: '', startsAt: '2026-09-10T00:00:00Z', endsAt: '2026-09-10T02:00:00Z', penaltyMinutes: 5,
  status: 'running', canEdit: false, official: true, participating: false, canViewSubmissions: false,
  problems: [{ id: runTwiceProblem.id, title: runTwiceProblem.title, points: 100 }],
}
// An error-judge problem, on its own and in a contest of its own. The public API never returns the margin.
const errorJudgeProblem = { ...problem, ignoreCase: true, id: 'afafafaf-afaf-4faf-8faf-afafafafafaf', title: '誤差ジャッジの問題', errorJudge: { mode: 'either', epsilon: '1e-6' } }
const errorJudgeContest = {
  ...runTwiceContest, id: 'b0b0b0b0-b0b0-4b0b-8b0b-b0b0b0b0b0b0', title: '誤差ジャッジのコンテスト',
  problems: [{ id: errorJudgeProblem.id, title: errorJudgeProblem.title, points: 100 }],
}
// The list tagged pagination, newest first, paged by offset and limit (ADR 0028).
const pagedProblems = Array.from({ length: 120 }, (_, i) => ({
  id: `00000000-0000-4000-8000-${String(i + 1).padStart(12, '0')}`, title: `問題 ${String(i + 1).padStart(3, '0')}`, author: 'alice', publishedAt: '2026-09-10T00:00:00Z',
  timeLimitMs: 2000, memoryLimitMb: 256, difficulty: 10, favoriteCount: 3, solverCount: 12, tags: ['pagination'],
}))
const sorts = ['newest', 'oldest', 'solvers-desc', 'solvers-asc', 'favorites-desc', 'difficulty-desc', 'difficulty-asc']
// The list the API answers on /problems, and on /my/public-problems for the signed-in user, who solved the odd-numbered problems.
function problemList(req, res, mine) {
  const query = new URL(req.url, 'http://localhost').searchParams
  const refuse = error => res.writeHead(400).end(JSON.stringify({ error }))
  if (query.get('tag')?.includes(',')) return refuse('invalid_tag')
  if (query.has('sort') && !sorts.includes(query.get('sort'))) return refuse('invalid_sort')
  const range = query.get('difficulty')?.match(/^(\d+)-(\d+)$/)
  if (query.has('difficulty') && !(range && Number(range[1]) >= 1 && Number(range[2]) <= 10 && Number(range[1]) <= Number(range[2]))) return refuse('invalid_difficulty')
  const solved = mine ? query.get('solved') : null
  if (mine && query.has('solved') && !['unsolved', 'solved'].includes(solved)) return refuse('invalid_solved')
  const inRange = difficulty => !range || (difficulty !== undefined && difficulty >= Number(range[1]) && difficulty <= Number(range[2]))
  if (query.get('tag') === 'pagination') {
    const offset = Number(query.get('offset') ?? 0), limit = Number(query.get('limit') ?? 50)
    // Like the real API, which answers an offset above a million with 400.
    if (!(offset <= 1000000)) return refuse('invalid_offset')
    const listed = pagedProblems.filter(item => inRange(item.difficulty) && (!solved || (Number(item.id.slice(-12)) % 2 === 1) === (solved === 'solved')))
    if (query.get('sort') === 'oldest') listed.reverse()
    return res.end(JSON.stringify({ items: listed.slice(offset, offset + limit), nextCursor: '', total: listed.length }))
  }
  // The fixture problem was set by no contest, has no difficulty and is not solved.
  const matches = query.get('contest') !== 'only' && !range && solved !== 'solved' && (!query.get('author') || query.get('author') === 'alice') && (!query.get('tag') || problem.tags.includes(query.get('tag')))
  res.end(JSON.stringify({ items: matches ? [problem] : [], nextCursor: '', total: matches ? 1 : 0 }))
}
// The API leaves out the tags of a problem in a 定期便 round.
// The submission list of this problem echoes the query the web server forwarded.
const echoProblemId = 'd8d8d8d8-d8d8-4d8d-8d8d-d8d8d8d8d8d8'
const featuredProblem = { ...problem, id: 'eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee', title: '定期便の新作', difficulty: 9, editorial: '', tags: [], editorialHidden: true, editorialRevealAt: '2099-09-29T13:00:00Z' }
const tags = [
  { name: 'DP', problemCount: 3, postCount: 1 }, { name: 'セグメント木', problemCount: 2, postCount: 0 },
  { name: 'Rust', problemCount: 0, postCount: 2 }, { name: 'グラフ', problemCount: 1, postCount: 0 },
]
const publicPost = {
  id: '77777777-7777-4777-8777-777777777777', title: '公開記事', author: 'alice', publishedVersion: 1,
  updatedAt: '2026-09-10T00:00:00Z', publishedAt: '2026-09-10T00:00:00Z', isOperator: false, tags: ['DP', 'Rust'],
}
const featured = {
  nextNumber: 13, nextAt: '2099-10-01T14:00:00Z', hasMore: false,
  current: null, waiting: { easy: 3, hard: 2 },
  nextSlots: [
    { slot: 'easy', kind: 'new', difficulty: 4, writer: 'alice', testers: ['bob'] },
    { slot: 'hard', kind: 'new', difficulty: 7, writer: 'carol', testers: ['alice', 'bob'] },
  ],
  items: [
    { number: 12, scheduledAt: '2099-09-28T14:00:00Z', slots: [
      { writer: 'alice', testers: ['bob'], slot: 'easy', kind: 'revival', problemId: problem.id, title: problem.title, difficulty: 2, revealAt: '2099-09-29T13:00:00Z', editorialHidden: false },
      { writer: 'bob', testers: ['carol'], slot: 'hard', kind: 'new', problemId: featuredProblem.id, title: featuredProblem.title, difficulty: 9, revealAt: featuredProblem.editorialRevealAt, editorialHidden: true },
    ] },
    { number: 11, scheduledAt: '2099-09-24T14:00:00Z', slots: [
      { writer: '', testers: [], slot: 'easy', kind: 'missing', problemId: '', title: '', difficulty: null, revealAt: '2099-09-25T13:00:00Z', editorialHidden: false },
      { writer: 'alice', testers: ['bob'], slot: 'hard', kind: 'revival', problemId: problem.id, title: problem.title, difficulty: 7, revealAt: '2099-09-25T13:00:00Z', editorialHidden: false },
    ] },
  ],
}
// Eight rounds: the announced one, then estimates with an open Easy slot and Hard revivals.
const featuredSchedule = {
  waiting: featured.waiting,
  rounds: ['2099-10-01T14:00:00Z', '2099-10-05T14:00:00Z', '2099-10-08T14:00:00Z', '2099-10-12T14:00:00Z', '2099-10-15T14:00:00Z', '2099-10-19T14:00:00Z', '2099-10-22T14:00:00Z', '2099-10-26T14:00:00Z'].map((scheduledAt, index) => ({
    scheduledAt, confirmed: index === 0,
    slots: [
      index < 3 ? { slot: 'easy', kind: 'new', difficulty: [4, 2, 3][index] } : { slot: 'easy', kind: 'missing', difficulty: null },
      index < 2 ? { slot: 'hard', kind: 'new', difficulty: [7, 10][index] } : { slot: 'hard', kind: 'revival', difficulty: null },
    ],
  })),
}
// Times follow the clock, so the home page always counts down to these contests.
const upcomingContests = () => {
  const after = hours => new Date(Date.now() + hours * 3_600_000).toISOString()
  return [
    { id: '99999999-9999-4999-8999-999999999999', title: 'ShareOJ 秋の腕試し', startsAt: after(5.5), endsAt: after(7.5) },
    { id: '88888888-8888-4888-8888-888888888888', title: '名前がとても長いコンテストでも折り返して読める第3回ShareOJ杯チーム対抗戦', startsAt: after(50), endsAt: after(52) },
  ]
}
// The contest in progress on the home page ends in an hour and a half.
const runningContests = () => {
  const after = hours => new Date(Date.now() + hours * 3_600_000).toISOString()
  return [{ id: 'cdcdcdcd-cdcd-4dcd-8dcd-cdcdcdcdcdcd', title: 'ShareOJ 夜ふかしコンテスト', startsAt: after(-0.5), endsAt: after(1.5) }]
}
// The contest list, newest start first as the API sends it, then its second page.
const listedContest = (number, title, status, startsAt, endsAt) => ({
  id: `c0c0c0c0-c0c0-4c0c-8c0c-c0c0c0c0c00${number}`, author: 'alice', problemAuthors: [], testers: [], title, description: '', startsAt, endsAt,
  penaltyMinutes: 5, version: 1, status, canEdit: false, participating: false, official: false, canViewSubmissions: false, problems: [], problemCount: number,
})
const listedContests = [
  listedContest(1, '遠い予定', 'scheduled', '2099-03-01T12:00:00Z', '2099-03-01T14:00:00Z'),
  listedContest(2, '近い予定', 'scheduled', '2099-02-01T12:00:00Z', '2099-02-01T14:00:00Z'),
  listedContest(3, '後から始まった開催中', 'running', '2026-11-02T12:00:00Z', '2099-01-01T14:00:00Z'),
  listedContest(4, '先に始まった開催中', 'running', '2026-11-01T12:00:00Z', '2099-01-01T14:00:00Z'),
  listedContest(5, '新しい過去', 'ended', '2026-10-02T12:00:00Z', '2026-10-02T14:00:00Z'),
  listedContest(6, '古い過去', 'ended', '2026-10-01T12:00:00Z', '2026-10-01T14:00:00Z'),
]
const olderContests = [listedContest(7, '次のページの過去', 'ended', '2026-09-01T12:00:00Z', '2026-09-01T14:00:00Z')]
const featuredResult = (timeMs = null, wrong = 0) => ({ accepted: timeMs !== null, timeMs, wrong })
const featuredStandings = {
  round: featured.items[0], closesAt: '2099-09-29T13:00:00Z', closed: false, hasMore: false,
  items: [
    { rank: 1, handle: 'carol', timeMs: 1200000, easy: featuredResult(300000, 2), hard: featuredResult(1200000, 1) },
    { rank: 1, handle: 'alice', timeMs: 1800000, easy: featuredResult(600000), hard: featuredResult(1800000) },
    { rank: 3, handle: 'bob', timeMs: 900000, easy: featuredResult(null, 3), hard: featuredResult(900000, 1) },
    { rank: 4, handle: 'yuki', timeMs: 120000, easy: featuredResult(120000, 1), hard: featuredResult() },
    { rank: 5, handle: 'henry', timeMs: null, easy: featuredResult(null, 2), hard: featuredResult() },
    { rank: 5, handle: 'mika', timeMs: null, easy: featuredResult(), hard: featuredResult(null, 1) },
  ],
}
// A round with partial scores, reachable only by its URL so that the lists above stay as they are (ADR 0033).
const partialFeaturedStandings = {
  round: { ...featured.items[0], number: 10, scheduledAt: '2099-09-21T14:00:00Z' }, closesAt: '2099-09-22T13:00:00Z', closed: true, hasMore: false,
  items: [
    { rank: 1, handle: 'carol', timeMs: 1200000, easy: { accepted: true, score: 10000, timeMs: 600000, wrong: 0 }, hard: { accepted: true, score: 10000, timeMs: 1200000, wrong: 2 } },
    { rank: 2, handle: 'alice', timeMs: 5400000, easy: { accepted: false, score: 3750, timeMs: 5400000, wrong: 1 }, hard: { accepted: true, score: 10000, timeMs: 1800000, wrong: 0 } },
    { rank: 3, handle: 'bob', timeMs: null, easy: { accepted: false, score: 0, timeMs: null, wrong: 1 }, hard: { accepted: false, score: null, timeMs: null, wrong: 0 } },
  ],
}
const pngHeader = Buffer.from('89504e470d0a1a0a', 'hex')
const submission = {
  id: '22222222-2222-4222-8222-222222222222', problemId: problem.id, problemTitle: problem.title,
  problemVersion: 1, author: 'alice', runtime: 'cpp17', source: 'int main(){}', status: 'DONE',
  createdAt: '2026-09-10T00:00:00Z',
  result: { verdict: 'AC', passed: 1, total: 1, cpuTimeMs: 2, memoryBytes: 1048576, cases: [{ name: 'sample_1', verdict: 'AC', cpuTimeMs: 2, wallTimeMs: 4, memoryBytes: 1048576 }] },
}
// Each of these contests refuses its reveal, so tests can check how the web server passes upstream errors on.
const upstreamRefusals = [
  { id: 'f0f0f0f0-f0f0-4f0f-8f0f-f0f0f0f0f001', status: 400, error: 'private-upstream-diagnostic' },
  { id: 'f0f0f0f0-f0f0-4f0f-8f0f-f0f0f0f0f002', status: 400, error: 'creation_quota_exceeded' },
  { id: 'f0f0f0f0-f0f0-4f0f-8f0f-f0f0f0f0f003', status: 429, error: 'team_full', retryAfter: '30' },
  { id: 'f0f0f0f0-f0f0-4f0f-8f0f-f0f0f0f0f004', status: 429, error: 'private-upstream-diagnostic', retryAfter: '30' },
  { id: 'f0f0f0f0-f0f0-4f0f-8f0f-f0f0f0f0f005', status: 500, error: 'team_full' },
  { id: 'f0f0f0f0-f0f0-4f0f-8f0f-f0f0f0f0f006', status: 409, error: 'folder_depth' },
]
let runtimeReads = 0
// Requests that play the gateway in front of the API refusing under load (tests/upstream-errors.spec.ts). The name in
// the URL picks the behaviour, and the count of requests under each name is read back from /fixture/hits.
const busyHits = new Map()
const busyName = /busy_(?:once|always|coded)_[a-z0-9]{8}|b0b0b0b0-000[12]-4000-8000-[a-f0-9]{12}/
function refuseBusy(req, res) {
  const name = busyName.exec(req.url)?.[0]
  if (!name || req.url.startsWith('/fixture/')) return false
  const count = (busyHits.get(name) ?? 0) + 1
  busyHits.set(name, count)
  const once = name.startsWith('busy_once_') || name.startsWith('b0b0b0b0-0001')
  if (once && count > 1) {
    if (!name.startsWith('busy_once_')) { res.setHeader('Content-Type', 'application/json'); res.end(JSON.stringify({ id: name })); return true }
    return false
  }
  res.setHeader('Content-Type', 'application/json')
  if (name.startsWith('busy_coded_')) res.writeHead(503).end(JSON.stringify({ error: 'database_unavailable' }))
  else if (once) res.writeHead(503).end(JSON.stringify({ message: 'Service Unavailable' }))
  else res.writeHead(429).end(JSON.stringify({ message: 'Too Many Requests' }))
  return true
}
// The shared contest as the public reads it; the private read answers the same for a viewer who holds no role.
const sharedContest = path => ({
  id: path.split('/').pop(), title: '共有コンテスト', author: 'alice', description: '共有するコンテストです。',
  startsAt: '2026-09-10T00:00:00Z', endsAt: '2026-09-10T02:00:00Z', penaltyMinutes: 5,
  status: path.endsWith('99999999-9999-4999-8999-999999999999') ? 'scheduled' : 'running', canEdit: false, official: true, participating: false, canViewSubmissions: false, problems: [{ id: problem.id, title: problem.title, points: 100 }],
})
const watchId = 'cacacaca-caca-4aca-8aca-cacacacacaca'
const watchContest = { ...sharedContest(watchId), onsiteDivision: true }
createServer(async (req, res) => {
  if (refuseBusy(req, res)) return
  res.setHeader('Content-Type', 'application/json')
  const path = new URL(req.url, 'http://localhost').pathname
  if (path === '/auth/login' || path === '/auth/refresh') {
    let raw = ''
    for await (const chunk of req) raw += chunk
    const body = JSON.parse(raw)
    // A suspended account still logs in and refreshes; only the calls made with its token are refused.
    if (path === '/auth/refresh' && body.refresh_token === 'suspended-refresh') {
      busyHits.set('refresh-suspended', (busyHits.get('refresh-suspended') ?? 0) + 1)
      res.end(JSON.stringify({ access_token: 'suspended-access', expires_in: 3600 }))
    } else if (path === '/auth/login' && body.password === 'wrong-password') {
      res.writeHead(401).end(JSON.stringify({ error: 'invalid_credentials' }))
    } else if (path === '/auth/login' && body.username === 'suspended@example.com') {
      res.end(JSON.stringify({ access_token: 'suspended-access', expires_in: 3600, refresh_token: 'suspended-refresh' }))
    } else if (path === '/auth/refresh' && body.refresh_token !== 'valid-refresh') {
      res.writeHead(body.refresh_token === 'unavailable' ? 503 : 401).end('{}')
    } else res.end(JSON.stringify({ access_token: 'valid-access', expires_in: 3600, ...(path === '/auth/login' ? { refresh_token: 'valid-refresh' } : {}) }))
  }
  else if (path === '/auth/me' || path.startsWith('/my/')) {
    if (req.headers.authorization === 'Bearer suspended-access') return res.writeHead(401).end(JSON.stringify({ error: 'account_suspended' }))
    if (req.headers.authorization !== 'Bearer valid-access') return res.writeHead(401).end('{}')
    if (path === '/auth/me') return res.end(JSON.stringify({ id: 'session-user' }))
    if (path.startsWith('/my/images/')) return res.setHeader('Content-Type', 'image/png').end(Buffer.concat([pngHeader, Buffer.from('private')]))
    if (path === '/my/public-problems') return problemList(req, res, true)
    if (path === '/my/profile' && req.method === 'PUT') {
      let raw = ''
      for await (const chunk of req) raw += chunk
      if (JSON.parse(raw || '{}').handle === 'limited') {
        res.setHeader('Retry-After', '9000')
        return res.writeHead(429).end(JSON.stringify({ error: 'handle_change_limit' }))
      }
    }
    if (path === '/my/profile') return res.end(JSON.stringify({ profile: { handle: 'alice', avatar: '', version: 1, createdAt: '2026-09-10T00:00:00Z' } }))
    if (req.method === 'PUT' && /^\/my\/(problems|contests|posts)\/aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa$/.test(path)) {
      res.setHeader('Retry-After', '7200')
      return res.writeHead(429).end(JSON.stringify({ error: 'creation_quota_exceeded' }))
    }
    if (path === '/my/problems/55555555-5555-4555-8555-555555555555') return res.end(JSON.stringify({
      id: '55555555-5555-4555-8555-555555555555', version: 1, publishedVersion: 0, updatedAt: '2026-09-10T00:00:00Z',
      draft: { title: '非公開の練習問題', markdown: '保存済みの問題文', editorial: '非公開の解説', timeLimitMs: '2000', memoryLimitMb: '512', testCases: [{ input: 'secret-input', output: 'secret-output' }] },
    }))
    if (path === '/my/submissions/44444444-4444-4444-8444-444444444444/public') return res.end(JSON.stringify({
      ...submission, id: '44444444-4444-4444-8444-444444444444', problemId: '55555555-5555-4555-8555-555555555555', source: 'int draft;',
    }))
    // An unpublished error-judge problem; its preview leaves the margin out.
    if (path === '/my/problems/b1b1b1b1-b1b1-4b1b-8b1b-b1b1b1b1b1b1') return res.end(JSON.stringify({
      id: 'b1b1b1b1-b1b1-4b1b-8b1b-b1b1b1b1b1b1', version: 1, publishedVersion: 0, updatedAt: '2026-09-10T00:00:00Z',
      draft: { ignoreCase: true, title: '非公開の誤差ジャッジ', markdown: '保存済みの問題文', timeLimitMs: '2000', memoryLimitMb: '512', errorJudge: { mode: 'relative', epsilon: '1e-9', marginPercent: '0.5' } },
    }))
    // The fixture session is alice, the author of the featured problem whose editorial is still hidden.
    if (path === `/my/problems/${featuredProblem.id}/publication`) return res.end(JSON.stringify({ ...featuredProblem, editorial: '定期便の解説本文' }))
    if (path === `/my/problems/${featuredProblem.id}/submissions/33333333-3333-4333-8333-333333333333`) return res.end(JSON.stringify({ ...submission, id: '33333333-3333-4333-8333-333333333333', problemId: featuredProblem.id, author: 'carol' }))
    if (path === `/my/problems/${featuredProblem.id}/submissions`) return res.end(JSON.stringify({ items: [{ ...submission, id: '33333333-3333-4333-8333-333333333333', problemId: featuredProblem.id, problemTitle: featuredProblem.title, author: 'carol' }], hasMore: false }))
    // alice writes the announced Easy problem and tests the Hard one.
    if (path === '/my/featured/next') return res.end(JSON.stringify({ items: [
      { slot: 'easy', problemId: 'f1f1f1f1-f1f1-4f1f-8f1f-f1f1f1f1f1f1', title: '予告の新作' },
      { slot: 'hard', problemId: 'f2f2f2f2-f2f2-4f2f-8f2f-f2f2f2f2f2f2', title: 'テスト中の新作' },
    ] }))
    // This problem, an ID the web server must refuse, and the paths a dot segment in an ID leads to echo what the web server forwarded.
    if (['/my/problems/12121212-1212-4212-8212-121212121212/', '/my/problems/not-a-problem/', '/my/test-files'].some(prefix => path.startsWith(prefix))) {
      let body = ''
      for await (const chunk of req) body += chunk
      return res.end(JSON.stringify({ path, url: req.url, method: req.method, type: req.headers['content-type'] ?? '', body }))
    }
    // The submission list of this problem echoes the query the web server forwarded.
    if (path === `/my/problems/${echoProblemId}/submissions`) return res.end(JSON.stringify({ route: 'private', path, query: new URL(req.url, 'http://localhost').search }))
    if (path.startsWith('/my/problems/')) return res.writeHead(404).end('{}')
    // This contest echoes what the web server forwarded, so tests can check the query it built (ADR 0024).
    if (/^\/my\/contests\/66666666-6666-4666-8666-666666666666(\/|$)/.test(path)) {
      let body = ''
      for await (const chunk of req) body += chunk
      return res.end(JSON.stringify({ route: 'private', path, query: new URL(req.url, 'http://localhost').search, method: req.method, type: req.headers['content-type'] ?? '', body }))
    }
    if (path === `/my/contests/${watchId}`) return res.end(JSON.stringify({ ...watchContest, staff: true, canViewSubmissions: true }))
    if (path === `/my/contests/${watchId}/watch`) {
      const rows = [{ author: 'bob', problemIndex: 0, verdict: 'WJ' }, { author: 'carol', problemIndex: 0, verdict: 'AC', problemTitle: problem.title }]
      return res.end(JSON.stringify(req.url.endsWith('?scope=onsite') ? rows.slice(1) : rows))
    }
    if (path === '/my/contests/88888888-8888-4888-8888-888888888888/watch') return res.writeHead(404).end('{}')
    // A contest whose staff check works, and one whose check fails.
    if (path === '/my/contests/bcbcbcbc-bcbc-4cbc-8cbc-bcbcbcbcbcbc') return res.end(JSON.stringify({ id: 'bcbcbcbc-bcbc-4cbc-8cbc-bcbcbcbcbcbc', staff: true, canViewSubmissions: true }))
    if (path === '/my/contests/bdbdbdbd-bdbd-4dbd-8dbd-bdbdbdbdbdbd') return res.writeHead(500).end('{}')
    if (path.startsWith('/my/contests/bcbcbcbc-bcbc-4cbc-8cbc-bcbcbcbcbcbc/')) return res.end(JSON.stringify({ route: 'private', path, query: new URL(req.url, 'http://localhost').search }))
    // Own submissions: the first carries checker diagnostics, as the API does for an author or tester; the second is a sample check.
    if (path === '/my/submissions/c1c1c1c1-c1c1-4c1c-8c1c-c1c1c1c1c1c1') return res.end(JSON.stringify({ ...submission, id: 'c1c1c1c1-c1c1-4c1c-8c1c-c1c1c1c1c1c1', result: { ...submission.result, checkerLog: 'secret-checker-log' } }))
    if (path === '/my/submissions/c2c2c2c2-c2c2-4c2c-8c2c-c2c2c2c2c2c2') return res.end(JSON.stringify({ ...submission, id: 'c2c2c2c2-c2c2-4c2c-8c2c-c2c2c2c2c2c2', easyTest: true, result: { ...submission.result, interactive: true, checkerLog: 'sample-diagnostics' } }))
    // A sample check of a plain problem run by its manager, and a generate job whose cases carry the generated outputs.
    if (path === '/my/submissions/c3c3c3c3-c3c3-4c3c-8c3c-c3c3c3c3c3c3') return res.end(JSON.stringify({ ...submission, id: 'c3c3c3c3-c3c3-4c3c-8c3c-c3c3c3c3c3c3', easyTest: true, result: { ...submission.result, checkerLog: 'manager-diagnostics' } }))
    if (path === '/my/submissions/c4c4c4c4-c4c4-4c4c-8c4c-c4c4c4c4c4c4') return res.end(JSON.stringify({ ...submission, id: 'c4c4c4c4-c4c4-4c4c-8c4c-c4c4c4c4c4c4', result: { ...submission.result, cases: [{ name: 'gen_1', verdict: 'AC', output: 'secret-output', outputFile: { url: 'https://download.example/secret', size: 9, sha256: 'b'.repeat(64) } }] } }))
    // The private read of the two shared contests answers as a participant would see them: no staff flags, not registered.
    if (/^\/my\/contests\/(88888888-8888-4888-8888-888888888888|99999999-9999-4999-8999-999999999999)$/.test(path)) return res.end(JSON.stringify(sharedContest(path)))
    // A problem of that contest reads the same through the session route.
    if (path === `/my/contests/88888888-8888-4888-8888-888888888888/problems/${problem.id}`) return res.end(JSON.stringify({ ...problem, problemAuthor: problem.author, favoriteCount: 3 }))
    // The private standings name the table the web server asked for; this contest still has runs to judge (ADR 0023).
    if (path === '/my/contests/88888888-8888-4888-8888-888888888888/standings') {
      const live = new URL(req.url, 'http://localhost').searchParams.get('live') === '1'
      return res.end(JSON.stringify([{ rank: 1, handle: live ? 'live' : 'frozen', points: 0, timeMs: 0, problems: {} }]))
    }
    if (req.method === 'POST' && path === '/my/contests/88888888-8888-4888-8888-888888888888/reveal') return res.writeHead(409).end(JSON.stringify({ error: 'contest_results_pending' }))
    const refusal = upstreamRefusals.find(({ id }) => path === `/my/contests/${id}/reveal`)
    if (req.method === 'POST' && refusal) {
      if (refusal.retryAfter) res.setHeader('Retry-After', refusal.retryAfter)
      return res.writeHead(refusal.status).end(JSON.stringify({ error: refusal.error }))
    }
    if (req.method === 'POST') {
      let raw = ''
      for await (const chunk of req) raw += chunk
      // Keep successful submissions available to session-refresh tests.
      if (path === '/my/submissions' && JSON.parse(raw).source === '// rate-limit-fixture') {
        res.setHeader('Retry-After', '42')
        return res.writeHead(429).end(JSON.stringify({ error: 'submission_rate_limited' }))
      }
      return res.end(raw)
    }
    res.end(JSON.stringify({ items: [], nextCursor: '' }))
  }
  else if (path.startsWith(`/problems/${featuredProblem.id}/submissions`)) res.end(JSON.stringify({ route: 'public', path }))
  else if (path.startsWith('/images/')) res.setHeader('Content-Type', 'image/png').end(Buffer.concat([pngHeader, Buffer.from('public')]))
  else if (path === '/users') {
    const handles = new URL(req.url, 'http://localhost').searchParams.get('handles')?.split(',') ?? []
    res.end(JSON.stringify({ items: ['alice', 'bob', 'carol', 'yuki'].filter(handle => handles.includes(handle)).map(handle => ({ handle, avatar: '' })) }))
  }
  else if (['/users/alice', '/users/bob', '/users/carol', '/users/yuki'].includes(path)) res.end(JSON.stringify({ handle: path.split('/').at(-1), statsPublic: path === '/users/alice', accounts: path === '/users/yuki' ? { yukicoder: '123' } : {}, avatar: '', createdAt: '2026-09-10T00:00:00Z' }))
  else if (path === '/health') res.end('{}')
  else if (path === '/fixture/hits') res.end(JSON.stringify({ hits: busyHits.get(new URL(req.url, 'http://localhost').searchParams.get('key')) ?? 0 }))
  else if (path === '/fixture/runtime-reads') res.end(JSON.stringify({ reads: runtimeReads }))
  else if (path === '/runtimes') { runtimeReads++; res.end(JSON.stringify({ replacements: { python313: 'python314', kizu025: 'kizu035' }, compatibility: [{ id: 'kizu025', label: 'Kizu 0.25.0' }], items: [{ id: 'cpp23-gcc', label: 'C++23 (GCC)' }, { id: 'cpp17', label: 'C++17 (GCC)' }, { id: 'python314', label: 'Python 3.14' }, { id: 'kizu035', label: 'Kizu 0.35.0' }, { id: 'whitespace13', label: 'Whitespace (whitespacers 1.3)' }, { id: 'text', label: 'Text (cat 9.4)' }], languages: [
    { key: 'cpp', label: 'C++', runtimes: [{ id: 'cpp17', label: 'C++17 (GCC)', language: 'cpp' }, { id: 'cpp23-gcc', label: 'C++23 (GCC)', language: 'cpp' }] },
    { key: 'kizu', label: 'Kizu', runtimes: [{ id: 'kizu035', label: 'Kizu 0.35.0', language: 'kizu' }] },
    { key: 'rust', label: 'Rust', runtimes: [{ id: 'rust2024', label: 'Rust (Edition 2024)', language: 'rust' }] },
    { key: 'python', label: 'Python', runtimes: [{ id: 'python314', label: 'Python (CPython 3.14)', language: 'python' }, { id: 'pypy311', label: 'Python (PyPy 3.11)', language: 'python' }] },
  ] })) }
  else if (path === '/featured/standings') {
    const at = new URL(req.url, 'http://localhost').searchParams.get('at')
    if (at === partialFeaturedStandings.round.scheduledAt) return res.end(JSON.stringify(partialFeaturedStandings))
    const round = featured.items.find(round => round.scheduledAt === at)
    if (!round) return res.writeHead(404).end('{}')
    res.end(JSON.stringify({ ...featuredStandings, round }))
  }
  else if (path === '/featured') res.end(JSON.stringify(featured))
  else if (path === `/contests/${watchId}`) res.end(JSON.stringify(watchContest))
  else if (path === `/contests/${watchId}/standings`) res.end(JSON.stringify([{ rank: 1, handle: 'carol', points: 0, timeMs: 0, problems: {} }]))
  else if (path === '/contests/upcoming') res.end(JSON.stringify({ items: upcomingContests() }))
  else if (path === '/contests/running') res.end(JSON.stringify({ items: runningContests() }))
  else if (path === '/contests') {
    const first = new URL(req.url, 'http://localhost').searchParams.get('offset') === '0'
    res.end(JSON.stringify({ items: first ? listedContests : olderContests, hasMore: first }))
  }
  else if (path === '/featured/schedule') res.end(JSON.stringify(featuredSchedule))
  else if (path === `/problems/${featuredProblem.id}`) res.end(JSON.stringify(featuredProblem))
  else if (path === '/tags') res.end(JSON.stringify({ items: tags }))
  else if (path === '/problems') problemList(req, res, false)
  else if (path === '/problems/dddddddd-dddd-4ddd-8ddd-dddddddddddd') res.end(JSON.stringify({
    ...problem, id: 'dddddddd-dddd-4ddd-8ddd-dddddddddddd',
    editorial: `::submission ${submission.id} 別解\n::submission 0WCfTognyye34UJm92NqYz`,
  }))
  else if (path === `/submissions/${submission.id}/embed`) res.end(JSON.stringify({
    source: submission.source, runtime: submission.runtime, verdict: 'AC', cpuTimeMs: 2, problemId: problem.id, contestId: '88888888-8888-4888-8888-888888888888',
  }))
  else if (path === `/submissions/${problem.id}/embed` && new URL(req.url, 'http://localhost').searchParams.get('editorial') === 'dddddddd-dddd-4ddd-8ddd-dddddddddddd') {
    res.end(JSON.stringify({ source: 'print("<script>")', runtime: 'python314', verdict: 'WA', cpuTimeMs: 30 }))
  }
  else if (path === `/problems/${problem.id}`) res.end(JSON.stringify(problem))
  else if (path === `/problems/${partialProblem.id}`) res.end(JSON.stringify({ ...partialProblem, contest: { id: partialContest.id, title: partialContest.title } }))
  else if (path === `/problems/${runTwiceProblem.id}`) res.end(JSON.stringify(runTwiceProblem))
  else if (path === `/contests/${runTwiceContest.id}`) res.end(JSON.stringify(runTwiceContest))
  else if (path === `/contests/${runTwiceContest.id}/problems/${runTwiceProblem.id}`) res.end(JSON.stringify({ ...runTwiceProblem, problemAuthor: runTwiceProblem.author }))
  else if (path === `/problems/${errorJudgeProblem.id}`) res.end(JSON.stringify(errorJudgeProblem))
  else if (path === `/contests/${errorJudgeContest.id}`) res.end(JSON.stringify(errorJudgeContest))
  else if (path === `/contests/${errorJudgeContest.id}/problems/${errorJudgeProblem.id}`) res.end(JSON.stringify({ ...errorJudgeProblem, problemAuthor: errorJudgeProblem.author }))
  else if (path === `/contests/${partialContest.id}`) res.end(JSON.stringify(partialContest))
  else if (path === `/contests/${partialContest.id}/standings`) res.end('[]')
  else if (path === `/contests/${partialContest.id}/problems/${partialProblem.id}`) res.end(JSON.stringify({ ...partialProblem, problemAuthor: partialProblem.author }))
  else if (path === `/contests/${partialContest.id}/problems/${problem.id}`) res.end(JSON.stringify({ ...problem, problemAuthor: problem.author }))
  else if (path === `/problems/${problem.id}/editorials`) res.end(JSON.stringify({ items: [{ problemId: problem.id, id: '77777777-7777-4777-8777-777777777777', title: '日本語 & #記事 + 共有', author: 'alice', publishedAt: '2026-09-10T00:00:00Z', isOperator: false }] }))
  else if (path === `/problems/${problem.id}/samples`) res.end(JSON.stringify({ items: [
    { name: 'sample_1', input: ' 3 5\n\n', output: '8\n' },
    { name: 'empty', input: '', output: '' },
    { name: 'large', input: '', output: 'ok\n', inputFile: { url: 'https://download.example/input', size: 100000, sha256: 'a'.repeat(64) } },
  ] }))
  else if (path === `/problems/${echoProblemId}/submissions`) res.end(JSON.stringify({ route: 'public', path, query: new URL(req.url, 'http://localhost').search }))
  else if (path === `/problems/${problem.id}/submissions`) res.end(JSON.stringify({ items: [submission], hasMore: false }))
  else if (path === `/problems/${problem.id}/submissions/${submission.id}`) res.end(JSON.stringify(submission))
  else if (path === `/contests/88888888-8888-4888-8888-888888888888/submissions/${submission.id}`) res.end(JSON.stringify({ ...submission, contestId: '88888888-8888-4888-8888-888888888888', problemIndex: 0, rejudgedAt: '2026-09-10T03:00:00Z' }))
  else if (path === '/posts') {
    const query = new URL(req.url, 'http://localhost').searchParams
    const matches = query.get('author') === 'alice' || (query.get('tag') && publicPost.tags.includes(query.get('tag')))
    res.end(JSON.stringify({ items: matches ? [publicPost] : [], nextCursor: '' }))
  }
  else if (path === '/posts/77777777-7777-4777-8777-777777777777') res.end(JSON.stringify({ id: '77777777-7777-4777-8777-777777777777', title: '日本語 & #記事 + 共有', author: 'alice', markdown: '共有する記事です。', publishedVersion: 1, updatedAt: '2026-09-10T00:00:00Z', isOperator: false, publishedAt: '2026-09-10T00:00:00Z', problems: [{ id: problem.id, title: problem.title }], tags: publicPost.tags }))
  else if (/^\/contests\/(88888888-8888-4888-8888-888888888888|99999999-9999-4999-8999-999999999999)$/.test(path)) res.end(JSON.stringify(sharedContest(path)))
  else if (/^\/contests\/(88888888-8888-4888-8888-888888888888|99999999-9999-4999-8999-999999999999)\/standings$/.test(path)) res.end('[]')
  else if (/^\/contests\/(bcbcbcbc-bcbc-4cbc-8cbc-bcbcbcbcbcbc|bdbdbdbd-bdbd-4dbd-8dbd-bdbdbdbdbdbd)(\/|$)/.test(path)) res.end(JSON.stringify({ route: 'public', path, query: new URL(req.url, 'http://localhost').search }))
  else if (path.startsWith('/contests/66666666-6666-4666-8666-666666666666/')) res.end(JSON.stringify({ route: 'public', path, query: new URL(req.url, 'http://localhost').search }))
  else if (path === `/contests/88888888-8888-4888-8888-888888888888/problems/${problem.id}` || path === `/contests/99999999-9999-4999-8999-999999999999/problems/${problem.id}`) res.end(JSON.stringify({ ...problem, problemAuthor: problem.author, favoriteCount: 3 }))
  else res.writeHead(404).end('{}')
}).listen(18080, '127.0.0.1', () => console.log('fixture API ready'))
