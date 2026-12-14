<script setup lang="ts">
import type { Statistics } from '~~/shared/types/statistics'
type Problem = Statistics['problems'][number]
const props = defineProps<{ problems: Problem[], kind: 'language' | 'level' | 'published' }>()
defineEmits<{ select: [label: string, problems: Problem[]] }>()
const title = { language: '言語別AC数', level: 'レベル別AC数', published: 'レベル別作問数' }
const bars = computed(() => {
  const groups = new Map<string, Problem[]>()
  if (props.kind !== 'language') {
    for (let level = 1; level <= 10; level++) groups.set('Lv.' + level, [])
  }
  for (const p of props.problems) {
    if (props.kind === 'published' ? !p.published : !p.languages.length) continue
    const keys = props.kind === 'language' ? p.languages : [p.level ? 'Lv.' + p.level : '未設定']
    for (const key of keys) {
      if (!groups.has(key)) groups.set(key, [])
      groups.get(key)!.push(p)
    }
  }
  const entries = [...groups]
  if (props.kind === 'language') entries.sort((a, b) => b[1].length - a[1].length)
  return entries
})
const maximum = computed(() => Math.max(1, ...bars.value.map(([, items]) => items.length)))
</script>
<template>
  <section>
    <h3>{{ title[kind] }}</h3>
    <p v-if="!bars.length" class="muted">まだACした問題はありません。</p>
    <button v-for="[label, items] of bars" :key="label" :disabled="!items.length" @click="$emit('select', title[kind] + ' ・ ' + label, items)">
      <DifficultyBadge v-if="kind !== 'language'" :level="Number(label.slice(3)) || null" />
      <span v-else>{{ label }}</span>
      <span class="track"><span :style="{ width: (100 * items.length / maximum) + '%' }" /></span>
      <strong>{{ items.length }}</strong>
    </button>
  </section>
</template>
<style scoped>
button { display: grid; width: 100%; grid-template-columns: 7em 1fr 3em; gap: 12px; align-items: center; min-height: 32px; padding: 2px 4px; background: none; color: inherit; border: 0; font: inherit; font-size: .84rem; text-align: left; }
button:enabled { cursor: pointer; }
button:enabled:hover { background: var(--color-accent-soft); }
strong { text-align: right; }
button:disabled strong { font-weight: 400; color: var(--color-muted); }
.track, .track span { display: block; height: 9px; border-radius: 3px; background: var(--color-surface); }
.track span { background: var(--color-accent); }
h3 { font-size: 1rem; font-weight: 600; }
</style>
