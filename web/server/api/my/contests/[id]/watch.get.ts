import type { WatchSubmission } from '~~/shared/types/contest'
import { privateAPI } from '../../../../utils/private-api'
import { privateHeaders } from '../../../../utils/private-request'
import { hasSession } from '../../../../utils/private-session'
import { routeParam, uuidPattern } from '../../../../utils/route-param'

export default defineEventHandler(async event => {
  privateHeaders(event)
  if (!hasSession(event)) throw createError({ statusCode: 401 })
  const base = `/my/contests/${routeParam(event, 'id', uuidPattern)}`
  const query = getQuery(event).scope === 'onsite' ? '?scope=onsite' : ''
  // Only the broadcast endpoint is open in streaming mode. Never forward the staff list.
  const rows = await privateAPI<WatchSubmission[]>(event, `${base}/watch${query}`, { streaming: true })
  return rows.map(({ author, problemIndex, verdict }) => ({ author, problemIndex, verdict }))
})
