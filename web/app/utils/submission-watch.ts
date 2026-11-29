import { contestProblemTitle } from '~~/shared/types/contest'
import type { Submission } from '~~/shared/types/submission'
import { formatScore } from '~/utils/score'

// A submission whose result this browser is waiting for, with the result page to open and the time it was made.
export interface WatchedSubmission { id: string, url: string, at: number }

// The submissions made from this browser that are not judged yet, so the result can be announced on whichever page
// or tab is open by then (ADR 0047). The list is in localStorage: every tab reads it, and a reload keeps it. It holds
// one user at a time.
const storage = 'openoj-watched-submissions'
// A judgement not seen within this is given up; the list of own submissions still has it.
const kept = 60 * 60_000
const most = 20

export function watchedSubmissions(owner: string): WatchedSubmission[] {
  try {
    const saved = JSON.parse(localStorage.getItem(storage) ?? 'null') as { user?: unknown, items?: unknown } | null
    if (saved?.user !== owner || !Array.isArray(saved.items)) return []
    const since = Date.now() - kept
    return (saved.items as WatchedSubmission[]).filter(item => typeof item?.id === 'string' && typeof item.url === 'string' && item.at >= since)
  } catch { return [] }
}
function store(owner: string, items: WatchedSubmission[]) {
  try { localStorage.setItem(storage, JSON.stringify({ user: owner, items: items.slice(-most) })) }
  catch { /* Without storage nothing is waited for, and the result page still shows the result. */ }
}
export function watchSubmission(owner: string, id: string, url: string) {
  store(owner, [...watchedSubmissions(owner).filter(item => item.id !== id), { id, url, at: Date.now() }])
}
// True when the submission was still waited for, so that of several tabs only the first one announces it.
export function unwatchSubmission(owner: string, id: string) {
  const items = watchedSubmissions(owner)
  if (!items.some(item => item.id === id)) return false
  store(owner, items.filter(item => item.id !== id))
  return true
}

// The tabs of one browser share the reading: a tab reads only when none has within the interval, so the requests do
// not grow with the number of tabs. True when the read is this tab's.
const turn = 'openoj-watched-submissions-read'
function takeTurn(interval: number) {
  try {
    const now = Date.now()
    const last = Number(localStorage.getItem(turn))
    // A time in the future is another clock's leftover, not a read.
    if (last <= now && now - last < interval - 500) return false
    localStorage.setItem(turn, String(now))
  } catch { /* Without storage there is no list to read either. */ }
  return true
}
// Tabs opened together tick together, and storage alone would let each see the old time before any writes the new
// one. The lock makes looking and writing one step; a tab that finds it taken leaves the turn to its holder.
export async function takeWatchTurn(interval: number) {
  if (!navigator.locks) return takeTurn(interval)
  return await navigator.locks.request(turn, { ifAvailable: true }, lock => !!lock && takeTurn(interval))
}

// A judged submission in words: the problem as its page names it, and the verdict with the score of a partially
// scored problem.
export function submissionNotice(item: Submission) {
  const problem = item.contestId && item.problemIndex !== undefined ? contestProblemTitle(item.problemIndex, item.problemTitle) : item.problemTitle
  const verdict = item.result?.verdict ?? '完了'
  const scoring = item.result?.scoring
  return { problem, verdict, result: scoring ? `${verdict}（${formatScore(scoring.score)}点）` : verdict }
}
