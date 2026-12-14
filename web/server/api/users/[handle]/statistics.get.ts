import { userHandle } from '~~/shared/types/profile'
import { statisticsSchema } from '~~/shared/types/statistics'
import { publicContent } from '../../../utils/public-content'
import { upstream } from '../../../utils/upstream'

export default defineEventHandler(async event => {
  const handle = getRouterParam(event, 'handle') ?? ''
  if (!userHandle.test(handle)) throw createError({ statusCode: 404 })
  return upstream(statisticsSchema, await publicContent(event, `/users/${handle}/statistics`))
})
