<script setup lang="ts">
import type { Statistics } from '~~/shared/types/statistics'
import { japanInput } from '~/utils/japan-time'
const props = defineProps<{ days: NonNullable<Statistics['activity']> }>()
const emit = defineEmits<{ select: [date: string, ids: string[]] }>()
const byDate = computed(() => new Map(props.days.map(d => [d.date, d])))
const modes = { submitted: '提出数', first: '新規AC数', accepted: 'AC問題数', published: '公開問題数' }
const mode = ref<keyof typeof modes>('submitted')
const today = japanInput(new Date().toISOString()).slice(0, 10)
const thisYear = Number(today.slice(0, 4))
const year = ref(0)
const oldest = computed(() => Math.min(thisYear, Number(props.days[0]?.date.slice(0, 4) ?? thisYear)))
const unit = computed(() => mode.value === 'submitted' ? '件' : '問')
const cells = computed(() => {
  const end = year.value && year.value !== thisYear ? year.value + '-12-31' : today
  const day = new Date(end)
  if (year.value) day.setUTCMonth(0, 1)
  else day.setUTCDate(day.getUTCDate() - 364)
  const items = []
  for (let i = day.getUTCDay(); day.toISOString().slice(0, 10) <= end; i++, day.setUTCDate(day.getUTCDate() + 1)) {
    const date = day.toISOString().slice(0, 10)
    const d = byDate.value.get(date)
    const count = d?.[mode.value] ?? 0
    items.push({ date, count, ids: d?.problems ?? [], month: day.getUTCDate() === 1 ? day.getUTCMonth() + 1 : 0,
      column: Math.floor(i / 7) + 2, row: i % 7 + 2, label: `${date}　${modes[mode.value]} ${count}${unit.value}` })
  }
  return items
})
const scroller = ref<HTMLElement>()
onMounted(() => { if (scroller.value) scroller.value.scrollLeft = scroller.value.scrollWidth })
const total = computed(() => cells.value.reduce((sum, d) => sum + d.count, 0))
</script>
<template>
  <section>
    <header>
      <h2>活動記録</h2>
      <select v-model="mode" class="editor-button" aria-label="活動の種類">
        <option v-for="(label, key) in modes" :key="key" :value="key">{{ label }}</option>
      </select>
      <select v-model="year" class="editor-button" aria-label="活動の期間">
        <option :value="0">直近1年</option>
        <option v-for="n in thisYear - oldest + 1" :key="n" :value="thisYear - n + 1">{{ thisYear - n + 1 }}年</option>
      </select>
    </header>
    <div ref="scroller" class="scroll">
      <div class="calendar" :style="{ '--columns': cells.at(-1)!.column - 1 }">
        <span v-for="(label, i) in ['月','水','金']" :key="label" :style="{ gridColumn: 1, gridRow: i * 2 + 3 }">{{ label }}</span>
        <template v-for="cell in cells" :key="cell.date">
          <span v-if="cell.month" class="month" :style="{ gridColumn: cell.column, gridRow: 1 }">{{ cell.month }}月</span>
          <button :style="{ gridColumn: cell.column, gridRow: cell.row }" :title="cell.label" :aria-label="cell.label"
            :disabled="!cell.count" :data-strength="Math.min(4, Math.ceil(Math.log2(cell.count + 1)))"
            @click="emit('select', cell.date, cell.ids)" />
        </template>
      </div>
    </div>
    <footer>
      <span>{{ mode === 'accepted' ? '日別AC問題数の合計' : modes[mode] }} <strong>{{ total.toLocaleString('ja-JP') }}{{ unit }}</strong>（日本時間）</span>
      <span class="legend">少<i v-for="i in 5" :key="i" :data-strength="i-1" />多</span>
    </footer>
  </section>
</template>
<style scoped>
section { min-width: 0; }
.scroll { overflow-x: auto; padding: 5px 14px 5px 4px; }
.calendar { display: grid; grid-template-columns: 22px repeat(var(--columns), minmax(0, 1fr)); min-width: 760px; grid-auto-rows: max-content; gap: 3px; font-size: .74rem; color: var(--color-muted); white-space: nowrap; align-items: center; }
.calendar span { height: 12px; line-height: 1; }
.calendar .month { margin-bottom: 6px; }
header, footer, .legend { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
h2 { margin: 0 auto 0 0; }
header { margin-bottom: 16px; }
footer { justify-content: space-between; color: var(--color-muted); font-size: .82rem; margin-top: 8px; }
strong { color: var(--color-ink); }
.legend { gap: 4px; }
.legend i { width: 12px; }
[data-strength] { padding: 0; border: 0; border-radius: 3px; aspect-ratio: 1; background: var(--color-line); }
[data-strength="1"] { background: light-dark(#b5e6c6, #1e533d); }
[data-strength="2"] { background: light-dark(#68c38e, #268052); }
[data-strength="3"] { background: light-dark(#2f9962, #40b57e); }
[data-strength="4"] { background: light-dark(#10613e, #84dfaa); }
button[data-strength] { width: 100%; }
button:enabled { cursor: pointer; }
button:enabled:is(:hover,:focus-visible) { outline: 2px solid var(--color-ink); outline-offset: 1px; }
</style>
