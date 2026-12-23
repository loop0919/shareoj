import { favoriteListSchema } from '~~/shared/types/favorites'
import { privateAPI } from '../../../utils/private-api'
import { privateHeaders } from '../../../utils/private-request'
import { upstream } from '../../../utils/upstream'

export default defineEventHandler(async event => {
  privateHeaders(event)
  const offset = getQuery(event).offset
  return upstream(favoriteListSchema, await privateAPI(event, `/my/favorites?offset=${encodeURIComponent(typeof offset === 'string' ? offset : '0')}`))
})
