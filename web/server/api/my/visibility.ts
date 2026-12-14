import { visibilitySchema } from '~~/shared/types/statistics'
import { privateAPI } from '../../utils/private-api'
import { limitedJSON, privateHeaders, requireSameOrigin } from '../../utils/private-request'
import { upstream } from '../../utils/upstream'

export default defineEventHandler(async event => {
  privateHeaders(event)
  if (event.method === 'GET') return upstream(visibilitySchema, await privateAPI(event, '/my/visibility'))
  if (event.method !== 'PUT') throw createError({ statusCode: 405 })
  requireSameOrigin(event)
  const body = visibilitySchema.strict().safeParse(await limitedJSON(event, 1024))
  if (!body.success) throw createError({ statusCode: 400 })
  return upstream(visibilitySchema, await privateAPI(event, '/my/visibility', { method: 'PUT', body: body.data }))
})
