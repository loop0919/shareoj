<script setup lang="ts">
import { contestDate } from '~~/shared/types/contest'
import { fullId, shortId } from '~~/shared/utils/short-id'
import { submissionConditionQuery } from '~/utils/submission-conditions'
definePageMeta({ key: route => String(route.params.id) })
const route = useRoute()
const config = useRuntimeConfig()
useResponseHeader('Cache-Control').value = 'no-store'
useResponseHeader('Vary').value = 'Cookie'
const { data: problem, error, refresh } = await useFetch(() => `/api/problems/${encodeURIComponent(fullId(route.params.id))}`)
if (error.value || !problem.value) throw createError({ statusCode: error.value?.statusCode === 404 ? 404 : 502, statusMessage: error.value?.statusCode === 404 ? 'Problem not found' : 'Problem service unavailable', fatal: true })
usePolling(() => problem.value?.editorialHidden ? refresh() : Promise.resolve(), 60000)
const { user, profile } = useAccount()
// The API leaves tags out during a 定期便 round. Tags can give the solution away, so each visit starts with them
// hidden until the viewer turns them on.
const showTags = ref(false)
const canEdit = computed(() => problem.value?.isPrivate || (!!user.value && !!profile.value && (
  profile.value.handle === problem.value?.author || problem.value?.testers.includes(profile.value.handle)
)))
const votes = ref({ average: problem.value.difficultyAverage, count: problem.value.difficultyVoteCount })
function updateVote(average: number | null, count: number) {
  votes.value = { average, count }
}
const showingEditorial = computed(() => route.query.view === 'editorial')
const submissionView = computed(() => route.query.view === 'my-submissions' || route.query.view === 'submissions')
// The submission lists' tabs keep the conditions of the list on screen; the viewer's own list has no submitter. The
// statement and the editorial start without them.
const { conditions: routeConditions } = useRouteSubmissionConditions(() => !!problem.value?.scoring)
const listConditions = computed(() => {
  if (!submissionView.value) return {}
  const conditions = routeConditions.value
  return submissionConditionQuery({ ...conditions, user: route.query.view === 'submissions' ? conditions.user : '', problem: '' })
})
const ownConditions = computed(() => {
  const { user: _user, ...query } = listConditions.value
  return query
})
useSeoMeta({ robots: () => problem.value?.isPrivate ? 'noindex, nofollow' : undefined })
const canonical = computed(() => new URL(`/problems/${shortId(problem.value!.id)}`, config.public.siteUrl).href)
useSeoMeta({ title: () => `${showingEditorial.value ? '解説 | ' : ''}${problem.value?.title} | ShareOJ`, description: () => (showingEditorial.value ? problem.value?.editorial : problem.value?.markdown)?.slice(0, 160), ogTitle: () => `${problem.value?.title} | ShareOJ`, ogUrl: () => canonical.value, ogType: 'article' })
useHead(() => ({ link: [{ rel: 'canonical', href: canonical.value }] }))
useSharePreview({ title: () => problem.value!.title, path: () => `/problems/${shortId(problem.value!.id)}`, description: () => problem.value!.markdown.slice(0, 160), enabled: () => !problem.value!.isPrivate })
</script>
<template>
  <div v-if="problem" class="problem-page">
    <div class="breadcrumb-row"><nav class="breadcrumb" aria-label="パンくずリスト"><NuxtLink :to="problem.isPrivate ? '/my' : '/problems'">{{ problem.isPrivate ? 'マイページ' : '問題' }}</NuxtLink><span aria-hidden="true">/</span><span>{{ problem.title }}</span></nav><TweetButton v-if="!problem.isPrivate" :title="problem.title" :url="canonical" /></div>
    <header class="problem-header">
      <h1>{{ problem.title }}</h1>
      <p v-if="problem.isPrivate" class="muted">非公開 · 作成者とテスターが閲覧・提出できます。</p>
      <div class="problem-summary">
        <div class="problem-meta muted">
          <p>作成者 <UserLink :handle="problem.author" /></p><p v-if="problem.testers?.length">テスター <template v-for="(tester, index) in problem.testers" :key="tester"><span v-if="index">、</span><UserLink :handle="tester" /></template></p>
          <p v-if="problem.contest">出題コンテスト <NuxtLink :to="`/contests/${shortId(problem.contest.id)}`">{{ problem.contest.title }}</NuxtLink></p>
          <p>難易度（作成者設定） <DifficultyBadge :level="problem.difficulty" /></p>
          <p v-if="!problem.isPrivate">難易度（投票） <strong>{{ votes.average === null ? '未投票' : `Lv.${votes.average.toFixed(1)}` }}</strong> <span>（{{ votes.count }}票）</span></p>
          <div v-if="problem.tags.length" class="problem-tags">
            <InlineSwitch v-model="showTags" :describedby="showTags ? undefined : 'problem-tags-hint'">タグを表示</InlineSwitch>
            <TagLinks v-if="showTags" :tags="problem.tags" to="/problems" />
            <span v-else id="problem-tags-hint" class="tags-hint">解法のヒントになることがあります。</span>
          </div>
        </div>
        <div v-if="!problem.isPrivate" class="problem-actions">
          <ProblemFavorite :problem-id="problem.id" :count="problem.favoriteCount" />
          <ProblemDifficultyVote :problem-id="problem.id" :average="votes.average" :count="votes.count" :distribution="problem.difficultyDistribution" @updated="updateVote" />
        </div>
      </div>
      <dl class="limits"><div><dt>実行時間制限</dt><dd>{{ problem.timeLimitMs / 1000 }} 秒</dd></div><div><dt>メモリ制限</dt><dd>{{ problem.memoryLimitMb }} MiB</dd></div></dl>
      <ProblemScoring v-if="problem.scoring" :scoring="problem.scoring" />
    </header>
    <nav class="problem-menu" aria-label="問題メニュー">
      <NuxtLink :to="`/problems/${shortId(problem.id)}`" :aria-current="showingEditorial || submissionView ? undefined : 'page'">問題文</NuxtLink>
      <NuxtLink :to="{ path: `/problems/${shortId(problem.id)}`, query: { view: 'editorial' } }" :aria-current="showingEditorial ? 'page' : undefined">解説</NuxtLink>
      <NuxtLink :to="{ path: `/problems/${shortId(problem.id)}`, query: { view: 'my-submissions', ...ownConditions } }" :aria-current="route.query.view === 'my-submissions' ? 'page' : undefined">自分の提出</NuxtLink>
      <NuxtLink :to="{ path: `/problems/${shortId(problem.id)}`, query: { view: 'submissions', ...listConditions } }" :aria-current="route.query.view === 'submissions' ? 'page' : undefined">すべての提出</NuxtLink>
      <NuxtLink v-if="canEdit" :to="{ path: '/problems/new', query: { problem: problem.id } }">作問画面へ</NuxtLink>
    </nav>
    <p v-if="problem.editorialHidden" class="notice">定期便の新作です。解説と他者の提出は{{ problem.editorialRevealAt ? contestDate(problem.editorialRevealAt) : '翌22:00' }} (JST)に公開します。<template v-if="canEdit">作成者とテスターは公開前から閲覧できます。</template></p>
    <p v-if="problem.editorialHidden && !canEdit && route.query.view === 'submissions'" class="muted">他者の提出は解禁後に閲覧できます。自分の提出と採点結果は「自分の提出」から確認できます。</p>
    <ProblemSubmissionList v-else-if="submissionView" :key="String(route.query.view)" :problem-id="problem.id" :mine="route.query.view === 'my-submissions'" :scored="!!problem.scoring" />
    <article v-else class="problem-body" aria-label="問題詳細">
      <template v-if="showingEditorial">
        <ProblemMarkdown v-if="problem.editorial" :source="problem.editorial" :editorial="problem.id" />
        <p v-else-if="problem.editorialHidden" class="muted">解説は公開待ちです。</p>
        <p v-else class="muted">解説はまだありません。</p>
        <UserEditorials v-if="!problem.isPrivate && !problem.editorialHidden" :problem-id="problem.id" />
      </template>
      <template v-else>
        <ProblemMarkdown :source="problem.markdown" />
        <ProblemJudgeNotes :problem="problem" />
        <SubmissionForm :has-samples="problem.hasSamples" :problem-id="problem.id" />
      </template>
    </article>
  </div>
</template>

<style scoped>
.problem-summary { align-items: flex-start; flex-wrap: nowrap; }
.problem-meta { flex: 1; padding-top: 8px; }
.problem-tags { display: flex; flex-wrap: wrap; align-items: center; gap: 6px 12px; margin-top: 4px; }
.tags-hint { font-size: .8125rem; }
.problem-actions { display: flex; flex-wrap: wrap; align-items: center; justify-content: flex-end; gap: 12px; max-width: 100%; margin-left: auto; }
.problem-actions :deep(.favorite-control) { margin: 0; max-width: 100%; overflow-wrap: anywhere; }
@media (max-width: 600px) { .problem-summary { flex-wrap: wrap; } .problem-meta { flex-basis: 100%; } }
</style>
