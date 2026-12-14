<script setup lang="ts">
import { vDialogDismiss } from '~/utils/dialog-dismiss'
import { japanInput } from '~/utils/japan-time'
import { pageNumbers } from '~/utils/pagination'

const props = defineProps<{ metric: string, label: string, unit: string }>()
defineEmits<{ close: [] }>()
const dialog = ref<HTMLDialogElement>()
onMounted(() => dialog.value?.showModal())
const periodic = !['longest', 'favorites', 'solvers', 'people', 'roundLongest'].includes(props.metric)
const periods = [['all', '全期間'], ['year', '年間'], ['month', '月間']] as const
const mode = ref<'all' | 'year' | 'month'>('all')
const today = japanInput(new Date().toISOString())
const thisYear = Number(today.slice(0, 4))
const year = ref(thisYear)
const month = ref(Number(today.slice(5, 7)))
const period = computed(() => mode.value === 'all' ? '' : mode.value === 'year' ? String(year.value) : `${year.value}-${String(month.value).padStart(2, '0')}`)
const page = ref(1)
watch(period, () => { page.value = 1 }, { flush: 'sync' })
const { data, status, refresh } = useFetch('/api/rankings', {
  server: false, query: computed(() => ({ metric: props.metric, period: period.value, offset: (page.value - 1) * 50 })),
})
const pages = computed(() => Math.ceil((data.value?.total ?? 0) / 50))
</script>
<template>
  <dialog v-dialog-dismiss ref="dialog" class="leave-dialog ranking" aria-labelledby="rank-title" @close="$emit('close')">
    <header><h2 id="rank-title">{{ label }}ランキング</h2><DialogCloseButton @click="dialog?.close()" /></header>
    <div v-if="periodic" class="choose">
      <button v-for="[key, name] in periods" :key="key" class="editor-button" :aria-pressed="mode === key" @click="mode = key">{{ name }}</button>
      <select v-if="mode !== 'all'" v-model="year" class="editor-button" aria-label="年">
        <option v-for="n in thisYear - 2025" :key="n" :value="thisYear + 1 - n">{{ thisYear + 1 - n }}年</option>
      </select>
      <select v-if="mode === 'month'" v-model="month" class="editor-button" aria-label="月">
        <option v-for="n in 12" :key="n" :value="n">{{ n }}月</option>
      </select>
    </div>
    <p v-if="metric === 'solved'" class="muted">初めてACした日を日本時間で集計します。</p>
    <p v-if="status === 'error'" role="alert">順位を取得できませんでした。<button class="editor-button" @click="refresh()">再試行</button></p>
    <LoadingSpinner v-else-if="status === 'pending' || !data" />
    <p v-else-if="!data.total" class="muted">この期間の記録はありません。</p>
    <template v-else>
      <div class="content-table-scroll">
      <table class="content-table">
        <thead><tr><th>順位</th><th>ユーザー</th><th>記録</th></tr></thead>
        <tbody>
          <tr v-for="(row, i) in data.items" :key="i">
            <td><span aria-hidden="true">{{ ['','🥇','🥈','🥉'][row.rank] }}</span>{{ row.rank }}位</td>
            <td><UserLink v-if="row.handle" :handle="row.handle" /><span v-else class="muted">匿名ユーザー</span></td>
            <td>{{ row.value.toLocaleString('ja-JP') }}{{ unit }}</td>
          </tr>
        </tbody>
      </table>
      </div>
      <nav v-if="pages > 1" aria-label="順位のページ">
        <button v-for="n in pageNumbers(page, pages)" :key="n" class="editor-button" :aria-current="page === n ? 'page' : undefined" @click="page = n">{{ n }}</button>
      </nav>
    </template>
  </dialog>
</template>
<style scoped>
dialog.ranking { width: min(36rem, 94vw); max-height: 85dvh; overflow: auto; }
header, .choose, nav { display: flex; gap: 6px; align-items: center; flex-wrap: wrap; margin-bottom: 16px; }
header { justify-content: space-between; flex-wrap: nowrap; align-items: flex-start; }
h2 { margin: 0; }
[aria-pressed=true], [aria-current] { color: var(--color-accent); background: var(--color-accent-soft); border-color: currentColor; }
table { width: 100%; font-variant-numeric: tabular-nums; }
td:last-child, th:last-child { text-align: right; }
td, th { white-space: nowrap; }
p { font-size: .85rem; }
</style>
