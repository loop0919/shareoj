import type { Submission } from '~~/shared/types/submission'
import { submissionNotice, takeWatchTurn, unwatchSubmission, watchedSubmissions } from '~/utils/submission-watch'

const every = 3000

// Someone who submits and moves on to the next problem misses the result (ADR 0047). So every page follows the
// submissions this browser made until they are judged, and announces each result once: as a browser notification
// where the browser receives them, otherwise as a toast on the page being read. The layout calls this once.
export function useSubmissionWatch() {
  const { user } = useAccount()
  const route = useRoute()
  const { streaming } = useStreamingMode()
  const { wants, show } = useBrowserNotifications()
  const { showToast } = useToast()
  // A 401 means the tab was signed out elsewhere; it stays quiet until the user changes.
  let signedOut = false
  watch(() => user.value?.id, () => { signedOut = false })

  // Streaming mode announces nothing, like the other notifications.
  const waiting = () => user.value && !streaming.value && !signedOut ? watchedSubmissions(user.value.id) : []
  async function check() {
    const owner = user.value?.id
    if (!owner) return
    // The result page in view follows the judgement itself and ends the wait when it shows the result.
    const due = waiting().filter(item => document.hidden || route.path !== item.url.split('?')[0])
    if (!due.length || !await takeWatchTurn(every)) return
    for (const item of due) {
      let submission: Submission
      try { submission = await $fetch<Submission>(`/api/my/submissions/${item.id}`) }
      catch (failure) {
        const status = (failure as { statusCode?: number }).statusCode
        if (status === 401) { signedOut = true; return }
        if (status === 403 || status === 404) unwatchSubmission(owner, item.id)
        continue
      }
      if (user.value?.id !== owner) return
      if (submission.status !== 'DONE' || !unwatchSubmission(owner, item.id)) continue
      const { problem, verdict, result } = submissionNotice(submission)
      if (wants('submissions')) show({ key: `submission:${item.id}`, title: `提出の結果：${result}`, body: problem, url: item.url })
      else showToast(`${problem}：${result}`, verdict === 'AC' ? 'info' : 'warn', { to: item.url, label: '結果を見る' })
    }
  }
  // A hidden tab keeps reading only where a browser notification can tell the result; a toast waits for the tab to
  // be shown again, when the overdue read runs at once.
  usePolling(check, every, { enabled: () => waiting().length > 0, whileHidden: () => wants('submissions') })
}
