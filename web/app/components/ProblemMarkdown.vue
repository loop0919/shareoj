<script setup lang="ts">
import { vDialogDismiss } from '~/utils/dialog-dismiss'
import { renderProblemMarkdown } from '~/utils/problem-markdown'

// A live preview re-renders while its source is edited. It marks source lines for scroll sync and
// keeps folds open across renders: by position while the count is unchanged (such as while a title
// is edited), otherwise by title.
const props = defineProps<{ source: string, live?: boolean, editorial?: string }>()
const html = computed(() => renderProblemMarkdown(props.source, { sourceLines: props.live }))
const body = ref<HTMLElement>()
const embeds = shallowRef<HTMLElement[]>([])
function findEmbeds() {
  embeds.value = [...body.value?.querySelectorAll<HTMLElement>('[data-submission]') ?? []]
}
onMounted(findEmbeds)
watch(html, findEmbeds, { flush: 'post' })
const siteOrigin = new URL(useRuntimeConfig().public.siteUrl).origin
const linkDialog = ref<HTMLDialogElement>()
const linkTitleId = useId()
const externalUrl = ref('')

function confirmExternalLink(event: MouseEvent) {
  if (event.type === 'auxclick' && event.button !== 1) return
  const link = (event.target as Element).closest<HTMLAnchorElement>('a[href]')
  if (!link) return
  let url: URL
  try {
    url = new URL(link.href)
  } catch {
    event.preventDefault()
    return
  }
  if (url.origin === window.location.origin || url.origin === siteOrigin) return
  event.preventDefault()
  externalUrl.value = url.href
  linkDialog.value?.showModal()
}

let folds: { title: string, open: boolean }[] = []
const foldElements = () => [...body.value?.querySelectorAll('details') ?? []]
const foldTitle = (fold: HTMLDetailsElement) => fold.querySelector(':scope > summary')?.textContent ?? ''
watch(html, () => {
  if (props.live) folds = foldElements().map(fold => ({ title: foldTitle(fold), open: fold.open }))
}, { flush: 'pre' })
watch(html, () => {
  if (!props.live || !folds.some(fold => fold.open)) return
  const current = foldElements()
  if (current.length === folds.length) {
    current.forEach((fold, index) => { fold.open = folds[index]!.open })
    return
  }
  const byTitle = new Map<string, boolean[]>()
  for (const fold of folds) byTitle.set(fold.title, [...byTitle.get(fold.title) ?? [], fold.open])
  for (const fold of current) fold.open = byTitle.get(foldTitle(fold))?.shift() ?? false
}, { flush: 'post' })
const copyMessage = ref('')
let messageTimer: ReturnType<typeof setTimeout> | undefined
onBeforeUnmount(() => clearTimeout(messageTimer))

async function copyCode(event: MouseEvent) {
  const button = (event.target as Element).closest<HTMLButtonElement>('.code-copy')
  const code = button?.parentElement?.querySelector('pre > code')
  if (!button || !code) return
  clearTimeout(messageTimer)
  copyMessage.value = ''
  try {
    await navigator.clipboard.writeText(code.textContent ?? '')
    copyMessage.value = 'コピーしました。'
  } catch {
    copyMessage.value = 'コピーできませんでした。コードを選択してコピーしてください。'
  }
  messageTimer = setTimeout(() => { copyMessage.value = '' }, 4000)
}
</script>

<template>
  <!-- Raw HTML is disabled by the parser. Only its escaped output and trusted KaTeX markup are inserted. -->
  <div ref="body" class="markdown-body" @click="copyCode($event); confirmExternalLink($event)" @auxclick="confirmExternalLink" v-html="html" />
  <Teleport v-for="(target, index) in embeds" :key="index" :to="target">
    <EmbeddedSubmission :key="target.dataset.submission + ':' + editorial" :id="target.dataset.submission!" :title="target.dataset.title!" :editorial="editorial" />
  </Teleport>
  <span class="code-copy-status" role="status">{{ copyMessage }}</span>
  <Teleport to="body">
    <dialog v-dialog-dismiss ref="linkDialog" class="leave-dialog" :aria-labelledby="linkTitleId">
      <h2 :id="linkTitleId">外部サイトへ移動します</h2>
      <p>リンク先の URL を確認してから開いてください。</p>
      <p class="external-link-url" dir="ltr">{{ externalUrl }}</p>
      <div class="leave-dialog-actions">
        <button type="button" class="editor-button" autofocus @click="linkDialog?.close()">キャンセル</button>
        <a :href="externalUrl" class="editor-button primary" target="_blank" rel="noopener noreferrer" @click="linkDialog?.close()">別タブで開く</a>
      </div>
    </dialog>
  </Teleport>
</template>

<style scoped>
.external-link-url { overflow-wrap: anywhere; unicode-bidi: plaintext; }
</style>
