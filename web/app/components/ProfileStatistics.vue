<script setup lang="ts">
import type { Statistics } from '~~/shared/types/statistics'
import { shortId } from '~~/shared/utils/short-id'
import { japanDate, japanInput } from '~/utils/japan-time'
import { vDialogDismiss } from '~/utils/dialog-dismiss'

const props = defineProps<{ handle: string, own: boolean }>()
const endpoint = props.own ? '/api/my/statistics' : `/api/users/${props.handle}/statistics`
const { data, error, refresh } = useFetch<Statistics>(endpoint, { server: false, key: 'statistics:' + endpoint + ':' + props.handle })
const sections = [
  { key: 'activity', title: '活動', rows: [
    ['activeDays', '提出した日数', '日'], ['acDays', '累計AC日数', '日'], ['current', '連続AC日数', '日'],
    ['longest', '最長連続AC日数', '日'], ['bestDay', '1日最多AC', '問'],
  ] },
  { key: 'solve', title: '解答実績', rows: [
    ['solved', 'AC問題数', '問'], ['attempted', '挑戦した問題数', '問'], ['languages', 'ACした言語数', '言語'], ['highest', '最高AC難易度', ''],
  ] },
  { key: 'write', title: '作問実績', rows: [
    ['published', '公開問題数', '問'], ['received', '自作問題への提出数', '件'], ['favorites', 'お気に入り獲得数', '件'],
    ['solvers', '延べ正解者数', '人'], ['people', '正解者数（重複なし）', '人'], ['tested', 'テスター担当数', '問'],
  ] },
  { key: 'featured', title: '定期便', rows: [
    ['rounds', '参加回数', '回'], ['easy', 'Easy AC', '回'], ['hard', 'Hard AC', '回'], ['both', '両問AC', '回'],
    ['roundCurrent', '連続参加', '回'], ['roundLongest', '最長連続参加', '回'], ['new', '新作出題', '問'], ['revival', '復刻出題', '問'],
  ] },
  { key: 'contest', title: 'コンテスト', rows: [
    ['competitions', '参加回数', '回'], ['contestSolved', '延べAC問題数', '問'], ['complete', '全完回数', '回'], ['hosted', '主催回数', '回'],
  ] },
] as const
const metric = ref<{ metric: string, label: string, unit: string }>()
const rating = computed(() => data.value?.difficulty)
const difference = computed(() => rating.value ? rating.value.set - rating.value.voted : 0)
const weekday = new Intl.DateTimeFormat('ja-JP', { weekday: 'short', timeZone: 'Asia/Tokyo' })
const datedRounds = computed(() => (data.value?.rounds ?? []).map(round => {
  const date = japanInput(round.at)
  return {
    ...round, year: Number(date.slice(0, 4)), month: Number(date.slice(5, 7)),
    day: Number(date.slice(8, 10)), weekday: weekday.format(new Date(round.at)),
  }
}))
const years = computed(() => [...new Set(datedRounds.value.map(r => r.year))])
const year = ref(0)
const month = ref(0)
watch(datedRounds, items => {
  const latest = items.at(-1)
  if (latest) {
    year.value = latest.year
    month.value = latest.month
  }
}, { immediate: true })
const rounds = computed(() => datedRounds.value.filter(r => r.year === year.value && r.month === month.value))
const monthLabel = computed(() => `${year.value}年${month.value}月`)
const resultLabel: Record<string, string> = { ac: 'AC', wrong: '0点', partial: '部分点', staff: '作問・テスター', '': '未提出' }
type Problems = Statistics['problems']
const problemList = ref<Problems>([])
const selection = ref('')
const dialog = ref<HTMLDialogElement>()
function openProblems(label: string, items: Problems) {
  problemList.value = items
  selection.value = label
  dialog.value?.showModal()
}
function openDay(date: string, ids: string[]) {
  const selected = new Set(ids)
  openProblems(date + ' の活動', data.value!.problems.filter(p => selected.has(p.id)))
}
</script>
<template>
  <p v-if="error" role="alert">実績を取得できませんでした。<button class="editor-button" @click="refresh()">再試行</button></p>
  <LoadingSpinner v-else-if="!data" />
  <div v-else class="statistics">
    <header>
      <p class="muted">順位を選ぶと、項目ごとのランキングを確認できます。</p>
      <NuxtLink v-if="own" to="/my/settings?tab=visibility">公開設定</NuxtLink>
    </header>
    <section v-for="group in sections" :key="group.key" class="block">
      <ActivityCalendar v-if="group.key === 'activity' && data.historyVisible" :days="data.activity ?? []" @select="openDay" />
      <h2 v-else>{{ group.title }}</h2>
      <dl>
        <div v-for="[key, label, unit] in group.rows" :key="key">
          <dt>{{ label }}</dt>
          <dd>
            <DifficultyBadge v-if="key === 'highest' && data.values.highest" :level="data.values.highest" />
            <span v-else-if="key === 'highest'">—</span>
            <template v-else>{{ (data.values[key] ?? 0).toLocaleString('ja-JP') }}<small>{{ unit }}</small></template>
            <button v-if="data.ranks[key]" class="rank" :aria-label="`${label}ランキング ${data.ranks[key]}位`" @click="metric = { metric: key, label, unit }">
              <span aria-hidden="true">{{ ['','🥇','🥈','🥉'][data.ranks[key]!] }}</span>#{{ data.ranks[key] }}
            </button>
          </dd>
        </div>
      </dl>
      <template v-if="group.key === 'solve'">
        <p class="muted">自作問題とテスターを担当した問題は除きます。同じ問題を複数の言語でACすると、各言語に1問ずつ加わります。</p>
        <div class="charts">
          <StatisticsChart :problems="data.problems" kind="level" @select="openProblems" />
          <StatisticsChart :problems="data.problems" kind="language" @select="openProblems" />
        </div>
      </template>
      <div v-if="group.key === 'write' && data.values.published" class="charts">
        <StatisticsChart :problems="data.problems" kind="published" @select="openProblems" />
        <section>
          <h3>難易度設定の傾向</h3>
          <template v-if="rating">
            <p v-if="Math.abs(difference) < 0.05">設定と投票の平均はほぼ一致しています。</p>
            <p v-else>投票より平均 <strong>{{ Math.abs(difference).toFixed(1) }}</strong> レベル{{ difference > 0 ? '高く' : '低く' }}設定しています。</p>
            <div class="scale"><i :style="{ left: Math.min(100, Math.max(0, 50 + difference * 25)) + '%' }" /></div>
            <div class="labels"><span>−2 以下</span><span>一致</span><span>+2 以上</span></div>
            <p>設定平均 Lv.{{ rating.set.toFixed(1) }}　投票平均 Lv.{{ rating.voted.toFixed(1) }}</p>
            <p class="muted">対象 {{ rating.count }}問　平均絶対誤差 {{ rating.absolute.toFixed(1) }}</p>
          </template>
          <p v-else class="muted">作者以外から3票以上集まったレベル設定済みの問題が3問以上になると表示します。</p>
        </section>
      </div>
      <template v-if="group.key === 'featured'">
        <p class="muted">集計を終えた回が対象です。作問者とテスターは参加と連続参加に含めます。</p>
        <div v-if="years.length" class="period" role="group" aria-label="出題年月">
          <StatisticsPeriodSelect v-model:year="year" v-model:month="month" :years="years" monthly />
        </div>
        <p v-if="years.length && !rounds.length" class="muted">この月の定期便に集計済みの回はありません。</p>
        <div v-if="rounds.length" :key="monthLabel" class="content-table-scroll">
          <table class="content-table rounds" :aria-label="monthLabel + 'の定期便'">
            <thead><tr><th>出題日</th><th v-for="r in rounds" :key="r.at">
              <NuxtLink :to="{ path: '/featured/standings', query: { at: r.at } }" :aria-label="`${monthLabel}${r.day}日${r.weekday}曜日の順位表`">{{ r.day }} ({{ r.weekday }})</NuxtLink>
            </th></tr></thead>
            <tbody><tr v-for="part in (['easy','hard'] as const)" :key="part">
              <th>{{ part === 'easy' ? 'Easy' : 'Hard' }}</th>
              <td v-for="r in rounds" :key="r.at">
                <NuxtLink v-if="r[part].id" :to="'/problems/' + shortId(r[part].id)" :data-result="r[part].result">{{ resultLabel[r[part].result] }}</NuxtLink>
                <span v-else>—</span>
              </td>
            </tr></tbody>
          </table>
        </div>
      </template>
      <div v-if="group.key === 'contest' && data.contests.length" class="content-table-scroll">
        <table class="content-table">
          <thead><tr><th>開催日</th><th>コンテスト</th><th>順位</th><th>得点</th><th>AC</th></tr></thead>
          <tbody><tr v-for="c in data.contests" :key="c.id">
            <td>{{ japanDate(c.startsAt) }}</td><th><NuxtLink :to="'/contests/' + shortId(c.id)">{{ c.title }}</NuxtLink></th>
            <td>{{ c.rank }} / {{ c.participants }}</td><td>{{ c.score }}</td><td>{{ c.solved }} / {{ c.problems }}</td>
          </tr></tbody>
        </table>
      </div>
    </section>
    <StatisticsRanking v-if="metric" v-bind="metric" @close="metric = undefined" />
    <dialog v-dialog-dismiss ref="dialog" class="leave-dialog" aria-labelledby="selection">
      <header><h2 id="selection">{{ selection }}</h2><DialogCloseButton @click="dialog?.close()" /></header>
      <ul><li v-for="p in problemList" :key="p.id">
        <NuxtLink :to="'/problems/' + shortId(p.id)">{{ p.title }}</NuxtLink>
        <span v-if="p.published" class="muted">（作問）</span>
      </li></ul>
    </dialog>
  </div>
</template>
<style scoped>
.statistics { padding: 18px 0 60px; font-variant-numeric: tabular-nums; }
header { display: flex; flex-wrap: wrap; justify-content: space-between; align-items: center; gap: 8px; font-size: .875rem; }
header p, header h2 { margin: 0; }
dialog header { flex-wrap: nowrap; align-items: flex-start; }
.block { padding-block: 32px; }
.block + .block { border-top: 1px solid var(--color-line); }
dl { display: grid; grid-template-columns: repeat(auto-fit,minmax(min(100%, 210px),1fr)); gap: 20px 24px; margin-block: 22px; }
dt, p.muted { font-size: .85rem; }
dd { display: flex; align-items: baseline; gap: 4px; font-size: 1.48rem; line-height: 1.4; }
small { font-size: .78rem; font-weight: 400; }
.rank { cursor: pointer; font: inherit; font-size: .85rem; color: var(--color-accent); padding: 5px 8px; border: none; border-radius: 5px; background: var(--color-accent-soft); margin-left: 6px; }
.rank:hover { text-decoration: underline; }
.charts { display: grid; gap: 28px 48px; grid-template-columns: repeat(auto-fit,minmax(min(100%, 340px), 1fr)); margin-top: 32px; }
h3 { font-size: 1rem; font-weight: 600; }
.scale { height: 6px; background: var(--color-line); position: relative; margin: 32px 10px 8px; border-radius: 4px; }
.scale::before, .scale i { position: absolute; left: 50%; top: 50%; transform: translate(-50%,-50%); height: 16px; width: 1px; background: var(--color-muted); content: ''; }
.scale i { width: 16px; border-radius: 50%; background: var(--color-accent); }
.labels { display: flex; justify-content: space-between; font-size: .75rem; color: var(--color-muted); margin-bottom: 20px; }
.content-table-scroll { overflow-x: auto; }
.period { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; margin-top: 20px; }
.rounds { width: max-content; }
.rounds th:not(:first-child), .rounds td { text-align: center; }
.rounds th:first-child { position: sticky; left: 0; background: var(--color-paper); }
[data-result] { padding: 5px 9px; border-radius: 4px; font-size: .8rem; color: var(--color-muted); }
[data-result=ac] { background: var(--color-accent-soft); font-weight: 700; color: var(--color-accent); }
[data-result=partial] { color: light-dark(#8a5600,#ffcb73); }
[data-result=wrong] { color: light-dark(#b63232,#ffa6a6); }
[data-result=staff] { color: light-dark(#7147a5,#c9aff4); }
li { overflow-wrap: anywhere; }
@media(max-width: 520px) {
  dl { grid-template-columns: 1fr 1fr; gap: 16px 8px; }
  dd { flex-wrap: wrap; font-size: 1.18rem; }
  dt { font-size: .78rem; }
  .rank { margin-left: 0; padding: 5px; font-size: .8rem; }
}
</style>
