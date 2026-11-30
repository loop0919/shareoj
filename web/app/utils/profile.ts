import { errorCode } from './api-error'

// Minutes round up so the wait is never understated.
export function handleChangeWait(seconds: number) {
  const total = Math.ceil(seconds / 60)
  const hours = Math.floor(total / 60)
  const minutes = total % 60
  return `あと${hours ? `${hours}時間` : ''}${minutes ? `${minutes}分` : ''}で変更できます。`
}

export function profileError(error: unknown) {
  const e = error as { statusCode?: number }
  const code = errorCode(error)
  if (code === 'handle_change_limit') {
    const retryAfter = (error as { data?: { data?: { retryAfter?: number } } }).data?.data?.retryAfter
    return `ユーザーIDは1日に3回まで変更できます。${typeof retryAfter === 'number' && retryAfter > 0 ? handleChangeWait(retryAfter) : '時間をおいてもう一度お試しください。'}`
  }
  // The BFF does not forward invalid_accounts, so it is outside ErrorCode and is compared as plain text. Until it is
  // forwarded, a save the API refuses for the accounts shows the last message below.
  if ((code as string | undefined) === 'invalid_accounts') return '外部アカウントの ID の形式を確認してください。'
  if (code === 'handle_taken') return 'このユーザーIDは使われています。別のIDを入力してください。'
  if (code === 'invalid_profile') return 'このユーザーIDは使えません。別のIDを入力してください。'
  if (code === 'invalid_avatar') return 'アイコンの画像を保存できませんでした。別の画像を選ぶか、アイコンを削除してから保存してください。'
  if (code === 'profile_conflict') return '別の画面でプロフィールが更新されています。再読み込みしてから変更してください。'
  if (e.statusCode === 401) return 'ログインの有効期限が切れました。ログインし直してください。'
  return '保存できませんでした。入力内容を確認し、もう一度お試しください。'
}
