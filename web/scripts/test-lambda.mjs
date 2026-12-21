import assert from 'node:assert/strict'
import { createServer } from 'node:http'
import { open, readFile, readdir, mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { pathToFileURL, fileURLToPath } from 'node:url'
import { execFileSync } from 'node:child_process'
import { createHmac } from 'node:crypto'

// Test the shipped zip outside the repository so node_modules cannot hide missing files.
const aot = process.argv.includes('--aot')
const localX64 = aot && process.arch === 'x64'
const zip = fileURLToPath(new URL(localX64 ? '../.build/web-aot-x64.zip' : '../.build/web.zip', import.meta.url))
const directory = await mkdtemp(join(tmpdir(), 'openoj-lambda-'))
execFileSync('python3', ['-m', 'zipfile', '-e', zip, directory])
const bundle = pathToFileURL(`${directory}/`)
// provided.al2023 executes bootstrap. The AOT bootstrap contains its own runtime.
const modes = JSON.parse(execFileSync('python3', ['-c', 'import json, sys, zipfile; print(json.dumps({i.filename: i.external_attr >> 16 for i in zipfile.ZipFile(sys.argv[1]).infolist()}))', zip]))
assert.equal(modes.bootstrap & 0o777, 0o755, 'bootstrap must be executable')
if (aot) assert.equal(modes['bin/bun'], undefined)
else assert.equal(modes['bin/bun'] & 0o777, 0o755, 'bin/bun must be executable')
const elf = Buffer.alloc(20)
const executable = await open(join(directory, aot ? 'bootstrap' : 'bin/bun'))
await executable.read(elf, 0, 20, 0)
await executable.close()
assert.equal(elf.subarray(0, 4).toString('hex'), '7f454c46')
assert.equal(elf.readUInt16LE(18), localX64 ? 0x3e : 0xb7, 'Wrong architecture for the Lambda executable')
process.env.NODE_ENV = 'production'
let judgeMaintenance = false
// The server keeps the runtime catalog for 15 seconds; the test moves the clock instead of waiting.
const realNow = Date.now
let clockAhead = 0
Date.now = () => realNow() + clockAhead

const api = createServer(async (req, res) => {
  res.setHeader('content-type', 'application/json')
  if (req.url === '/runtimes') {
    // Like the API, languages lists every runtime, in maintenance too, and each runtime names its language.
    const languages = [{ key: 'cpp', label: 'C++', runtimes: [{ id: 'cpp17', label: 'C++17 (GCC)', language: 'cpp' }] }]
    res.end(JSON.stringify(judgeMaintenance ? { items: [], languages, maintenance: true } : { items: [{ id: 'cpp17', label: 'C++17 (GCC)', language: 'cpp' }], languages })); return
  }
  if (['/auth/signup', '/auth/confirm-signup', '/auth/resend-confirmation', '/auth/forgot-password', '/auth/confirm-forgot-password'].includes(req.url)) {
    const chunks = []
    for await (const chunk of req) chunks.push(chunk)
    const input = JSON.parse(Buffer.concat(chunks).toString())
    if (input.email !== 'new@example.test') { res.writeHead(400).end('{}'); return }
    // The API rate-limits by this IP, so it must be API Gateway's source, signed by the proxy.
    const ip = req.headers['x-shareoj-client-ip']
    if (ip !== '203.0.113.50' || req.headers['x-shareoj-client-ip-signature'] !== createHmac('sha256', 'test-secret').update(`shareoj-client-ip:${ip}`).digest('base64')) {
      res.writeHead(400).end('{}'); return
    }
    const result = ['/auth/resend-confirmation', '/auth/forgot-password'].includes(req.url) ? { sent: true }
      : req.url === '/auth/confirm-forgot-password' ? { reset: true, signedOut: true } : { confirmed: req.url === '/auth/confirm-signup' }
    res.end(JSON.stringify({ ...result, access_token: 'must-not-reach-browser' })); return
  }
  if (req.url === '/auth/login') {
    const chunks = []
    for await (const chunk of req) chunks.push(chunk)
    const input = JSON.parse(Buffer.concat(chunks).toString())
    if (input.username !== 'alice@example.test' || input.password !== 'test-password') { res.writeHead(400).end('{}'); return }
    res.end(JSON.stringify({ access_token: 'test-access-token', id_token: 'private-id-token', refresh_token: 'private-refresh-token', expires_in: 3600 }))
    return
  }
  if (req.url === '/my/profile') { res.end(JSON.stringify({ profile: null })); return }
  if (req.url === '/auth/me') {
    if (req.headers.authorization !== 'Bearer test-access-token') { res.writeHead(401).end('{}'); return }
    res.end(JSON.stringify({ id: 'alice' })); return
  }
  if (req.url?.startsWith('/my/problems/')) {
    if (req.headers.authorization !== 'Bearer test-access-token') { res.writeHead(401).end('{}'); return }
    const chunks = []
    for await (const chunk of req) chunks.push(chunk)
    res.end(Buffer.concat(chunks)); return
  }
  if (req.url !== '/problems/11111111-1111-4111-8111-111111111111') { res.writeHead(404).end(); return }
  res.setHeader('content-type', 'application/json')
  res.end(JSON.stringify({ id: '11111111-1111-4111-8111-111111111111', title: 'A + B', markdown: '整数 $A$ と $B$ の和', author: 'alice', publishedAt: '2026-09-10T00:00:00Z', timeLimitMs: 2000, memoryLimitMb: 256 }))
})
await new Promise(resolve => api.listen(0, '127.0.0.1', resolve))
process.env.NUXT_API_BASE_URL = `http://127.0.0.1:${api.address().port}`
process.env.NUXT_PUBLIC_SITE_URL = 'https://frontend.example'
process.env.NUXT_COGNITO_DOMAIN = 'https://google-test.auth.ap-northeast-1.amazoncognito.com'
process.env.NUXT_COGNITO_CLIENT_ID = 'test-client'
process.env.NUXT_COGNITO_CLIENT_SECRET = 'test-secret'
const originalFetch = globalThis.fetch
const originalNow = Date.now
let clockOffset = 0
Date.now = () => originalNow() + clockOffset
const profileCalls = new Map()
const profileResponses = new Map([
  ['https://atcoder.jp/users/cachetest/history/json', [{ IsRated: true, NewRating: 1600 }]],
  ['https://codeforces.com/api/user.info?handles=cachetest', { status: 'OK', result: [{ rating: 1500 }] }],
  ['https://yukicoder.me/api/v1/user/id/12345', { Name: 'cache user' }],
  ['https://atcoder.jp/users/cachefailure/history/json', null],
])
let exchanges = 0
let expectedVerifier = ''
const uploadedPNG = Buffer.from('89504e470d0a1a0a0000000d4948445200000001', 'hex')
const uploadedJPEG = Buffer.from('ffd8ffe000104a46494600010100000100010000', 'hex')
const images = new Map([
  // Bun 1.4.4's Response.blob() sometimes drops the Content-Type of an image the API sent.
  ['33333333-3333-4333-8333-333333333333', { bytes: uploadedPNG, type: 'image/png', blobType: '' }],
  ['66666666-6666-4666-8666-666666666666', { bytes: uploadedJPEG, type: 'image/jpeg', blobType: 'image/jpeg' }],
  ['55555555-5555-4555-8555-555555555555', { bytes: Buffer.from('<svg onload="alert(1)">'), type: 'image/png', blobType: 'image/png' }],
  // Not an image at all: ofetch parses it, so the route never sees a Blob.
  ['77777777-7777-4777-8777-777777777777', { bytes: Buffer.from('{"error":"unexpected"}'), type: 'application/json' }],
])
globalThis.fetch = async (input, options) => {
  const image = images.get(String(input).match(/\/images\/([0-9a-f-]{36})$/)?.[1])
  if (image) {
    const response = new Response(image.bytes, { headers: { 'content-type': image.type } })
    if (image.blobType !== undefined) response.blob = async () => new Blob([image.bytes], { type: image.blobType })
    return response
  }
  if (profileResponses.has(String(input))) {
    const url = String(input)
    profileCalls.set(url, (profileCalls.get(url) ?? 0) + 1)
    await new Promise(resolve => setTimeout(resolve, 20))
    const value = profileResponses.get(url)
    return value === null ? new Response('Unavailable', { status: 503 }) : Response.json(value)
  }
  if (String(input) !== `${process.env.NUXT_COGNITO_DOMAIN}/oauth2/token`) return originalFetch(input, options)
  exchanges++
  assert.equal(new Headers(options.headers).get('authorization'), `Basic ${Buffer.from('test-client:test-secret').toString('base64')}`)
  const form = new URLSearchParams(options.body)
  assert.equal(form.get('redirect_uri'), 'https://frontend.example/auth/google/callback')
  assert.equal(form.get('code_verifier'), expectedVerifier)
  assert.equal(form.get('grant_type'), 'authorization_code')
  return Response.json({ access_token: form.get('code') === 'valid' ? 'test-access-token' : 'invalid-token', token_type: 'Bearer', expires_in: 3600 })
}
const { handler } = await import(new URL('lambda/index.mjs', bundle).href)
async function invoke(path, { method = 'GET', body, cookies, origin = 'https://frontend.example' } = {}) {
  const [pathname, query = ''] = path.split('?')
  return handler({ version: '2.0', rawPath: pathname, rawQueryString: query, queryStringParameters: Object.fromEntries(new URLSearchParams(query)), headers: { host: 'frontend.example', 'x-forwarded-proto': 'https', origin, 'content-type': 'application/json', 'X-ShareOJ-Client-IP': '198.51.100.66' }, requestContext: { http: { method, path: pathname, sourceIp: '203.0.113.50' } }, body: body ? JSON.stringify(body) : undefined, cookies, isBase64Encoded: false }, {})
}
try {
  const installer = await invoke('/install.sh')
  assert.equal(installer.statusCode, 200)
  assert.equal(Buffer.from(installer.body, installer.isBase64Encoded ? 'base64' : 'utf8').toString(),
    await readFile(new URL('../public/install.sh', import.meta.url), 'utf8'))
  // Editors fetch the schema that init and pull name in problem.toml (issue #37).
  const schema = await invoke('/schemas/problem.schema.json')
  assert.equal(schema.statusCode, 200)
  assert.match(schema.headers['content-type'], /^application\/json/)
  assert.equal(Buffer.from(schema.body, schema.isBase64Encoded ? 'base64' : 'utf8').toString(),
    await readFile(new URL('../public/schemas/problem.schema.json', import.meta.url), 'utf8'))
  for (const [path, url, expected] of [
    ['/api/ratings/atcoder?handle=cachetest', 'https://atcoder.jp/users/cachetest/history/json', { rating: 1600, unavailable: false }],
    ['/api/ratings/codeforces?handle=cachetest', 'https://codeforces.com/api/user.info?handles=cachetest', { rating: 1500, unavailable: false }],
    ['/api/accounts/yukicoder?id=12345', 'https://yukicoder.me/api/v1/user/id/12345', { name: 'cache user' }],
    ['/api/ratings/atcoder?handle=cachefailure', 'https://atcoder.jp/users/cachefailure/history/json', { rating: null, unavailable: true }],
  ]) {
    const responses = await Promise.all(Array.from({ length: 10 }, () => invoke(path)))
    for (const response of responses) {
      assert.equal(response.statusCode, 200, response.body)
      assert.deepEqual(JSON.parse(response.body), expected)
    }
    assert.equal(profileCalls.get(url), 1, 'Concurrent requests must share one upstream fetch')
    clockOffset += 299_000
    assert.deepEqual(JSON.parse((await invoke(path)).body), expected)
    assert.equal(profileCalls.get(url), 1, 'Cache must survive repeated requests within five minutes')
    clockOffset += 2000
    assert.deepEqual(JSON.parse((await invoke(path)).body), expected)
    assert.equal(profileCalls.get(url), 2, 'Expired results must be fetched again')
  }
  console.log('Profile cache coalescing, five-minute TTL, and failure caching passed')
  clockOffset = 0
  const shareImage = await invoke('/og/docs/markdown.png')
  assert.equal(shareImage.statusCode, 200)
  assert.equal(shareImage.headers['content-type'], 'image/png')
  assert.equal(shareImage.isBase64Encoded, true)
  const png = Buffer.from(shareImage.body, 'base64')
  assert.equal(png.subarray(0, 8).toString('hex'), '89504e470d0a1a0a')
  assert.equal(png.readUInt32BE(16), 1200)
  assert.equal(png.readUInt32BE(20), 630)
  const uploaded = await invoke('/api/images/33333333-3333-4333-8333-333333333333')
  assert.equal(uploaded.statusCode, 200, uploaded.body)
  assert.equal(uploaded.headers['content-type'], 'image/png')
  assert.deepEqual(Buffer.from(uploaded.body, uploaded.isBase64Encoded ? 'base64' : 'utf8'), uploadedPNG)
  const jpeg = await invoke('/api/images/66666666-6666-4666-8666-666666666666')
  assert.equal(jpeg.statusCode, 200, jpeg.body)
  assert.equal(jpeg.headers['content-type'], 'image/jpeg')
  assert.deepEqual(Buffer.from(jpeg.body, jpeg.isBase64Encoded ? 'base64' : 'utf8'), uploadedJPEG)
  assert.equal((await invoke('/api/images/55555555-5555-4555-8555-555555555555')).statusCode, 502)
  assert.equal((await invoke('/api/images/77777777-7777-4777-8777-777777777777')).statusCode, 502)
  // The route passes the languages on without the fields the pages do not use.
  const catalogLanguages = [{ key: 'cpp', label: 'C++', runtimes: [{ id: 'cpp17', label: 'C++17 (GCC)' }] }]
  const runtimes = await invoke('/api/runtimes')
  assert.equal(runtimes.statusCode, 200)
  assert.deepEqual(JSON.parse(runtimes.body), { items: [{ id: 'cpp17', label: 'C++17 (GCC)' }], languages: catalogLanguages, maintenance: false })
  assert.equal(runtimes.headers['cache-control'], 'no-store')
  judgeMaintenance = true
  // The catalog read a moment ago is still answered; maintenance shows once the 15 seconds have passed.
  assert.deepEqual(JSON.parse((await invoke('/api/runtimes')).body), { items: [{ id: 'cpp17', label: 'C++17 (GCC)' }], languages: catalogLanguages, maintenance: false })
  clockAhead += 15_000
  assert.deepEqual(JSON.parse((await invoke('/api/runtimes')).body), { items: [], languages: catalogLanguages, maintenance: true })
  const maintenancePage = await invoke('/problems/new')
  assert.equal(maintenancePage.statusCode, 200)
  assert.match(maintenancePage.body, /ジャッジ機能のメンテナンスを行っています。この期間中は提出等ができません。/)
  judgeMaintenance = false
  clockAhead += 15_000
  for (const code of ['valid', 'invalid']) {
    const start = await invoke('/auth/google')
    assert.equal(start.statusCode, 302)
    const state = new URL(start.headers.location).searchParams.get('state')
    const flowCookie = start.cookies.find(value => value.startsWith('openoj_google_flow='))
    assert.match(flowCookie, /HttpOnly/)
    assert.match(flowCookie, /Secure/)
    expectedVerifier = decodeURIComponent(flowCookie.split(';')[0].split('=')[1]).split('.')[1]
    const callback = await invoke(`/auth/google/callback?code=${code}&state=${state}`, { cookies: [flowCookie.split(';')[0]] })
    assert.equal(callback.statusCode, 303)
    assert.equal(callback.headers.location, code === 'valid' ? '/onboarding' : '/login?socialError=failed')
    assert.equal(callback.cookies.some(cookie => cookie.startsWith('openoj_access=')), code === 'valid')
    assert.ok(!callback.body.includes('test-access-token'))
  }
  assert.equal(exchanges, 2)
  console.log('Google OAuth callback: code exchange, PKCE, secret authentication, verified session and invalid-token rejection passed')
  // Page URLs carry the UUID in base62; the old form redirects permanently.
  const legacy = await invoke('/problems/11111111-1111-4111-8111-111111111111?view=editorial')
  assert.equal(legacy.statusCode, 301)
  assert.equal(legacy.headers.location, '/problems/0WCfTognyye34UJm92NqYz?view=editorial')
  const problem = await invoke('/problems/0WCfTognyye34UJm92NqYz')
  assert.equal(problem.statusCode, 200)
  assert.match(problem.body, /katex-html/)
  assert.match(problem.body, /https:\/\/frontend.example\/problems\/0WCfTognyye34UJm92NqYz/)
  const editor = await invoke('/problems/new')
  assert.equal(editor.statusCode, 200)
  assert.match(editor.body, /noindex/)
  const assets = await readdir(new URL('public/_nuxt/', bundle))
  for (const suffix of ['.js', '.css', '.woff2']) {
    const file = assets.find(name => name.endsWith(suffix))
    assert.ok(file, `Missing ${suffix} asset`)
    const result = await invoke(`/_nuxt/${file}`)
    assert.equal(result.statusCode, 200)
    assert.ok(result.body.length > 0)
    if (suffix === '.woff2') assert.equal(result.isBase64Encoded, true)
  }
  assert.equal((await invoke('/problems/missing')).statusCode, 404)
  const signupPage = await invoke('/signup')
  assert.equal(signupPage.statusCode, 200)
  assert.match(signupPage.body, /noindex/)
  for (const [action, body, expected] of [
    ['signup', { email: 'new@example.test', password: 'ValidPassword123!' }, { confirmed: false }],
    ['confirm-signup', { email: 'new@example.test', code: '123456' }, { confirmed: true }],
    ['resend-confirmation', { email: 'new@example.test' }, { sent: true }],
  ]) {
    const result = await invoke(`/api/auth/${action}`, { method: 'POST', body })
    assert.equal(result.statusCode, 200, result.body)
    assert.deepEqual(JSON.parse(result.body), expected)
    assert.ok(!result.cookies?.length)
    assert.equal(result.headers['cache-control'], 'no-store')
  }
  const resetPage = await invoke('/password-reset')
  assert.equal(resetPage.statusCode, 200)
  assert.match(resetPage.body, /noindex/)
  const forgot = await invoke('/api/auth/forgot-password', { method: 'POST', body: { email: 'new@example.test' } })
  assert.equal(forgot.statusCode, 200, forgot.body)
  assert.deepEqual(JSON.parse(forgot.body), { sent: true })
  assert.ok(!forgot.cookies?.length)
  const reset = await invoke('/api/auth/confirm-forgot-password', { method: 'POST', body: { email: 'new@example.test', code: '123456', password: 'NewPassword123!' } })
  assert.equal(reset.statusCode, 200, reset.body)
  assert.deepEqual(JSON.parse(reset.body), { reset: true, signedOut: true })
  // The reset ends every session, this browser's too, so its only cookies are the ones it removes.
  assert.ok(reset.cookies?.length && reset.cookies.every(value => /Max-Age=0/i.test(value)), String(reset.cookies))
  assert.equal(reset.headers['cache-control'], 'no-store')
  const login = await invoke('/api/auth/login', { method: 'POST', body: { username: 'alice@example.test', password: 'test-password' } })
  assert.equal(login.statusCode, 200, login.body)
  assert.deepEqual(JSON.parse(login.body), { user: { id: 'alice' } })
  const cookie = login.cookies.find(value => value.startsWith('openoj_access='))
  assert.match(cookie, /HttpOnly/i)
  assert.match(cookie, /Secure/i)
  assert.match(cookie, /SameSite=Lax/i)
  const cookies = [cookie.split(';')[0]]
  const input = { version: 0, draft: { title: 'Lambdaで保存', markdown: '本文', timeLimitMs: '2000', memoryLimitMb: '512' } }
  const path = '/api/my/problems/11111111-1111-4111-8111-111111111111'
  const saved = await invoke(path, { method: 'PUT', cookies, body: input })
  assert.equal(saved.statusCode, 200, saved.body)
  assert.deepEqual(JSON.parse(saved.body), input)
  assert.equal(saved.headers['cache-control'], 'no-store')
  assert.equal((await invoke(path, { method: 'PUT', cookies, body: input, origin: 'https://attacker.example' })).statusCode, 403)
  assert.equal((await invoke(path, { method: 'PUT', body: input })).statusCode, 401)
  // The proxy allows 3 MiB JSON requests, including the JSON envelope.
  const problemBodyLimit = 3 * 1024 * 1024
  const envelopeBytes = Buffer.byteLength(JSON.stringify({ draft: { markdown: '' } }))
  const boundaryBody = { draft: { markdown: 'x'.repeat(problemBodyLimit - envelopeBytes) } }
  assert.equal((await invoke(path, { method: 'PUT', cookies, body: boundaryBody })).statusCode, 200)
  boundaryBody.draft.markdown += 'x'
  assert.equal((await invoke(path, { method: 'PUT', cookies, body: boundaryBody })).statusCode, 413)
  console.log('Lambda signup, confirmation, resend and password reset with signed viewer IP, login, secure cookie, authenticated body forwarding, CSRF protection, SSR, API proxy, canonical URL, JS/CSS, binary fonts, and 404 passed')
} finally {
  Date.now = originalNow
  globalThis.fetch = originalFetch
  await new Promise(resolve => api.close(resolve))
  await rm(directory, { recursive: true, force: true })
}
