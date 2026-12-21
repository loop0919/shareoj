<script setup lang="ts">
import type { SubmissionEmbed } from '~~/shared/types/submission'
import { shortId } from '~~/shared/utils/short-id'
import { renderCode } from '~/utils/problem-markdown'
import { codeLanguage } from '~/utils/runtime-language'
import { runtimeLabel } from '~/utils/runtime-label'
import { executionTime } from '~/utils/submission-usage'

const props = defineProps<{ id: string, title: string, editorial?: string }>()
const fold = ref<HTMLDetailsElement>()
const open = ref(false)
const item = shallowRef<SubmissionEmbed>()
const error = ref('')
const siteUrl = useRuntimeConfig().public.siteUrl
const detail = computed(() => {
  const run = item.value
  if (!run?.problemId) return
  const path = run.contestId ? `/contests/${shortId(run.contestId)}` : `/problems/${shortId(run.problemId)}`
  return `${path}/submissions/${shortId(props.id)}`
})
const detailUrl = computed(() => detail.value && new URL(detail.value, siteUrl).href)
const code = computed(() => item.value ? renderCode(item.value.source, codeLanguage(item.value.runtime)) : '')

const controller = new AbortController()
async function load() {
  error.value = ''
  try {
    item.value = await $fetch<SubmissionEmbed>(`/api/submissions/${props.id}/embed`, {
      query: { editorial: props.editorial }, signal: controller.signal, retry: 0,
    })
  } catch (e) {
    error.value = (e as { statusCode?: number }).statusCode === 404
      ? '提出が見つからないか、まだ公開されていません。'
      : '提出を取得できませんでした。'
  }
}
// Long articles and nested folds need only the submissions near the viewport.
let observer: IntersectionObserver | undefined
onMounted(() => {
  observer = new IntersectionObserver(entries => {
    if (!entries.some(entry => entry.isIntersecting)) return
    observer?.disconnect()
    void load()
  }, { rootMargin: '300px' })
  observer.observe(fold.value!)
})
onBeforeUnmount(() => {
  observer?.disconnect()
  controller.abort()
})
</script>

<template>
  <details ref="fold" @toggle="open = !!fold?.open">
    <summary>
      {{ title }}<template v-if="item">（{{ runtimeLabel(item.runtime) }}<template v-if="item.cpuTimeMs != null">、{{ executionTime(item.cpuTimeMs) }}</template>）
        <span class="verdict-badge" :data-verdict="item.verdict">{{ item.verdict }}</span>
        <a v-if="detail" :href="detail" target="_blank" rel="noopener noreferrer" @click.stop>提出詳細 ↗</a>
      </template>
      <span v-else class="muted">{{ error || '読み込み中…' }}</span>
    </summary>
    <button v-if="error" type="button" class="editor-button" @click="load">再取得</button>
    <template v-if="open && item">
      <div v-html="code" />
      <p v-if="detailUrl" class="submission-url">提出URL <a :href="detailUrl" target="_blank" rel="noopener noreferrer">{{ detailUrl }}</a></p>
    </template>
  </details>
</template>

<style scoped>
summary { overflow-wrap: anywhere; }
summary a, summary .muted { margin-inline-start: .6em; font-weight: normal; font-size: .9em; }
summary a { white-space: nowrap; }
.submission-url { font-size: .875rem; overflow-wrap: anywhere; }
</style>
