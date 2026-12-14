import { rankingSchema } from '~~/shared/types/statistics'
import { publicContent, publicCursor } from '../utils/public-content'
import { upstream } from '../utils/upstream'

export default defineEventHandler(async event => upstream(rankingSchema,
  await publicContent(event, '/rankings' + publicCursor(event, ['metric', 'period', 'offset']))))
