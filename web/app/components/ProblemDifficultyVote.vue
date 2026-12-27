<script setup lang="ts">
import { shortId } from '~~/shared/utils/short-id'
const props = defineProps<{ problemId: string, average: number | null, count: number, distribution?: number[], contestPath?: string, hideResults?: boolean }>()
const emit = defineEmits<{ updated: [average: number | null, count: number] }>()
const dialog = ref<HTMLDialogElement>()
const selectionKey = ref(0)
const distributionDetails = ref<HTMLDetailsElement>()
function open() {
  if (distributionDetails.value) distributionDetails.value.open = false
  selectionKey.value++
  selected.value = voted.value
  message.value = ''
  dialog.value?.showModal()
  if (!ready.value && !loading.value && !error.value) void load()
}
const { user } = useAccount()
const average = ref(props.average)
const count = ref(props.count)
const distribution = ref(props.distribution ?? [])
// The contest page fetches the public totals again when the contest ends.
watch(() => props.distribution, value => {
  average.value = props.average
  count.value = props.count
  distribution.value = value ?? []
})
const largestCount = computed(() => Math.max(1, ...distribution.value))
const selected = ref<number | null>(null)
const voted = ref<number | null>(null)
const loading = ref(false)
const ready = ref(false)
const error = ref('')
const message = ref('')
let requestVersion = 0
async function load() {
  const version = ++requestVersion
  ready.value = false
  error.value = ''; message.value = ''
  selected.value = null; voted.value = null
  average.value = props.average; count.value = props.count
  distribution.value = props.distribution ?? []
  // Avoid an extra request per contestant when everyone opens the problem at the start.
  if (!user.value || (props.contestPath && !dialog.value?.open)) { loading.value = false; return }
  loading.value = true
  try {
    const result = await $fetch(`/api/my/difficulty-votes/${props.problemId}`)
    if (version !== requestVersion) return
    selected.value = voted.value = result.difficulty
    average.value = result.difficultyAverage; count.value = result.difficultyVoteCount
    distribution.value = result.difficultyDistribution
    emit('updated', average.value, count.value)
    ready.value = true
  } catch { if (version === requestVersion) error.value = '難易度の投票を取得できませんでした。' }
  finally { if (version === requestVersion) loading.value = false }
}
async function save(remove = false) {
  if (!ready.value || loading.value || (!remove && selected.value === null)) return
  const version = requestVersion
  loading.value = true; error.value = ''; message.value = ''
  try {
    const result = await $fetch(`/api/my/difficulty-votes/${props.problemId}`, {
      method: remove ? 'DELETE' : 'PUT', body: remove ? undefined : { difficulty: selected.value },
    })
    if (version !== requestVersion) return
    selected.value = voted.value = result.difficulty
    average.value = result.difficultyAverage; count.value = result.difficultyVoteCount
    distribution.value = result.difficultyDistribution
    emit('updated', average.value, count.value)
    dialog.value?.close()
    message.value = remove ? '投票を取り消しました。' : '投票を保存しました。'
  } catch { if (version === requestVersion) error.value = '投票を保存できませんでした。もう一度お試しください。' }
  finally { if (version === requestVersion) loading.value = false }
}
watch(() => [user.value?.id, props.problemId], ([owner, id], [previousOwner, previousId]) => {
  if ((previousOwner && owner !== previousOwner) || id !== previousId) dialog.value?.close()
  void load()
})
onMounted(load)
onBeforeUnmount(() => { requestVersion++ })
</script>
<template>
  <div class="difficulty-vote">
    <button type="button" class="editor-button vote-button" aria-haspopup="dialog" @click="open"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 20V14M10 20V9M16 20V4M22 20H2" /></svg>難易度評価</button>
    <span class="sr-only" role="status">{{ message }}</span>
    <Teleport to="body">
      <dialog ref="dialog" class="difficulty-dialog" aria-labelledby="difficulty-vote-title" @cancel="loading && $event.preventDefault()">
        <header>
          <h2 id="difficulty-vote-title">難易度評価</h2>
          <button type="button" class="editor-button close-button" aria-label="閉じる" :disabled="loading" @click="dialog?.close()"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="m6 6 12 12M18 6 6 18" /></svg></button>
        </header>
        <p class="muted">難易度を1〜10段階で評価できます。投票はあとから変更・取り消しできます。</p>
        <p v-if="hideResults" class="muted">投票の平均・票数・分布はコンテスト終了後に公開されます。</p>
        <p v-else>難易度（投票） <strong>{{ average === null ? '未投票' : `Lv.${average.toFixed(1)}` }}</strong> <span class="muted">（{{ count }}票）</span></p>
        <details v-if="!hideResults" ref="distributionDetails" class="vote-distribution">
          <summary>投票の分布</summary>
          <section aria-label="難易度の投票分布">
          <p v-if="count === 0" class="muted">まだ投票はありません。</p>
          <ol>
            <li v-for="(votes, index) in distribution" :key="index">
              <DifficultyBadge :level="index + 1" />
              <span class="distribution-track" aria-hidden="true"><span :style="{ width: `${votes / largestCount * 100}%` }" /></span>
              <span class="distribution-count">{{ votes }}票</span>
            </li>
          </ol>
          </section>
        </details>
        <p><NuxtLink to="/docs/difficulty" target="_blank" rel="noopener noreferrer">難易度の目安を見る ↗</NuxtLink></p>
        <template v-if="user">
          <label for="difficulty-vote-level">あなたの評価</label>
          <DifficultySelect :key="selectionKey" id="difficulty-vote-level" v-model="selected" label="あなたの評価" :disabled="loading || !ready" />
          <LoadingSpinner v-if="loading" inline class="vote-loading" />
          <p v-if="error" role="alert">{{ error }} <button v-if="!ready" class="editor-button" :disabled="loading" @click="load">再試行</button></p>
          <footer>
            <button v-if="voted !== null" class="editor-button withdraw" :disabled="loading || !ready" @click="save(true)">投票を取り消す</button>
            <button class="editor-button primary" :disabled="loading || !ready || selected === null || selected === voted" @click="save()">{{ voted === null ? '投票する' : '投票を変更' }}</button>
          </footer>
        </template>
        <NuxtLink v-else :to="{ path: '/login', query: { next: contestPath ?? `/problems/${shortId(problemId)}` } }">ログインして難易度を投票</NuxtLink>
      </dialog>
    </Teleport>
  </div>
</template>
<style scoped>
/* Hallmark · component: difficulty dialog · theme: existing project tokens
 * pre-emit critique: P4 H4 E4 S4 R5 V4 */
.sr-only { position: absolute; width: 1px; height: 1px; padding: 0; margin: -1px; overflow: hidden; clip-path: inset(50%); white-space: nowrap; border: 0; }
.difficulty-vote { font-size: .875rem; }
.editor-button { white-space: nowrap; }
.difficulty-dialog { width: min(520px, calc(100vw - 32px)); max-height: calc(100dvh - 32px); overflow: auto; padding: 32px; border: 1px solid var(--color-line); border-radius: 8px; color: var(--color-ink); background: var(--color-paper); text-align: left; word-break: auto-phrase; }
.difficulty-dialog::backdrop { background: var(--color-dialog-backdrop); }
header { display: flex; align-items: center; justify-content: space-between; gap: 16px; margin-bottom: 16px; }
h2 { margin: 0; font-size: 1.25rem; }
p { margin: 0 0 20px; font-size: .875rem; line-height: 1.8; }
.vote-button, .close-button { display: inline-flex; align-items: center; justify-content: center; gap: 6px; }
.vote-button svg { width: 16px; height: 16px; }
.close-button { flex-shrink: 0; width: 40px; height: 40px; padding: 10px; }
.close-button svg { width: 20px; height: 20px; }
svg { display: block; fill: none; stroke: currentColor; stroke-width: 1.8; stroke-linecap: round; stroke-linejoin: round; }
label { display: block; margin-bottom: 8px; font-size: .875rem; font-weight: 600; }
:deep(.difficulty-select > button) { min-height: 44px; padding: 10px 12px; }
:deep(.difficulty-options) { position: static; margin-top: 4px; max-height: min(22rem, 35dvh); }
.vote-distribution { margin-bottom: 24px; }
.vote-distribution summary { width: fit-content; cursor: pointer; font-size: .875rem; font-weight: 600; }
.vote-distribution summary:focus-visible { outline: 2px solid var(--color-accent); outline-offset: 4px; }
.vote-distribution[open] summary { margin-bottom: 12px; }
.vote-distribution p { margin-bottom: 8px; }
.vote-distribution ol { list-style: none; margin: 0; padding: 0; display: grid; gap: 6px; }
.vote-distribution li { display: grid; grid-template-columns: 64px minmax(0, 1fr) max-content; align-items: center; gap: 12px; font-size: .8125rem; }
.distribution-track { height: 8px; border-radius: 2px; background: var(--color-surface); overflow: hidden; }
.distribution-track > span { display: block; height: 100%; background: var(--color-accent); border-radius: inherit; }
.distribution-count { min-width: 3ch; text-align: right; font-variant-numeric: tabular-nums; }
.vote-loading { margin-top: 12px; }
footer { display: flex; flex-wrap: wrap; justify-content: flex-end; gap: 12px; margin-top: 24px; padding-top: 20px; border-top: 1px solid var(--color-line); }
.withdraw { margin-right: auto; }
footer .editor-button { min-height: 40px; padding: 8px 16px; font-size: .875rem; }
@media (max-width: 30rem) { .difficulty-dialog { padding: 24px; } }
</style>
