import { z } from 'zod'
import type { PublicProblem } from './problem'
import { shortId } from '../utils/short-id'
// hasEditorial is present only when the viewer may read the editorial now. False means none is registered.
// unmanaged tells setters before the start that no current setter authors or tests the problem, so saving fails.
// partial marks a partially scored problem, whose points are its full score (ADR 0025); hidden with the title.
export type ContestProblem = { id: string, points: number, title?: string, timeLimitMs?: string, memoryLimitMb?: string, solved?: boolean, solvedByTeam?: boolean, hasEditorial?: boolean, unmanaged?: boolean, partial?: boolean }
// author is the owner; authors lists every setter, owner first. staff, setter and owner describe the viewer (ADR 0022).
// excluded: the viewer is recorded as former staff of this contest; public responses always say false.
export type Contest = {
  id: string, author: string, authors?: string[], problemAuthors: string[], testers: string[], title: string, description: string,
  startsAt: string, endsAt: string, penaltyMinutes: number, version: number,
  status: 'scheduled' | 'running' | 'ended', canEdit: boolean, participating: boolean, official: boolean, canViewSubmissions: boolean,
  staff?: boolean, setter?: boolean, owner?: boolean, excluded?: boolean,
  // Standings freeze (ADR 0023): freezeAt is null without a freeze; resultsFinal is true once ended without a freeze or revealed.
  freezeMinutes?: number | null, freezeAt?: string | null, revealed?: boolean, revealedAt?: string | null, resultsFinal?: boolean,
  canViewLiveStandings?: boolean, canRevealResults?: boolean,
  // Team contests and the onsite division (ADR 0024). maxTeamSize is null without a limit of the contest's own. team is
  // the viewer's team, null for someone registered alone; onsite tells whether the viewer, or their team, is onsite.
  teamMode?: boolean, maxTeamSize?: number | null, onsiteDivision?: boolean, team?: TeamSummary | null, onsite?: boolean,
  // Whether any problem gives partial scores (ADR 0025), known before the problems are shown.
  partialScoring?: boolean,
  // The list leaves problems empty and tells how many there are.
  problemCount: number,
  problems: ContestProblem[],
}
// A team as everyone sees it in the standings; members are handles in the order they joined.
export type TeamSummary = { id: string, name: string, members: string[], onsite: boolean }
// The viewer's own team, with the join code only members see.
export type MyTeam = TeamSummary & { code: string }
// One row of the setters' list: a team, or a participant in no team (everyone in an individual contest, and those who
// joined a team contest alone). onsiteVia is empty while open.
export type Entrant = { handle: string, team: TeamSummary | null, onsite: boolean, onsiteAt: string | null, onsiteVia: 'passphrase' | 'setter' | '', createdAt: string }
// The onsite division and its passphrase, for setters only.
export type Venue = { onsiteDivision: boolean, passphrase: string | null }
// The participation body: an empty one joins alone as open, in team contests too.
export type JoinBody = { team?: { action: 'create', name: string } | { action: 'join', code: string }, onsitePassphrase?: string }
// Setters, owner first; responses from before co-setters name the owner alone.
export const contestAuthors = (contest: { author: string, authors?: string[] }) => contest.authors?.length ? contest.authors : [contest.author]
export type ContestList = { items: Contest[], hasMore: boolean }
// A contest before publication: any field may be missing until the server reports no issues.
export type ContestDraft = {
  title: string, description: string, startsAt: string | null, durationMinutes: number | null, penaltyMinutes: number | null,
  freezeMinutes?: number | null,
  teamMode?: boolean | null, maxTeamSize?: number | null, onsiteDivision?: boolean | null, onsitePassphrase?: string | null,
  problems: { id: string, points: number | null }[],
}
// problems describes the listed problems some current setter authors or tests, so co-setters see each other's titles.
// partial problems are worth their fullScore and take no points (ADR 0025).
export type DraftProblem = { id: string, title: string, author: string, issues: string[], partial?: boolean, fullScore?: number }
export type ContestDraftResult = { id: string, version: number, updatedAt: string, draft: ContestDraft, issues: string[], problems?: DraftProblem[], authors?: string[], owner?: boolean }
export type ContestDraftList = { items: { id: string, title: string, author?: string, startsAt: string | null, updatedAt: string }[], hasMore: boolean }
// A co-setter link preview; id is the draft's or contest's id, which the two share. closed: the results are final.
export type SetterInvitation = { id: string, title: string, author: string, published: boolean, joined: boolean, closed?: boolean }
// Team contests rank teams beside those who joined alone: a team's row has an empty handle and team names it, and an
// individual's row has team null. overallRank is the rank in the whole table, which differs from rank only in the onsite
// table.
// Scores (ADR 0025): score is in hundredths and scoreText its display form ("37.50", "100"); points is the whole part,
// kept for older readers. scoredAt is the last submission that raised a problem's score, acceptedAt the one that reached
// its full score.
// submissionId names the submission that set the score, made at scoredAt; servers before it leave it out.
export type StandingCell = { points: number, score?: number, scoreText?: string, wrong: number, pending: number, frozen?: number, acceptedAt?: string, scoredAt?: string, submissionId?: string }
export type Standing = {
  rank: number, overallRank?: number, handle: string, team?: TeamSummary | null, onsite?: boolean, points: number, score?: number, scoreText?: string, timeMs: number,
  problems: Record<string, StandingCell>,
}
export type WatchSubmission = { author: string, problemIndex: number, verdict: string }
// authors are the contest's setters; canReadEditorial is the server's answer for this viewer. The page reads the API's
// answer as it comes, without the defaults publicProblemSchema adds, so the fields the API leaves out when empty, false
// or hidden (omitempty) are optional here.
type OmittedWhenEmpty = 'tags' | 'difficultyDistribution' | 'testers' | 'specialJudge' | 'interactive' | 'communication' | 'runTwice' | 'ignoreCase' | 'errorJudge' | 'editorial'
export type ContestProblemDetail = Omit<PublicProblem, 'timeLimitMs' | 'memoryLimitMb' | OmittedWhenEmpty> & Partial<Pick<PublicProblem, OmittedWhenEmpty>> & { timeLimitMs: string, memoryLimitMb: string, problemAuthor: string, authors?: string[], canReadEditorial?: boolean }
export const contestStatus = { scheduled: '開催予定', running: '開催中', ended: '終了' }
export const contestViews = { overview: '概要', problems: '問題', standings: '順位表', 'my-submissions': '自分の提出', submissions: 'すべての提出', editorials: '解説', clarifications: '質問', run: 'コード実行' }
export type ContestView = keyof typeof contestViews
export function contestView(value: unknown): ContestView {
  return value === 'problems' || value === 'standings' || value === 'my-submissions' || value === 'submissions' || value === 'editorials' || value === 'clarifications' || value === 'run' ? value : 'overview'
}
// A team member's own list holds the team's submissions (ADR 0024), so it goes by the team's name.
export function ownSubmissionsLabel(contest: Pick<Contest, 'team'>) {
  return contest.team ? 'チームの提出' : '自分の提出'
}
// While the contest runs, a team member sees the team's submissions in the own list, so the whole list stays closed to
// them as to everyone outside the staff (ADR 0030).
export function canViewAllSubmissions(contest: Pick<Contest, 'canViewSubmissions' | 'team' | 'status'>) {
  return contest.canViewSubmissions && !(contest.team && contest.status === 'running')
}
export function contestDate(value: string) {
  return new Intl.DateTimeFormat('ja-JP', { dateStyle: 'medium', timeStyle: 'short', timeZone: 'Asia/Tokyo' }).format(new Date(value))
}
// The time left until a moment, in its largest whole unit; empty within the last minute.
function timeLeft(until: string, now: number) {
  const minutes = Math.floor((new Date(until).getTime() - now) / 60_000)
  if (minutes < 1) return ''
  if (minutes < 60) return `${minutes}分`
  if (minutes < 24 * 60) return `${Math.floor(minutes / 60)}時間`
  return `${Math.floor(minutes / (24 * 60))}日`
}
// The time left until a contest starts.
export function contestCountdown(startsAt: string, now: number) {
  const left = timeLeft(startsAt, now)
  return left ? `あと${left}` : 'まもなく'
}
// The time left until a running contest ends.
export function contestRemaining(endsAt: string, now: number) {
  const left = timeLeft(endsAt, now)
  return left ? `残り${left}` : 'まもなく終了'
}
// When the standings freeze starts, in Japan. A contest that crosses midnight there shows the date as well, since the
// time alone could mean either day.
export function contestFreezeTime(contest: Pick<Contest, 'startsAt' | 'endsAt' | 'freezeAt'>) {
  if (!contest.freezeAt) return ''
  const day = (value: string) => new Intl.DateTimeFormat('ja-JP', { dateStyle: 'short', timeZone: 'Asia/Tokyo' }).format(new Date(value))
  const date = day(contest.startsAt) !== day(contest.endsAt) ? { month: 'long', day: 'numeric' } as const : {}
  return new Intl.DateTimeFormat('ja-JP', { ...date, hour: '2-digit', minute: '2-digit', timeZone: 'Asia/Tokyo' }).format(new Date(contest.freezeAt))
}
// Others do not see the frozen submissions until the results are published (ADR 0023); empty when nothing is hidden.
// Teammates see them too (ADR 0024).
export function frozenSubmissionsNote(contest: Pick<Contest, 'startsAt' | 'endsAt' | 'freezeAt' | 'resultsFinal' | 'teamMode'>) {
  const viewers = contest.teamMode ? '本人とチームメイト、スタッフ' : '本人とスタッフ'
  return contest.freezeAt && !contest.resultsFinal ? `${contestFreezeTime(contest)}以降の提出は、結果の公開まで${viewers}だけが見られます。` : ''
}
// A, B, …, Z, AA, AB, … in contest order.
export function problemLabel(index: number): string {
  return index < 26 ? String.fromCharCode(65 + index) : problemLabel(Math.floor(index / 26) - 1) + problemLabel(index % 26)
}
// The inverse of problemLabel; -1 for anything it never produces.
export function labelIndex(label: unknown) {
  if (typeof label !== 'string' || !/^[A-Z]{1,3}$/.test(label)) return -1
  let index = 0
  for (const char of label) index = index * 26 + char.charCodeAt(0) - 64
  return index - 1
}
export const contestProblemPath = (contestId: string, index: number) => `/contests/${shortId(contestId)}/${problemLabel(index)}`
// A contest problem's name as the contest shows it, such as 「A - タイトル」.
export const contestProblemTitle = (index: number, title = '') => `${problemLabel(index)} - ${title}`
// The contest's list of submissions, narrowed to one problem when its index is given (ADR 0034).
export function contestSubmissionsPath(contestId: string, view: 'submissions' | 'my-submissions', index?: number) {
  return `/contests/${shortId(contestId)}?view=${view}${index === undefined || index < 0 ? '' : `&problem=${problemLabel(index)}`}`
}

export const contestScheduleSchema = z.object({
  items: z.array(z.object({ id: z.string().uuid(), title: z.string(), startsAt: z.string().datetime({ offset: true }), endsAt: z.string().datetime({ offset: true }) })),
})
export type ScheduledContest = z.infer<typeof contestScheduleSchema>['items'][number]
