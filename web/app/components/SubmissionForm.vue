<script setup lang="ts">
import type { Submission } from '../../shared/types/submission'
import { shortId } from '~~/shared/utils/short-id'
import type { ErrorCode } from '~/utils/api-error'
import { restoredRuntime, usableRuntimes } from '~/utils/judge-catalog'
import { hasSource, sourceLimit, sourceRefusal } from '~/utils/has-source'
import { watchSubmission } from '~/utils/submission-watch'

// team is a team contest's member, whose own submissions are listed as the team's (ADR 0024).
const props = defineProps<{ problemId: string, hasSamples: boolean, contestId?: string, team?: boolean, beforeSubmit?: () => Promise<boolean>, disabled?: boolean }>()
const { user } = useAccount()
const sampleHelpId = useId()
const sampleSubmitHelpId = useId()
const source = ref('')
const runtime = ref('cpp23-gcc')
const { data: catalog, error: catalogError, refresh: refreshCatalog } = await useJudgeCatalog()
const available = computed(() => usableRuntimes(catalog.value, catalogError.value))
const runtimeStorageKey = 'openoj.submission-runtime'
onMounted(() => {
  try {
    const saved = localStorage.getItem(runtimeStorageKey)
    if (saved === null) return
    const selected = restoredRuntime(saved, catalog.value?.replacements)
    if (selected === '' || available.value.some(item => item.id === selected)) {
      runtime.value = selected
      if (selected !== saved) rememberRuntime()
    }
  } catch { /* Storage may be disabled by the browser. */ }
})
function rememberRuntime() {
  try { localStorage.setItem(runtimeStorageKey, runtime.value) }
  catch { /* Keep language selection usable without storage. */ }
}
watch(available, items => {
  if (runtime.value && !items.some(item => item.id === runtime.value)) {
    const selected = restoredRuntime(runtime.value, catalog.value?.replacements)
    if (items.some(item => item.id === selected)) {
      runtime.value = selected
      rememberRuntime()
    } else runtime.value = items[0]?.id ?? ''
  }
}, { immediate: true })
const sending = ref(false)
// 'sample-submit' runs the sample validation and submits only when every sample passes.
// A problem without samples has nothing to validate, so it submits at once.
type Action = 'submit' | 'sample' | 'sample-submit'
const action = ref<Action>('submit')
// The request in flight is a sample validation, not a submission.
const runningEasyTest = ref(false)
const blocked = computed(() => props.disabled || sending.value || !hasSource(runtime.value, source.value) || !runtime.value || !available.value.length)
const message = ref('')
const easyResult = ref<Submission | null>(null)
let disposed = false
onBeforeUnmount(() => { disposed = true })
watch([source, runtime, () => props.problemId], () => { easyResult.value = null })
function post(easyTest: boolean) {
  return $fetch<Submission>('/api/my/submissions', { method: 'POST', body: { contestId: props.contestId, problemId: props.problemId, runtime: runtime.value, source: source.value, easyTest: easyTest || undefined } })
}
async function submit(requested: Action = 'submit') {
  if ((requested === 'sample' && !props.hasSamples) || props.disabled || sending.value || !available.value.some(item => item.id === runtime.value)) return
  const refusal = sourceRefusal(runtime.value, source.value)
  if (refusal) {
    message.value = refusal
    return
  }
  action.value = requested
  runningEasyTest.value = requested === 'sample' || (requested === 'sample-submit' && props.hasSamples)
  sending.value = true
  message.value = ''
  easyResult.value = null
  try {
    if (props.beforeSubmit && !await props.beforeSubmit()) {
      message.value = '下書きを保存できませんでした。保存内容を確認してください。'
      return
    }
    if (runningEasyTest.value) {
      let result = await post(true)
      easyResult.value = result
      const deadline = Date.now() + 60 * 60 * 1000
      while (!disposed && result.status !== 'DONE') {
        if (Date.now() > deadline) throw new Error('timeout')
        await new Promise(resolve => setTimeout(resolve, 1500))
        if (disposed) return
        result = await $fetch<Submission>(`/api/my/submissions/${result.id}`)
        if (disposed) return
        easyResult.value = result
      }
      if (disposed || requested === 'sample') return
      if (result.result?.verdict !== 'AC') {
        message.value = 'サンプル検証に通らなかったため、提出していません。'
        return
      }
      runningEasyTest.value = false
    }
    const result = await post(false)
    const resultPage = props.contestId ? `/contests/${shortId(props.contestId)}/my-submissions/${shortId(result.id)}${props.team ? '?from=team' : ''}` : `/my/submissions/${shortId(result.id)}`
    // Whoever leaves the result page before the judgement is told the result where they are (useSubmissionWatch).
    if (user.value) watchSubmission(user.value.id, result.id, resultPage)
    await navigateTo(resultPage)
  } catch (error) {
    const failure = error as { statusCode?: number, data?: { data?: { code?: ErrorCode, retryAfter?: number } } }
    const code = failure.data?.data?.code
    const easyTest = runningEasyTest.value
    if (code === 'judge_maintenance') { message.value = judgeMaintenanceMessage; await refreshCatalog() }
    else if (failure.statusCode === 401) message.value = '提出するにはログインしてください。入力したコードはこの画面に残っています。'
    else if (code === 'submission_rate_limited') message.value = failure.data?.data?.retryAfter
      ? `提出頻度制限に到達しました。${failure.data.data.retryAfter}秒後に再度試してください。`
      : '提出頻度制限に到達しました。しばらく待ってから再度試してください。'
    else if (code === 'profile_required') message.value = 'プロフィールを登録してから提出してください。'
    else if (code === 'contest_participation_required') message.value = 'コンテストの「参加する」を押してから提出してください。'
    else if (code === 'tests_not_ready') message.value = easyTest ? '「サンプルケースにする」をチェックしたケースがあることと、検証コード・言語の設定を確認してください。' : 'テストケース、検証コード、利用できる言語の設定を確認してください。'
    else if (code === 'judging_unavailable') message.value = 'ジャッジが設定されていません。'
    else if (code === 'invalid_submission') message.value = '提出内容を受け付けられませんでした。言語を選び直し、ソースコードにNUL文字などの使えない文字がないか確認してください。'
    else message.value = easyTest ? 'サンプル検証の結果を確認できませんでした。再実行するか、結果の詳細を確認してください。' : '提出を確認できませんでした。再送する前に「自分の提出」を確認してください。'
  } finally { sending.value = false }
}
</script>

<template>
  <section v-if="!user" class="submission-login" aria-labelledby="submission-login-title">
    <h2 id="submission-login-title">ログインして解答を提出</h2>
    <p>解答の提出や採点結果の確認には、ログインが必要です。</p>
    <NuxtLink class="editor-button primary" to="/login">ログインする</NuxtLink>
  </section>
  <section v-else class="submission-form" aria-labelledby="submission-title">
    <h2 id="submission-title">提出</h2>
    <p class="muted">ソースコードは128 KiBまで</p>
    <form @submit.prevent="submit()">
      <label for="submission-language">言語</label>
      <select id="submission-language" v-model="runtime" :disabled="sending" @change="rememberRuntime">
        <option value="">-- 未選択 --</option>
        <RuntimeOptions :items="available" :languages="catalog?.languages" />
      </select>
      <p><NuxtLink to="/docs/languages" target="_blank" rel="noopener noreferrer">使える言語と実行環境の仕様 ↗</NuxtLink></p>
      <p v-if="catalogError || !available.length" class="notice" role="status">現在、提出受付を停止しています。</p>
      <SourceCodeEditor v-model="source" :runtime="runtime" :limit="sourceLimit" :disabled="sending" />
      <p v-if="message" class="notice notice-error" role="alert">{{ message }}</p>
      <div class="submission-actions">
        <button class="editor-button primary" type="submit" :disabled="blocked" :aria-busy="sending && action === 'submit'">{{ sending && action === 'submit' ? '提出中…' : '提出する' }}</button>
        <div class="sample-action" :class="{ 'no-samples': !hasSamples }">
          <button class="editor-button sample-submit" type="button" :aria-describedby="sampleSubmitHelpId" :disabled="blocked" :aria-busy="sending && action === 'sample-submit'" @click="submit('sample-submit')">{{ sending && action === 'sample-submit' ? (runningEasyTest ? 'サンプル検証中…' : '提出中…') : '検証 & 提出' }}</button>
          <span class="sample-help">
            <button class="sample-help-button" type="button" aria-label="検証 & 提出の説明" :aria-describedby="sampleSubmitHelpId">?</button>
            <span :id="sampleSubmitHelpId" class="sample-tooltip" role="tooltip">{{ hasSamples ? 'サンプル検証に通ったときだけ、続けて提出します。' : 'この問題はサンプルがないため、検証せずに提出します。' }}</span>
          </span>
        </div>
        <div class="sample-action" :class="{ 'no-samples': !hasSamples }">
          <button class="editor-button" type="button" :aria-describedby="sampleHelpId" :disabled="!hasSamples || blocked" @click="submit('sample')">{{ sending && action === 'sample' ? 'サンプル検証中…' : 'サンプル検証' }}</button>
          <span class="sample-help">
            <button class="sample-help-button" type="button" aria-label="サンプル検証の説明" :aria-describedby="sampleHelpId">?</button>
            <span :id="sampleHelpId" class="sample-tooltip" role="tooltip">{{ hasSamples ? 'サンプルケースを検証する機能です。' : 'この問題は利用可能なサンプルがありません' }}</span>
          </span>
        </div>
      </div>
    </form>
    <section v-if="easyResult" class="easy-result" aria-labelledby="easy-result-title">
      <h3 id="easy-result-title">サンプル検証の結果</h3>
      <p role="status"><SubmissionStatus :item="easyResult" /><template v-if="easyResult.result"> — {{ easyResult.result.passed }} / {{ easyResult.result.total }} ケース合格</template></p>
      <SampleCaseResults v-if="easyResult.result?.cases?.length" :cases="easyResult.result.cases" :interactive="easyResult.result.interactive" />
      <section v-if="easyResult.result?.interactive && easyResult.result.checkerLog && !easyResult.result.cases?.length">
        <h4>ジャッジコードの診断</h4><pre>{{ easyResult.result.checkerLog }}</pre>
      </section>
      <pre v-if="easyResult.result?.compileLog">{{ easyResult.result.compileLog }}</pre>
      <NuxtLink :to="contestId ? `/contests/${shortId(contestId)}/my-submissions/${shortId(easyResult.id)}` : `/my/submissions/${shortId(easyResult.id)}`" target="_blank" rel="noopener noreferrer">結果の詳細 ↗</NuxtLink>
    </section>
  </section>
</template>

<style scoped>
.sample-action { display: inline-flex; align-items: flex-end; gap: 8px; }
.sample-help { position: relative; display: inline-flex; }
.sample-help-button { display: inline-flex; align-items: center; justify-content: center; flex: none; appearance: none; width: 20px; height: 20px; padding: 0; border: 1px solid var(--color-muted); border-radius: 50%; background: transparent; color: var(--color-muted); font: inherit; font-size: 12px; line-height: 1; cursor: help; }
.sample-help-button:focus-visible { outline: 2px solid var(--color-accent); outline-offset: 3px; }
.sample-tooltip { display: none; position: absolute; top: 100%; left: 50%; transform: translateX(-50%); width: max-content; max-width: 240px; padding: 6px 8px; border-radius: 4px; background: var(--color-ink); color: var(--color-paper); font-size: .75rem; z-index: 1; }
.sample-action.no-samples:hover .sample-tooltip, .sample-help:hover .sample-tooltip, .sample-help:focus-within .sample-tooltip { display: block; }
.easy-result { margin-top: 24px; }
.easy-result pre { white-space: pre-wrap; overflow-wrap: anywhere; }
.submission-form { margin-top: 40px; }
.submission-login { margin-top: 40px; padding: 24px; border: 1px solid var(--color-line); border-radius: 4px; background: var(--color-surface); }
.submission-login h2 { margin-bottom: 8px; }
.submission-login p { color: var(--color-muted); font-size: .875rem; }
.submission-login a { display: inline-flex; align-items: center; min-height: 44px; padding: 10px 24px; font-weight: 600; text-decoration: none; }
label { display: block; margin-block: 20px 8px; }
select { width: 100%; max-width: 320px; min-height: 44px; padding: 8px 12px; border: 1px solid var(--color-line); border-radius: 4px; background: var(--color-paper); color: var(--color-ink); font: inherit; cursor: pointer; }
select:focus-visible { outline: 3px solid var(--color-accent); outline-offset: 3px; }
select:disabled, .submission-actions button:disabled { opacity: .5; cursor: not-allowed; }
.submission-actions .editor-button { min-height: 44px; padding: 10px 28px; font-weight: 600; }
.submission-actions button:disabled { transform: none; text-decoration: none; }
.submission-actions { position: relative; display: flex; align-items: center; flex-wrap: wrap; gap: 20px; margin-top: 16px; }
.submission-actions .sample-submit { border-color: var(--color-accent); background: var(--color-accent-soft); color: var(--color-accent); }
.submission-actions .sample-submit:hover:not(:disabled) { background: color-mix(in oklab, var(--color-accent-soft), var(--color-accent) 12%); }
/* A phone has no room beside the "?": the explanation spans the row below the buttons instead. */
@media (max-width: 39.999rem) {
  .sample-help { position: static; }
  .sample-tooltip { left: 0; right: 0; transform: none; width: auto; max-width: none; }
}
</style>
