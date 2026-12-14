import { statisticsSchema } from '~~/shared/types/statistics'
import { privateAPI } from '../../utils/private-api'
import { privateHeaders } from '../../utils/private-request'
import { upstream } from '../../utils/upstream'

export default defineEventHandler(async event => {
  privateHeaders(event)
  return upstream(statisticsSchema, await privateAPI(event, '/my/statistics'))
})
