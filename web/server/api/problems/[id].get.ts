import { publicProblemSchema } from '~~/shared/types/problem'
import { publicContent } from '../../utils/public-content'
import { accountProblemSchema } from '~~/shared/types/account-problems'
import { privateAPI } from '../../utils/private-api'
import { hasSession } from '../../utils/private-session'
import { privateHeaders } from '../../utils/private-request'
import { uuidPattern } from '../../utils/route-param'
export default defineEventHandler(async event => {
  privateHeaders(event)
  const id = getRouterParam(event, 'id') ?? ''
  if (!uuidPattern.test(id)) throw createError({ statusCode: 404 })
  let content: unknown
  try { content = await publicContent(event, `/problems/${id}`) }
  catch (error) {
    if ((error as { statusCode?: number }).statusCode !== 404 || !hasSession(event)) throw error
    let saved: unknown
    try { saved = await privateAPI(event, `/my/problems/${id}`) }
    catch (privateError) {
      if ([401, 403, 404].includes((privateError as { statusCode?: number }).statusCode ?? 0)) throw error
      throw privateError
    }
    const parsed = accountProblemSchema.safeParse(saved)
    if (!parsed.success || parsed.data.id !== id) throw createError({ statusCode: 502 })
    const { draft } = parsed.data
    return {
      id, editorialHidden: false, editorialRevealAt: undefined as string | undefined, difficultyDistribution: Array<number>(10).fill(0), difficultyAverage: null, difficultyVoteCount: 0, difficulty: draft.difficulty, favoriteCount: 0, title: draft.title.trim() || '無題の問題', markdown: draft.markdown, editorial: draft.editorial, tags: draft.tags,
      timeLimitMs: Number(draft.timeLimitMs), memoryLimitMb: Number(draft.memoryLimitMb),
      hasSamples: draft.testCases.some(test => test.isSample), author: parsed.data.author, testers: parsed.data.testers, isPrivate: true, specialJudge: draft.checker !== null, interactive: draft.interactor !== null, communication: draft.interactor?.protocol === 'communication', runTwice: draft.runTwice !== null,
      ignoreCase: draft.ignoreCase,
      // Like the public problem, readers learn the kind and ε of the error judge, never the margin.
      errorJudge: draft.errorJudge ? { mode: draft.errorJudge.mode, epsilon: draft.errorJudge.epsilon } : null,
      // Like the public problem, readers learn the points, never the mode or the aggregator (ADR 0025).
      scoring: draft.scoring ? { fullScore: draft.scoring.groups.reduce((total, group) => total + group.points, 0), groups: draft.scoring.groups.map(({ name, points }) => ({ name, points })) } : undefined,
    }
  }
  const result = publicProblemSchema.safeParse(content)
  if (!result.success || result.data.id !== id) throw createError({ statusCode: 502 })
  // The author and testers read a featured editorial before it unlocks.
  if (result.data.editorialHidden && hasSession(event)) {
    let staff: unknown
    try { staff = await privateAPI(event, `/my/problems/${id}/publication`) }
    catch (error) {
      if (![401, 403, 404].includes((error as { statusCode?: number }).statusCode ?? 0)) throw error
      return { ...result.data, isPrivate: false }
    }
    const parsed = publicProblemSchema.safeParse(staff)
    if (!parsed.success || parsed.data.id !== id) throw createError({ statusCode: 502 })
    return { ...parsed.data, isPrivate: false }
  }
  return { ...result.data, isPrivate: false }
})
