<script setup lang="ts">
import type { ObjectDirective } from 'vue'
import { errorCode } from '~/utils/api-error'
import { contestHasScores } from '~/utils/submission-conditions'
import { formatScore } from '~/utils/score'
import { clampPage, lastPage, pageOffset } from '~/utils/pagination'
import { isOwnStanding, pinnedStanding, standingSubmissionPath } from '~/utils/standings-page'
import type { PageSize } from '~/composables/usePageSize'
import { canViewAllSubmissions, contestAuthors, contestDate, contestFreezeTime, contestProblemPath, contestProblemTitle, contestStatus, contestView, contestViews, frozenSubmissionsNote, labelIndex, ownSubmissionsLabel, problemLabel, type Standing, type StandingCell } from '~~/shared/types/contest'
import { fullId, shortId } from '~~/shared/utils/short-id'
import { streamingCode } from '~~/shared/utils/streaming-mode'
import type { Submission } from '~~/shared/types/submission'
import type { UserEditorial } from '~~/shared/types/post'
definePageMeta({ key: route => route.path })
useResponseHeader('Cache-Control').value = 'no-store'
useResponseHeader('Vary').value = 'Cookie'
const route = useRoute()
// The layout header shows the contest menu that switches these views.
const activeView = computed(() => contestView(route.query.view))
const { user, profile } = useAccount()
const { streaming } = useStreamingMode()
const { showToast } = useToast()
const id = fullId(route.params.id)
const base = `/api/contests/${encodeURIComponent(id)}`
const { data: contest, error, refresh } = await useContest(id, true)
if (error.value || !contest.value) throw createError({ statusCode: error.value?.statusCode === 404 ? 404 : 502, statusMessage: 'コンテストを取得できませんでした', fatal: true })
useSeoMeta({ title: () => `${contest.value?.title} | ShareOJ` })
// Re-read on each poll so the banner appears once the freeze starts.
const now = ref(Date.now())
const frozen = computed(() => {
  const at = contest.value?.freezeAt
  return !!at && !contest.value?.resultsFinal && (contest.value?.status === 'ended' || now.value >= Date.parse(at))
})
// Staff may switch to the table without the freeze while it hides something; everyone else always gets the frozen one.
const canSwitchStandings = computed(() => contest.value?.canViewLiveStandings === true && frozen.value)
const liveChosen = ref(false)
const showLive = computed(() => liveChosen.value && canSwitchStandings.value)
const canWatch = computed(() => contest.value?.staff || contest.value?.canWatch)
const watching = ref(false)
const showWatch = computed(() => activeView.value === 'standings' && canWatch.value && watching.value)
// 全員 or オンサイトのみ, kept in the URL and shared by the standings and the submissions (ADR 0024).
const { onsite: onsiteOnly } = useOnsiteScope(() => contest.value?.onsiteDivision === true)
const teamContest = computed(() => contest.value?.teamMode === true)
// The rows carry the view they were read for. While a switch loads, the other view's rows are hidden, so the live table
// never sits under the frozen notice (ADR 0023) nor the frozen one under the live notice, and the whole table never
// passes for the onsite one.
const requestFetch = useRequestFetch()
const { data: standingsData, error: standingsError, refresh: refreshStandings } = await useAsyncData(`contest-standings:${id}`, async (_, { signal }) => {
  const live = showLive.value, onsite = onsiteOnly.value
  const query = { ...live ? { live: '1' } : {}, ...onsite ? { scope: 'onsite' } : {} }
  return { live, onsite, rows: await requestFetch<Standing[]>(`${base}/standings`, { query, signal }) }
}, { watch: [showLive, onsiteOnly] })
const switchingStandings = computed(() => !!standingsData.value && (standingsData.value.live !== showLive.value || standingsData.value.onsite !== onsiteOnly.value))
const standings = computed(() => switchingStandings.value ? undefined : standingsData.value?.rows)
// Team contests mix team rows, which have no handle, and individuals' rows; a team's id cannot collide with a handle.
const standingKey = (row: Standing) => row.team?.id ?? row.handle
// The API returns every row and the table is split here, so the footer still counts them all (ADR 0028). The page holds
// across the refresh, and once rows drop and it is gone the last page shows instead.
const { requested: requestedPage, link: pageLink, go: goToPage, resize: resizePage } = usePageQuery()
const standingsSize = usePageSize('standings')
const standingsTotal = computed(() => standings.value?.length ?? 0)
const standingsLast = computed(() => lastPage(standingsTotal.value, standingsSize.value))
const standingsPage = computed(() => clampPage(requestedPage.value, standingsLast.value))
// The page's rows are the positions from standingsStart up to, not including, standingsEnd.
const standingsStart = computed(() => (standingsPage.value - 1) * standingsSize.value)
const standingsEnd = computed(() => Math.min(standingsStart.value + standingsSize.value, standingsTotal.value))
// The viewer's own row outside the page is added before or after it, set off by a separator (null).
const standingLines = computed(() => {
  const rows = standings.value
  if (!rows) return []
  const lines: (Standing | null)[] = rows.slice(standingsStart.value, standingsEnd.value)
  const pinned = pinnedStanding(rows, standingsStart.value, standingsEnd.value, profile.value?.handle)
  if (!pinned) return lines
  return pinned.place === 'before' ? [pinned.row, null, ...lines] : [...lines, null, pinned.row]
})
// The count and the page numbers come with the table once it has a row.
const showStandingsPages = computed(() => !standingsError.value && standingsTotal.value > 0 && !!contest.value?.problems.length)
const resizeStandings = (size: PageSize) => resizePage(standingsSize, standingsPage.value, size)
// Like the onsite switch, choosing the frozen or the live table starts over at the first page.
watch(liveChosen, () => { void goToPage(1) })
const canViewAll = computed(() => !!contest.value && canViewAllSubmissions(contest.value))
const ownLabel = computed(() => contest.value ? ownSubmissionsLabel(contest.value) : contestViews['my-submissions'])
// The two submission views share one list: the whole contest's, or the viewer's own, which is their team's in a team
// (ADR 0030). Empty means there is nothing to read. The onsite filter narrows only the whole list.
const submissionList = computed(() => {
  if (activeView.value === 'submissions') return canViewAll.value ? 'all' : ''
  if (activeView.value === 'my-submissions' && user.value) return contest.value?.team ? 'team' : 'mine'
  return ''
})
const filterSubmissions = computed(() => onsiteOnly.value && submissionList.value === 'all')
// Either list is sorted and filtered by the panel's conditions, kept in the URL beside the view and the onsite switch,
// which stay; a change drops the page number, so the list starts over at the first page. Only the whole list has a
// submitter to choose.
const { conditions: routeConditions, change: changeConditions, clear: clearConditions, query: conditionQuery, languages, scoreSort } = useSubmissionConditions({ keep: ['view', 'scope', 'live'], withUser: () => submissionList.value === 'all', withScore: label => contestHasScores(contest.value, label) })
// The panel's 問題 narrows either list to one problem, kept in ?problem= by its letter so a shared link keeps it (ADR
// 0034); the list asks for it by its ID. A letter the contest does not name narrows nothing, so it is neither shown nor
// sent.
const problemChoices = computed(() => contest.value?.problems.flatMap((p, index) => p.id ? [{ index, id: p.id, title: contestProblemTitle(index, p.title) }] : []) ?? [])
const chosenProblem = computed(() => submissionList.value ? problemChoices.value.find(choice => choice.index === labelIndex(routeConditions.value.problem)) : undefined)
const conditions = computed(() => ({ ...routeConditions.value, problem: chosenProblem.value ? problemLabel(chosenProblem.value.index) : '' }))
const problemOptions = computed(() => problemChoices.value.length ? problemChoices.value.map(choice => ({ value: problemLabel(choice.index), label: choice.title })) : undefined)
const listConditions = computed(() => {
  const { problem: _problem, ...query } = conditionQuery.value
  return query
})
// Whether a condition may be what emptied the list. The onsite switch says for itself that it is on.
const narrowed = computed(() => !!chosenProblem.value || Object.keys(listConditions.value).length > 0)
// The panel stays as the viewer left it through refreshes and changes of conditions, and starts closed on each list.
const conditionsOpen = ref(false)
const conditionsPanel = ref<{ focus: () => void }>()
watch(activeView, () => { conditionsOpen.value = false })
// The empty list's button goes with the empty list, so the focus goes to the panel's button.
function clearEmpty() {
  void clearConditions()
  conditionsPanel.value?.focus()
}
// A row names its problem as the contest does, 「A - タイトル」, and links to it; 「詳細」 opens the submission. A staff
// test of a problem no longer listed keeps the plain title.
const problemIndex = (item: Submission) => contest.value?.problems.findIndex(p => p.id === item.problemId) ?? -1
const submissions = ref<{ items: Submission[], hasMore: boolean, total: number } | null>(null)
const submissionsError = ref('')
// Streaming mode refuses the viewer's own list of a staff contest; that is told apart from a failed read.
const submissionsClosed = ref(false)
const submissionsSize = usePageSize('submissions')
const submissionsOffset = computed(() => pageOffset(requestedPage.value, submissionsSize.value))
const submissionsLast = computed(() => lastPage(submissions.value?.total ?? 0, submissionsSize.value))
const submissionsPage = computed(() => clampPage(requestedPage.value, submissionsLast.value))
const showSubmissionPages = computed(() => !!submissions.value?.items.length || submissionsPage.value > 1)
const resizeSubmissions = (size: PageSize) => resizePage(submissionsSize, submissionsPage.value, size)
// The table is busy while the list is read again, alone or with the rest of the page.
const { loading: submissionsLoading, run: requestSubmissions, invalidate: invalidateSubmissions } = useLatestRequest()
// A rejudge needs a chosen problem, which is itself a condition, so the list follows every rejudge asked for here.
const follow = useRejudgeFollow({ items: () => submissions.value?.items, narrowed: () => narrowed.value })
function loadSubmissions() {
  const list = submissionList.value
  if (!list) { invalidateSubmissions(); submissions.value = null; return Promise.resolve() }
  const query = { offset: submissionsOffset.value, limit: submissionsSize.value, ...list === 'all' ? {} : { mine: list === 'team' ? 'team' : '1' }, ...filterSubmissions.value ? { scope: 'onsite' } : {}, ...chosenProblem.value ? { problem: chosenProblem.value.id } : {}, ...listConditions.value }
  const read = follow.read(() => $fetch<{ items: Submission[], hasMore: boolean, total: number }>(`${base}/submissions`, { query }), result => {
    submissions.value = result
    submissionsError.value = ''
    submissionsClosed.value = false
    // Rows dropped since the page was opened, so it is past the end: the last page shows instead.
    const last = lastPage(result.total, submissionsSize.value)
    if (requestedPage.value > last) void goToPage(last)
  })
  return requestSubmissions(JSON.stringify([query, user.value?.id]), read.fetch, read.apply,
    error => {
      const failure = error as { data?: { code?: string, data?: { code?: string } } }
      submissionsClosed.value = failure.data?.data?.code === streamingCode || failure.data?.code === streamingCode
      submissionsError.value = submissionsClosed.value ? '' : '提出一覧を取得できませんでした。'
    })
}
// The viewer's own submission opens on its own detail page, and a teammate's on the shared one. Either way the
// breadcrumb leads back to this list.
function submissionLink(item: Submission) {
  const path = `/contests/${shortId(id)}`
  if (submissionList.value === 'all') return `${path}/submissions/${shortId(item.id)}`
  const from = submissionList.value === 'team' ? 'contest-team' : 'contest'
  return submissionList.value === 'mine' || item.author === profile.value?.handle ? `${path}/my-submissions/${shortId(item.id)}?from=${from}` : `${path}/submissions/${shortId(item.id)}?from=${from}`
}
// User editorials exist only after the end, when the problems become public.
const userEditorials = ref<UserEditorial[] | null>(null)
const userEditorialsError = ref('')
const { run: requestEditorials, invalidate: invalidateEditorials } = useLatestRequest()
function loadEditorials() {
  if (activeView.value !== 'editorials' || contest.value?.status !== 'ended') { invalidateEditorials(); userEditorials.value = null; return Promise.resolve() }
  return requestEditorials(base,
    () => $fetch<{ items: UserEditorial[] }>(`${base}/editorials`),
    result => { userEditorials.value = result.items; userEditorialsError.value = '' },
    () => { userEditorialsError.value = 'ユーザー解説を取得できませんでした。' })
}
const editorialsByProblem = computed(() => {
  const groups: Record<string, UserEditorial[]> = {}
  for (const item of userEditorials.value ?? []) (groups[item.problemId] ??= []).push(item)
  return groups
})
const updating = ref(false)
async function update() {
  if (updating.value) return
  updating.value = true
  now.value = Date.now()
  try { await Promise.all([refresh(), refreshStandings()]); await Promise.all([loadSubmissions(), loadEditorials()]) }
  finally { updating.value = false }
}
watch(() => user.value?.id, () => { invalidateSubmissions(); submissions.value = null; void update() })
// Keyed on plain values, so the route catching up with a page that is already requested does not load it again; the
// conditions keep their object while they stay the same. A change of conditions comes with the first page in one move.
// Rows of one list never show under the other's heading.
watch(submissionList, () => { invalidateSubmissions(); submissions.value = null }, { flush: 'sync' })
watch([submissionsOffset, submissionsSize, filterSubmissions, submissionList, () => chosenProblem.value?.id, listConditions], () => { void loadSubmissions() })
watch([activeView, () => contest.value?.status], () => { void loadEditorials() })
onMounted(() => { void loadSubmissions(); void loadEditorials() })
// People watch the countdown and the standings without touching the page, so only an ended contest slows down.
usePolling(update, 15000, { whileIdle: () => contest.value?.status !== 'ended' })
const freezeTime = computed(() => contest.value ? contestFreezeTime(contest.value) : '')
const frozenNote = computed(() => contest.value ? frozenSubmissionsNote(contest.value) : '')
// Setters and operators publish the frozen results after the end; the server refuses while runs are still pending.
const revealing = ref(false)
const revealError = ref('')
const standingsTitle = ref<HTMLElement>()
// A refusal no longer applies once someone else has published the results.
watch(() => contest.value?.canRevealResults, can => { if (!can) revealError.value = '' })
async function reveal() {
  if (revealing.value || !window.confirm('結果を公開します。凍結後の提出の結果が順位表に反映され、元に戻せません。よろしいですか？')) return
  revealing.value = true; revealError.value = ''
  try {
    await $fetch(`/api/my/contests/${encodeURIComponent(id)}/reveal`, { method: 'POST' })
    await Promise.all([refresh(), refreshStandings()])
    showToast('結果を公開しました')
    // The focused button is gone with the reveal, so focus moves to the heading of the table it changed.
    await nextTick()
    standingsTitle.value?.focus()
  } catch (error) {
    const code = errorCode(error)
    revealError.value = code === 'contest_results_pending' ? '判定待ちの提出が残っているため、まだ結果を公開できません。判定が終わってから、もう一度お試しください。'
      : code === 'contest_conflict' ? '終了前のコンテストと、順位表を凍結しないコンテストでは結果を公開できません。'
      : '結果を公開できませんでした。時間をおいてもう一度お試しください。'
  } finally { revealing.value = false }
}
// A cell shows the problem's score once it is above 0 (ADR 0025). Rows without score come from servers before
// partial scoring, where only an AC scored.
function cellScore(cell: StandingCell) {
  if (cell.score === undefined) return cell.acceptedAt ? String(cell.points) : ''
  return cell.score > 0 ? cell.scoreText ?? formatScore(cell.score) : ''
}
// The score links to the submission that set it, for whoever may read that submission.
const cellLink = (row: Standing, cell: StandingCell) => standingSubmissionPath(id, row, cell, { all: canViewAll.value, handle: profile.value?.handle })
// The time of the last submission that raised the score; for a full score it is when the score was reached.
function cellTime(cell: StandingCell) {
  return cell.score === undefined ? cell.acceptedAt : cell.score > 0 ? cell.scoredAt ?? cell.acceptedAt : undefined
}
// Rows are keyed by participant or team, so a cell keeps its previous value even when it moves.
// Newly mounted cells (including page and scope switches) have nothing to compare.
const vStandingFlash: ObjectDirective<HTMLTableCellElement, string | number> = {
  updated(cell, { value, oldValue }) {
    if (value === oldValue || window.matchMedia('(prefers-reduced-motion: reduce)').matches) return
    const glow = { backgroundColor: 'rgb(48 203 137 / 25%)', boxShadow: 'inset 0 0 0 2px rgb(33 173 114 / 48%)' }
    cell.animate([{ ...glow, offset: .1 }, { ...glow, offset: .3 }], 1600)
  },
}
// A poll replaces every object. Compare what the cell displays, including the pending icon.
function resultKey(cell?: StandingCell) {
  if (!cell || !(cellScore(cell) || cell.wrong || cell.pending || cell.frozen)) return ''
  return [cellScore(cell), !!cell.acceptedAt, cellTime(cell), cell.wrong, !!cell.pending, cell.frozen ?? 0].join('|')
}
// With partial scores, 「解いた」 means the full score (ADR 0025), so the footer names it.
// A problem only a teammate solved says so, since its row differs from an own AC by colour alone.
function solvedLabel(p: { partial?: boolean, solvedByTeam?: boolean }) {
  if (p.solvedByTeam) return p.partial ? 'チームが満点' : 'チームが AC 済み'
  return p.partial ? '満点' : 'AC 済み'
}
const solvedWord = computed(() => contest.value?.partialScoring ? '満点' : '正解')
const showSubmissionScore = computed(() => contest.value?.partialScoring === true || !!submissions.value?.items.some(item => item.result?.scoring))
// Narrowed to one problem, the list offers its author, testers and operators the rejudge of chosen rows, as the problem
// page's list did before ADR 0034. Only finished judgements can be rejudged, and the selection belongs to the visible page.
const { allowed: rejudgeAllowed, busy: rejudging, message: rejudgeMessage, rejudge } = useRejudge(() => chosenProblem.value?.id ?? '')
const canRejudge = computed(() => rejudgeAllowed.value && !!chosenProblem.value)
// Without the rejudge no row can be chosen, so leaving the problem drops the selection.
const { selected, selectable, rejudgeSelected } = useRejudgeSelection(() => canRejudge.value ? submissions.value?.items : undefined, follow.follows(rejudge), loadSubmissions)
// Follow rejudged rows more closely than the regular refresh.
usePolling(loadSubmissions, 3000, { enabled: () => canRejudge.value && follow.active() })
function elapsed(acceptedAt: string) { return duration(new Date(acceptedAt).getTime() - new Date(contest.value!.startsAt).getTime()) }
const problemStats = computed(() => contest.value!.problems.map(problem => {
  let submitted = 0
  let accepted = 0
  let firstAt = Infinity
  // Counted from the rows on screen, so the onsite table names the first onsite solver.
  let first: Standing[] = []
  for (const row of standings.value ?? []) {
    const score = row.problems[problem.id]
    if (!score) continue
    submitted++
    if (!score.acceptedAt) continue
    accepted++
    const at = new Date(score.acceptedAt).getTime()
    if (at < firstAt) { firstAt = at; first = [row] }
    else if (at === firstAt) first.push(row)
  }
  return { id: problem.id, submitted, accepted, first, time: accepted ? duration(firstAt - new Date(contest.value!.startsAt).getTime()) : '' }
}))
function duration(ms: number) { const seconds = Math.floor(ms / 1000); return `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, '0')}` }
useSharePreview({ enabled: () => !!contest.value, type: 'website', title: () => contest.value!.title, path: () => `/contests/${shortId(contest.value!.id)}`, description: () => contest.value!.description.slice(0, 160) })
</script>
<template>
  <div v-if="contest" class="problem-page contest-page">
    <div v-if="!showWatch" class="breadcrumb-row"><nav class="breadcrumb" aria-label="パンくずリスト"><template v-if="activeView === 'overview'"><NuxtLink to="/contests">コンテスト</NuxtLink><span aria-hidden="true">/</span><span>{{ contest.title }}</span></template><template v-else><NuxtLink :to="`/contests/${shortId(contest.id)}`">{{ contest.title }}</NuxtLink><span aria-hidden="true">/</span><span>{{ activeView === 'my-submissions' ? ownLabel : contestViews[activeView] }}</span></template></nav><TweetButton :title="contest.title" :url="`/contests/${shortId(contest.id)}`" /></div>
    <header v-if="activeView === 'overview'" class="problem-header">
      <div class="contest-heading">
        <h1>{{ contest.title }}</h1>
        <NuxtLink v-if="contest.canEdit" class="editor-button contest-edit" :to="`/my/contests/${shortId(contest.id)}`"><svg class="editor-icon" viewBox="0 0 24 24" aria-hidden="true"><path d="m15 4 5 5M4 20l4-1L20 7a2 2 0 0 0-4-4L4 15Z" /></svg>コンテストを編集</NuxtLink>
        <NuxtLink v-else-if="contest.setter" class="editor-button contest-edit" :to="`/my/contests/${shortId(contest.id)}?section=manage`"><svg class="editor-icon" viewBox="0 0 24 24" aria-hidden="true"><circle cx="9" cy="8" r="3" /><path d="M3 20a6 6 0 0 1 12 0M16 4a3 3 0 0 1 0 6M21 20a6 6 0 0 0-4-5.7" /></svg>共同作成者を管理</NuxtLink>
      </div>
      <div class="problem-summary"><div class="problem-meta muted"><span class="contest-status" :data-status="contest.status">{{ contestStatus[contest.status] }}</span><p>作成者 <template v-for="(author, index) in contestAuthors(contest)" :key="author"><span v-if="index">、</span><UserLink :handle="author" /></template></p><p v-if="contest.problemAuthors?.length">作問者 <template v-for="(author, index) in contest.problemAuthors" :key="author"><span v-if="index">、</span><UserLink :handle="author" /></template></p><p v-if="contest.testers?.length">テスター <template v-for="(tester, index) in contest.testers" :key="tester"><span v-if="index">、</span><UserLink :handle="tester" /></template></p></div></div>
      <dl class="limits contest-schedule"><div><dt>開始日時</dt><dd><time :datetime="contest.startsAt">{{ contestDate(contest.startsAt) }}</time></dd></div><div><dt>終了日時</dt><dd><time :datetime="contest.endsAt">{{ contestDate(contest.endsAt) }}</time></dd></div></dl>
      <p class="schedule-timezone muted">日時はJSTで表示しています。</p>
      <p class="contest-scoring muted">誤答ペナルティ {{ contest.penaltyMinutes }} 分<template v-if="!contest.partialScoring"> · 部分点なし</template></p>
      <p v-if="contest.freezeMinutes" class="contest-scoring muted">終了{{ contest.freezeMinutes }}分前から順位表を凍結します。</p>
      <p v-if="contest.teamMode" class="contest-scoring muted">チーム戦{{ contest.maxTeamSize ? `（1チーム${contest.maxTeamSize}人まで）` : '' }}</p>
      <p v-if="contest.onsiteDivision" class="contest-scoring muted">オンサイト参加とオープン参加の区分があります。</p>
    </header>
    <ContestParticipation v-if="!showWatch" :contest="contest" :detailed="activeView === 'overview'" @joined="value => { contest = value; refreshStandings() }" />
    <section v-if="activeView === 'overview'" id="overview" class="contest-section contest-description" aria-labelledby="overview-title">
      <h2 id="overview-title">概要</h2><ProblemMarkdown v-if="contest.description" :source="contest.description" /><p v-else class="muted">コンテストの説明はまだありません。</p>
      <p><NuxtLink to="/docs/contest-rules">ルール</NuxtLink></p>
    </section>
    <ContestSetterTools v-if="activeView === 'overview' && contest.setter && (contest.teamMode || contest.onsiteDivision)" :contest="contest" @changed="refreshStandings()" />
    <section v-if="activeView === 'clarifications' && streaming" class="contest-section clarifications" aria-labelledby="clarifications-title"><h1 id="clarifications-title">質問</h1><p class="notice">配信モード中は表示できません。</p></section>
    <ContestClarifications v-else-if="activeView === 'clarifications'" :key="user?.id ?? 'anonymous'" :contest="contest" />
    <section v-if="activeView === 'problems'" id="problems" class="contest-section" aria-labelledby="problems-title">
      <h1 id="problems-title">問題</h1>
      <p v-if="contest.status === 'scheduled'" class="notice">問題文は開始時刻に公開されます。</p>
      <div v-if="contest.problems.length" class="content-table-scroll" role="region" aria-label="コンテストの問題" tabindex="0">
        <table class="content-table content-table--cards contest-problems"><thead><tr><th scope="col">#</th><th scope="col">問題</th><th scope="col"><abbr title="実行時間制限 / メモリ制限">TL / ML</abbr></th><th scope="col">配点</th></tr></thead><tbody><tr v-for="(p, index) in contest.problems" :key="p.id || index" :class="{ solved: p.solved, 'solved-by-team': p.solvedByTeam }"><td class="lead-cell">{{ problemLabel(index) }}</td><th scope="row"><NuxtLink v-if="p.id" :to="contestProblemPath(contest.id, index)" :aria-label="p.solved ? `${p.title}（${solvedLabel(p)}）` : undefined">{{ p.title }}</NuxtLink><span v-else>???</span></th><td class="problem-limits stat-cell wide-cell" data-label="TL / ML">{{ !p.timeLimitMs ? '—' : `${Number(p.timeLimitMs) / 1000} 秒` }}・{{ !p.memoryLimitMb ? '—' : `${p.memoryLimitMb} MiB` }}</td><td class="stat-cell" data-label="配点">{{ p.points }} 点<small v-if="p.partial">部分点あり</small></td></tr></tbody></table>
      </div>
    </section>
    <section v-if="activeView === 'standings'" id="standings" class="contest-section" aria-labelledby="standings-title">
      <header class="contest-section-heading"><h1 id="standings-title" ref="standingsTitle" tabindex="-1">公式順位表</h1><div class="standings-actions"><button v-if="contest.canRevealResults" type="button" class="editor-button contest-reveal" :disabled="revealing" :aria-busy="revealing" @click="reveal">{{ revealing ? '公開中…' : '結果を公開' }}</button><RefreshButton label="今すぐ更新" :busy="updating" :disabled="updating" @click="update" /></div></header>
      <p v-if="revealError" class="notice notice-error" role="alert">{{ revealError }}</p>
      <div v-if="canSwitchStandings || contest.onsiteDivision || canWatch" class="standings-filters">
        <InlineSwitch v-if="canSwitchStandings" v-model="liveChosen">凍結なしで表示</InlineSwitch>
        <InlineSwitch v-if="contest.onsiteDivision" v-model="onsiteOnly">オンサイトのみ表示</InlineSwitch>
        <InlineSwitch v-if="canWatch" v-model="watching">最新の提出を表示</InlineSwitch>
        <NuxtLink v-if="canWatch" :to="`/contests/${shortId(id)}/watch${onsiteOnly ? '?scope=onsite' : ''}`" target="_blank">観戦用画面を別タブで開く</NuxtLink>
      </div>
      <p v-if="frozen && !showLive" class="notice">{{ freezeTime }}以降の提出の結果は、結果発表まで伏せています。</p>
      <p v-if="onsiteOnly" class="muted standings-scope-note">オンサイト参加{{ teamContest ? 'のチームと個人' : 'の人' }}だけを、振り直した順位で表示しています。小さい数字は全体の順位です。</p>
      <p v-if="standingsError" class="notice notice-error" role="alert">順位表を取得できませんでした。</p>
      <LoadingSpinner v-if="!standingsError && switchingStandings" label="順位表を読み込み中" />
      <p v-else-if="!standingsError && !standings?.length" class="contest-empty muted">{{ onsiteOnly ? 'オンサイトの参加者はまだいません。' : '参加者はまだいません。' }}</p>
      <ListToolbar v-if="showStandingsPages" :total="standingsTotal" :page="standingsPage" :size="standingsSize" unit="件" :link="pageLink" @update:size="resizeStandings" />
      <div :class="{ 'standings-with-watch': showWatch }">
      <div>
      <div v-if="!standingsError && !switchingStandings && contest.problems.length" class="content-table-scroll" role="region" aria-label="順位表のスクロール領域" tabindex="0" :aria-busy="updating">
        <table class="content-table standings-table">
          <thead><tr><th scope="col">順位</th><th scope="col">{{ teamContest ? 'チーム・個人' : 'ユーザー' }}</th><th scope="col">得点</th><th scope="col">時間</th><th v-for="(p, i) in contest.problems" :key="p.id || i" scope="col"><NuxtLink v-if="contest.status !== 'scheduled' && p.id" :to="contestProblemPath(contest.id, i)">{{ problemLabel(i) }}</NuxtLink><span v-else>{{ problemLabel(i) }}</span></th></tr></thead>
          <tbody>
            <template v-for="row in standingLines" :key="row ? standingKey(row) : '⋮'">
            <tr v-if="!row" class="standing-gap" aria-hidden="true"><td :colspan="4 + contest.problems.length">⋮</td></tr>
            <tr v-else :class="{ 'standing-mine': isOwnStanding(row, profile?.handle) }">
              <td v-standing-flash="`${row.rank}/${onsiteOnly ? row.overallRank : ''}`">{{ row.rank }}<small v-if="onsiteOnly && row.overallRank" class="standing-overall">全体 {{ row.overallRank }} 位</small></td>
              <th scope="row">
                <template v-if="row.team"><span class="standing-team">{{ row.team.name }}</span><span class="standing-members"><template v-for="(member, index) in row.team.members" :key="member"><span v-if="index">、</span><UserLink :handle="member" /></template></span></template>
                <UserLink v-else :handle="row.handle" />
                <span v-if="row.onsite && !onsiteOnly" class="standing-onsite">オンサイト</span>
                <span v-if="isOwnStanding(row, profile?.handle)" class="visually-hidden">（自分）</span>
              </th><td v-standing-flash="row.scoreText ?? row.points" class="standing-total">{{ row.scoreText ?? row.points }}</td><td v-standing-flash="duration(row.timeMs)">{{ duration(row.timeMs) }}</td>
              <td v-for="(p, i) in contest.problems" :key="p.id || i" v-standing-flash="resultKey(row.problems[p.id])">
                <template v-if="row.problems[p.id]">
                  <span class="standing-result">
                    <strong v-if="cellScore(row.problems[p.id]!)" :class="row.problems[p.id]!.acceptedAt ? 'standing-accepted' : 'standing-partial'"><NuxtLink v-if="cellLink(row, row.problems[p.id]!)" :to="cellLink(row, row.problems[p.id]!)">{{ cellScore(row.problems[p.id]!) }}<span class="visually-hidden">点の提出結果<template v-if="!row.problems[p.id]!.acceptedAt">（部分点）</template></span></NuxtLink><template v-else>{{ cellScore(row.problems[p.id]!) }}<span v-if="!row.problems[p.id]!.acceptedAt" class="visually-hidden">（部分点）</span></template></strong>
                    <span v-else-if="!row.problems[p.id]!.wrong && !row.problems[p.id]!.pending && !row.problems[p.id]!.frozen" class="muted">—</span>
                    <span v-if="row.problems[p.id]!.wrong" class="standing-wrong"><span aria-hidden="true">({{ row.problems[p.id]!.wrong }})</span><span class="visually-hidden">誤答 {{ row.problems[p.id]!.wrong }} 回</span></span>
                    <svg v-if="row.problems[p.id]!.pending" class="standing-pending" viewBox="0 0 24 24" role="img" aria-label="判定待ち"><path d="M5 3h14M5 21h14M7 3v4l5 5-5 5v4M17 3v4l-5 5 5 5v4" /></svg>
                    <span v-if="row.problems[p.id]!.frozen" class="standing-frozen"><span aria-hidden="true">?{{ row.problems[p.id]!.frozen }}</span><span class="visually-hidden">凍結後の提出 {{ row.problems[p.id]!.frozen }} 件</span></span>
                  </span>
                  <small v-if="cellTime(row.problems[p.id]!)">{{ elapsed(cellTime(row.problems[p.id]!)!) }}</small>
                </template>
                <span v-else class="muted">—</span>
              </td>
            </tr>
            </template>
          </tbody>
          <tfoot>
            <tr><th colspan="4" scope="row">{{ contest.partialScoring ? (onsiteOnly ? 'FA（初の満点・オンサイト）' : 'FA（初の満点）') : (onsiteOnly ? 'FA（初正解・オンサイト）' : 'FA（初正解）') }}</th><td v-for="(stat, i) in problemStats" :key="stat.id || i" v-standing-flash="stat.first.map(standingKey).join(',') + '/' + stat.time"><template v-if="stat.accepted"><span v-for="row in stat.first" :key="standingKey(row)" class="standing-fa"><template v-if="row.team">{{ row.team.name }}</template><UserLink v-else :handle="row.handle" /></span><small>{{ stat.time }}</small></template><span v-else class="muted">—</span></td></tr>
            <tr><th colspan="4" scope="row">{{ teamContest ? `${solvedWord}数 / 提出数（チーム・個人${onsiteOnly ? '、オンサイト' : ''}）` : `${solvedWord}者数 / 提出者数${onsiteOnly ? '（オンサイト）' : ''}` }}</th><td v-for="(stat, i) in problemStats" :key="stat.id || i" v-standing-flash="stat.accepted + '/' + stat.submitted"><span class="standing-accepted">{{ stat.accepted }}</span> / {{ stat.submitted }}</td></tr>
          </tfoot>
        </table>
      </div>
      <PageNav v-if="showStandingsPages" class="standings-pages" :page="standingsPage" :last="standingsLast" :link="pageLink" />
      </div>
      <aside v-if="showWatch" aria-label="最新の提出">
        <ContestWatch :key="String(onsiteOnly)" :id="id" :onsite="onsiteOnly" />
      </aside>
      </div>
    </section>
    <section v-if="activeView === 'submissions' || activeView === 'my-submissions'" :id="activeView" class="contest-section" :aria-labelledby="`${activeView}-title`">
      <h1 :id="`${activeView}-title`">{{ activeView === 'submissions' ? contestViews.submissions : ownLabel }}</h1>
      <p v-if="activeView === 'submissions' && !canViewAll" class="notice">提出はコンテスト終了後に公開されます。終了前はスタッフ（作成者・作問者・テスター）が閲覧できます。<template v-if="contest.team">開催中のチームの提出は「チームの提出」で確認できます。</template>{{ frozenNote }}</p>
      <p v-else-if="!submissionList" class="notice"><NuxtLink :to="{ path: '/login', query: { next: route.fullPath } }">ログイン</NuxtLink>すると、このコンテストへの自分の提出を確認できます。</p>
      <template v-else><p class="muted">{{ submissionList === 'all' ? `提出コードを閲覧できます。練習提出も掲載します。${frozenNote}` : `${chosenProblem ? 'この問題' : 'このコンテストの全問題'}への、${submissionList === 'team' ? 'チーム' : '自分'}の提出です。練習提出も掲載します。` }}</p>
      <!-- The onsite switch is shared with the standings, so it stays beside the panel's button rather than in it. -->
      <SubmissionConditions ref="conditionsPanel" v-model:open="conditionsOpen" class="submission-conditions" :conditions="conditions" :score-sort="scoreSort" :languages="languages" :with-user="submissionList === 'all'" :problems="problemOptions" @change="changeConditions" @clear="clearConditions">
        <template #bar><InlineSwitch v-if="contest.onsiteDivision && submissionList === 'all'" v-model="onsiteOnly">オンサイトのみ表示</InlineSwitch><RejudgeButton v-if="canRejudge && selected.length" :busy="rejudging" :disabled="rejudging" :aria-label="`選択した${selected.length}件の提出をリジャッジ`" @click="rejudgeSelected" /></template>
      </SubmissionConditions>
      <p v-if="rejudgeMessage" class="rejudge-message" role="status">{{ rejudgeMessage }}</p>
      <p v-if="submissionsClosed" class="notice">配信モード中は表示できません。</p>
      <p v-if="submissionsError" class="notice notice-error" role="alert">{{ submissionsError }}</p>
      <LoadingSpinner v-if="!submissions && !submissionsError && !submissionsClosed" label="提出一覧を読み込み中" />
      <template v-if="submissions"><ListToolbar v-if="showSubmissionPages" :total="submissions.total" :page="submissionsPage" :size="submissionsSize" unit="件" :link="pageLink" @update:size="resizeSubmissions" /><div v-if="!submissions.items.length && narrowed" class="contest-empty submissions-unmatched"><p class="muted">条件に合う提出はありません。</p><button type="button" class="editor-button" @click="clearEmpty">条件をすべて外す</button></div><p v-else-if="!submissions.items.length" class="contest-empty muted">提出はまだありません。</p><SubmissionTable v-else v-model:selected="selected" :items="submissions.items" :detail="submissionLink" :show-score="showSubmissionScore" :select="canRejudge" :selectable="selectable" :aria-busy="updating || submissionsLoading"><template #after-time="{ item }"><span v-if="new Date(item.createdAt) >= new Date(contest.endsAt)" class="practice-badge">練習</span></template><template #problem="{ item }"><NuxtLink v-if="problemIndex(item) >= 0" :to="contestProblemPath(contest.id, problemIndex(item))"><ContestProblemTitle :index="problemIndex(item)" :title="item.problemTitle" /></NuxtLink><template v-else>{{ item.problemTitle }}</template></template></SubmissionTable><PageNav v-if="showSubmissionPages" class="submissions-pages" :page="submissionsPage" :last="submissionsLast" :link="pageLink" /></template>
      </template>
    </section>
    <section v-if="activeView === 'editorials'" id="editorials" class="contest-section" aria-labelledby="editorials-title">
      <h1 id="editorials-title">解説</h1>
      <p v-if="contest.status !== 'ended'" class="notice">解説はコンテスト終了後に公開されます。終了前は作成者と、各問題の作者・テスターが閲覧できます。</p>
      <p v-if="userEditorialsError" class="notice notice-error" role="alert">{{ userEditorialsError }}</p>
      <LoadingSpinner v-else-if="contest.status === 'ended' && !userEditorials" label="ユーザー解説を読み込み中" />
      <div v-if="contest.problems.length" class="content-table-scroll" role="region" aria-label="解説のスクロール領域" tabindex="0">
        <table class="content-table content-table--cards contest-editorials"><thead><tr><th scope="col">#</th><th scope="col">解説</th><th v-if="contest.status === 'ended'" scope="col">ユーザー解説</th></tr></thead><tbody><tr v-for="(p, index) in contest.problems" :key="p.id || index"><td class="lead-cell">{{ problemLabel(index) }}</td><th scope="row"><NuxtLink v-if="p.hasEditorial" :to="{ path: contestProblemPath(contest.id, index), query: { view: 'editorial' } }">{{ p.title }}</NuxtLink><template v-else><span>{{ p.title || '???' }}</span><span class="editorial-state muted">{{ p.hasEditorial === false ? '未登録' : contest.status === 'ended' ? '公開待ち' : '終了後に公開' }}</span></template></th><td v-if="contest.status === 'ended'" class="line-cell" data-label="ユーザー解説"><ul v-if="editorialsByProblem[p.id]?.length" class="contest-user-editorials"><li v-for="item in editorialsByProblem[p.id]" :key="item.id"><NuxtLink :to="`/blog/${shortId(item.id)}`">{{ item.title }}</NuxtLink> <span class="muted">{{ item.author }}</span></li></ul><span v-else class="muted">—</span></td></tr></tbody></table>
      </div>
    </section>
    <section v-if="activeView === 'run'" id="run" class="contest-section" aria-labelledby="run-title">
      <h1 id="run-title">コード実行</h1>
      <CodeRunner />
    </section>
  </div>
</template>
<style scoped>
/* A submission after the end, set back like the onsite mark but without its accent. */
.practice-badge { display: inline-block; margin-inline-start: 6px; padding: 0 6px; border: 1px solid var(--color-line); border-radius: 4px; color: var(--color-muted); font-size: .6875rem; font-weight: 600; white-space: nowrap; }
/* Hallmark · component: contest standings · genre: modern-minimal · theme: existing ShareOJ tokens
 * pre-emit critique: P4 H4 E4 S5 R5 V4
 * modern-minimal · Long Document · existing problem page tokens and hierarchy */
.contest-page { padding-bottom: 64px; }
.contest-heading { display: flex; align-items: flex-start; justify-content: space-between; flex-wrap: wrap; gap: 16px 24px; margin-bottom: 20px; }
/* The contest's name sits a step above its problems' names (2rem), which share .problem-header. */
.contest-heading h1 { flex: 1 1 24rem; margin: 0; font-size: clamp(2rem, 5vw, 2.5rem); }
.contest-edit, .contest-reveal { flex-shrink: 0; min-height: 44px; padding: 8px 16px; font-weight: 600; }
.standings-actions { display: flex; flex-wrap: wrap; justify-content: flex-end; align-items: center; gap: 8px; }
.contest-status { display: inline-flex; align-items: center; min-height: 28px; padding: 2px 10px; border: 1px solid var(--color-line); border-radius: 4px; color: var(--color-muted); background: var(--color-surface); white-space: nowrap; }
.contest-status[data-status="running"] { color: var(--color-accent); background: var(--color-accent-soft); border-color: var(--color-accent); }
.contest-schedule { gap: 12px 40px; }
.contest-schedule div { flex-wrap: wrap; gap: 4px 12px; }
.schedule-timezone { margin: 8px 0 12px; }
.contest-scoring { margin: 0; }
.contest-section { padding-block: 32px; }
.contest-section > h2, .contest-section-heading { margin: 0 0 20px; }
/* Views other than the overview drop the contest header, so their section title is the page heading. */
.contest-section h1 { margin: 0 0 20px; font-size: 1.25rem; letter-spacing: normal; }
.contest-description { max-width: 52rem; }
.contest-section-heading { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 12px; }
.contest-section-heading h1 { margin: 0; }
.contest-problems tr.solved { background: var(--color-accent-soft); }
/* Sky blue: a teammate solved it, the viewer has not. */
.contest-problems tr.solved-by-team { background: light-dark(#e3f3fd, #1b3549); }
.contest-problems .problem-limits { white-space: nowrap; font-variant-numeric: tabular-nums; }
.contest-problems td:first-child, .contest-editorials td:first-child { width: 3rem; color: var(--color-muted); }
.editorial-state { margin-left: 12px; font-weight: 400; }
.contest-user-editorials { margin: 0; padding: 0; list-style: none; }
.contest-user-editorials li + li { margin-top: 6px; }
@media (min-width: 40rem) { .contest-problems thead th:last-child, .contest-problems td:last-child { text-align: right; font-variant-numeric: tabular-nums; } }
.contest-empty { margin: 0; padding-block: 24px; border-top: 1px solid var(--color-line); }
.standings-table th, .standings-table td { padding: 8px 12px; border: 1px solid var(--color-line); text-align: center; font-variant-numeric: tabular-nums; }
.standings-table thead, .standings-table tfoot, .standings-table tbody tr:nth-child(even) { background: var(--color-surface); }
.standings-table tbody th { text-align: left; }
/* After the even-row rule, so the highlight wins on any row. */
.standings-table tbody tr.standing-mine { background: var(--color-accent-soft); }
.standings-table tbody tr.standing-mine th { box-shadow: inset 4px 0 0 var(--color-accent); }
.standings-table tbody tr.standing-gap td { padding-block: 0; color: var(--color-muted); line-height: 1; }
.standings-table tfoot th { font-weight: 500; }
.standing-total { font-weight: 700; }
/* The spoken counts are absolutely positioned; anchoring them here keeps them inside the scrolling table. */
.standing-result { position: relative; display: inline-flex; align-items: center; justify-content: center; gap: 4px; }
.standing-pending { width: 16px; height: 16px; flex-shrink: 0; fill: none; stroke: currentColor; stroke-width: 1.5; stroke-linecap: round; stroke-linejoin: round; color: var(--color-muted); }
.standing-accepted, .standing-fa { color: var(--color-accent); }
/* A partial score keeps the ordinary colour; the accent marks the full score (ADR 0025). */
.standing-partial { color: var(--color-ink); }
/* A linked score keeps the colour that tells a full score from a partial one; the underline marks the link. */
.standing-result a { color: inherit; }
.standing-wrong { color: var(--color-error); }
.standings-filters { display: flex; flex-wrap: wrap; align-items: center; gap: 0 24px; margin-bottom: 8px; }
.standings-filters a { font-size: .8125rem; }
.standings-with-watch { display: grid; gap: 24px; grid-template-columns: minmax(0, 1fr) clamp(16rem, 23vw, 22rem); align-items: start; }
.standings-with-watch aside { position: sticky; top: calc(12px + var(--contest-bar-height, 0px)); max-height: calc(100dvh - 24px - var(--contest-bar-height, 0px)); overflow: auto; border: 1px solid var(--color-line); border-radius: 6px; }
.contest-section:has(.standings-with-watch) { padding-top: 16px; }
.contest-section:has(.standings-with-watch) .contest-section-heading { margin-bottom: 0; }
@media (max-width: 63.999rem) {
  .standings-with-watch { grid-template-columns: minmax(0, 1fr); }
  .standings-with-watch aside { position: static; grid-row: 1; max-height: 32dvh; }
}
.standings-pages, .submissions-pages { margin-top: 16px; }
.submission-conditions { margin-block: 8px 16px; }
.submissions-unmatched { display: flex; flex-wrap: wrap; align-items: center; gap: 8px 16px; }
.submissions-unmatched p { margin: 0; }
.rejudge-message { margin: 8px 0 0; color: var(--color-muted); font-size: .8125rem; }
.standings-scope-note { margin: 0 0 16px; font-size: .8125rem; }
.standing-team { display: block; font-weight: 600; overflow-wrap: anywhere; }
.standing-members { display: block; color: var(--color-muted); font-size: .75rem; font-weight: 400; }
.standing-onsite { display: inline-block; margin-top: 4px; padding: 0 6px; border: 1px solid var(--color-accent); border-radius: 4px; color: var(--color-accent); background: var(--color-accent-soft); font-size: .6875rem; font-weight: 600; white-space: nowrap; }
.standings-table tbody th .standing-onsite { margin-inline-start: 6px; }
.standings-table tbody th:has(.standing-team) .standing-onsite { margin-inline-start: 0; }
.standing-frozen { color: var(--color-muted); font-weight: 600; }
.standing-fa { display: block; }
.standings-table small { font-size: .75rem; }
small { display: block; color: var(--color-muted); }
@media (max-width: 39.999rem) { .contest-section-heading { flex-wrap: nowrap; } .contest-section-heading h1 { min-width: 0; } }
</style>
