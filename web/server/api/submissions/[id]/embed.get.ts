import type { Submission, SubmissionEmbed } from '~~/shared/types/submission'
import { privateAPI } from '../../../utils/private-api'
import { privateHeaders } from '../../../utils/private-request'
import { hasSession, sessionRefused } from '../../../utils/private-session'
import { publicContent } from '../../../utils/public-content'
import { routeParam, uuidPattern } from '../../../utils/route-param'

export default defineEventHandler(async (event): Promise<SubmissionEmbed> => {
  privateHeaders(event)
  const id = routeParam(event, 'id', uuidPattern)
  const { editorial } = getQuery(event)
  if (editorial !== undefined && (typeof editorial !== 'string' || !uuidPattern.test(editorial))) {
    throw createError({ statusCode: 404 })
  }
  try {
    return await publicContent(event, `/submissions/${id}/embed${editorial ? `?editorial=${editorial}` : ''}`) as SubmissionEmbed
  } catch (error) {
    // Before publication, preview through the viewer's existing access to the same problem.
    if (!editorial || !hasSession(event) || (error as { statusCode?: number }).statusCode !== 404) throw error
    let run: Submission
    try { run = await privateAPI<Submission>(event, `/my/submissions/${id}/public`) }
    catch (privateError) { throw sessionRefused(privateError) ? error : privateError }
    if (run.problemId !== editorial || run.source === undefined || run.easyTest) throw error
    return { runtime: run.runtime, source: run.source, verdict: run.result?.verdict ?? 'WJ', cpuTimeMs: run.result?.cpuTimeMs }
  }
})
