import { z } from 'zod'
import { cognitoLogoutUrl, googleOAuthConfig } from '../../utils/google-oauth'
import { privateAPI } from '../../utils/private-api'
import { clearPrivateSession, cookieOptions, saveSession, sessionTokensSchema, hasSession, suspendedCookie } from '../../utils/private-session'
import { limitedJSON, privateHeaders, requireSameOrigin } from '../../utils/private-request'
import { upstream } from '../../utils/upstream'

const resultSchema = z.object({
  refresh_token: z.string().min(1).max(3800).optional(), access_token: z.string().optional(), expires_in: z.number().int().positive().optional(),
  challenge_name: z.string().optional(), challenge_parameters: z.record(z.string(), z.string()).optional(), session: z.string().optional(),
})

// Registration and password reset, which answer the same to anyone and sign no one in.
const accountSchemas: Record<string, z.ZodType> = {
  'signup': z.object({ confirmed: z.boolean() }),
  'confirm-signup': z.object({ confirmed: z.boolean() }),
  'resend-confirmation': z.object({ sent: z.literal(true) }),
  'forgot-password': z.object({ sent: z.literal(true) }),
  'confirm-forgot-password': z.object({ reset: z.literal(true), signedOut: z.boolean() }),
}

export default defineEventHandler(async event => {
  privateHeaders(event)
  const action = getRouterParam(event, 'action')
  if (action === 'providers' && event.method === 'GET') {
    const google = googleOAuthConfig(event)
    return { google: Boolean(google), googleCLI: Boolean(google?.clientSecret) }
  }
  if (action === 'me' && event.method === 'GET') {
    // An earlier call that ended a suspended account's session left a mark, which this answer passes on once. A session
    // signed in since is asked about instead.
    const marked = getCookie(event, suspendedCookie) !== undefined
    if (marked) deleteCookie(event, suspendedCookie, cookieOptions(event))
    if (!hasSession(event)) return marked ? { user: null, suspended: true } : { user: null }
    try { return { user: await privateAPI<{ id: string }>(event, '/auth/me', { streaming: true }) } }
    catch (error) {
      if ((error as { statusCode?: number }).statusCode !== 401) throw error
      clearPrivateSession(event)
      if ((error as { data?: { code?: string } }).data?.code !== 'account_suspended') return { user: null }
      // privateAPI has already ended the session and marked it; this answer says why, so the mark goes.
      deleteCookie(event, suspendedCookie, cookieOptions(event))
      return { user: null, suspended: true }
    }
  }
  if (!['login', 'challenge', 'logout', 'signup', 'confirm-signup', 'resend-confirmation', 'forgot-password', 'confirm-forgot-password'].includes(action ?? '') || event.method !== 'POST') throw createError({ statusCode: 404 })
  requireSameOrigin(event)
  if (action === 'logout') {
    clearPrivateSession(event)
    const logoutUrl = cognitoLogoutUrl(event, '/login')
    return logoutUrl ? { user: null, logoutUrl } : { user: null }
  }
  const body = await limitedJSON(event, 16 << 10)
  const accountSchema = accountSchemas[action ?? '']
  if (accountSchema) {
    const result = upstream(accountSchema, await privateAPI(event, `/auth/${action}`, { method: 'POST', body, headers: clientIPHeaders(event), streaming: true }))
    // The API has ended every session of the account; the one in this browser goes now instead of at its next refresh.
    if (action === 'confirm-forgot-password') clearPrivateSession(event)
    return result
  }
  const result = resultSchema.safeParse(await privateAPI(event, `/auth/${action}`, { method: 'POST', body, streaming: true }))
  if (!result.success) throw createError({ statusCode: 502 })
  const data = result.data
  if (data.challenge_name && data.session) {
    return { challengeName: data.challenge_name, challengeParameters: data.challenge_parameters ?? {}, session: data.session }
  }
  if (!data.access_token || data.access_token.length > 3800 || !data.expires_in) throw createError({ statusCode: 502 })
  const user = await privateAPI<{ id: string }>(event, '/auth/me', { token: data.access_token })
  saveSession(event, sessionTokensSchema.parse(data), true)
  return { user }
})
