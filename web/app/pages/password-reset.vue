<script setup lang="ts">
import { meetsPasswordPolicy, passwordPolicyText } from '~~/shared/utils/password-policy'
const { data: providers } = await useFetch<{ google: boolean }>('/api/auth/providers')
useSeoMeta({ title: 'パスワードを再設定 | ShareOJ', robots: 'noindex, nofollow' })
const { user, profile } = useAccount()
const email = ref('')
const code = ref('')
const password = ref('')
const repeatedPassword = ref('')
const stage = ref<'request' | 'confirm' | 'complete'>('request')
const signedOut = ref(false)
const busy = ref(false)
const error = ref('')
const notice = ref('')
const cooldown = ref(0)
let timer: ReturnType<typeof setInterval> | undefined
function startCooldown() {
  clearInterval(timer)
  cooldown.value = 60
  timer = setInterval(() => { cooldown.value--; if (cooldown.value <= 0) clearInterval(timer) }, 1000)
}
onBeforeUnmount(() => { clearInterval(timer); password.value = ''; repeatedPassword.value = '' })
function failure(cause: unknown, action: 'send' | 'reset') {
  const status = (cause as { response?: { status?: number } }).response?.status
  if (status === 429) { startCooldown(); return '試行回数の上限に達しました。しばらく待ってからお試しください。' }
  if (status === 400 && errorCode(cause) === 'invalid_password') return `新しいパスワードは${passwordPolicyText}`
  if (status === 400 && action === 'reset') return '確認コードが違うか、期限が切れています。期限切れの場合はコードを再送してください。'
  if (status === 400) return 'メールアドレスを確認してください。'
  return '処理に失敗しました。接続を確認して、もう一度お試しください。'
}
function openConfirmation() {
  code.value = ''; error.value = ''; notice.value = ''
  stage.value = 'confirm'
}
async function send() {
  if (busy.value || cooldown.value) return
  busy.value = true; error.value = ''; notice.value = ''
  try {
    email.value = email.value.trim().toLowerCase()
    await $fetch('/api/auth/forgot-password', { method: 'POST', body: { email: email.value } })
    stage.value = 'confirm'
    // The answer is the same whether or not the address has an account.
    notice.value = '登録済みのアカウントには、確認コードを送信しました。迷惑メールフォルダーも確認してください。'
    startCooldown()
  } catch (cause) { error.value = failure(cause, 'send') }
  finally { busy.value = false }
}
async function reset() {
  if (busy.value) return
  error.value = ''; notice.value = ''
  if (password.value !== repeatedPassword.value) { error.value = '新しいパスワードが一致しません。'; return }
  if (!meetsPasswordPolicy(password.value)) { error.value = `新しいパスワードは${passwordPolicyText}`; return }
  busy.value = true
  try {
    const result = await $fetch<{ reset: true, signedOut: boolean }>('/api/auth/confirm-forgot-password', { method: 'POST', body: { email: email.value.trim().toLowerCase(), code: code.value.trim(), password: password.value } })
    // The server has ended this browser's session along with the others.
    user.value = null; profile.value = null
    signedOut.value = result.signedOut
    code.value = ''; password.value = ''; repeatedPassword.value = ''
    stage.value = 'complete'
  } catch (cause) { error.value = failure(cause, 'reset') }
  finally { busy.value = false }
}
</script>

<template>
  <section class="account-reset">
    <h1>{{ stage === 'complete' ? 'パスワードを再設定しました' : stage === 'confirm' ? '新しいパスワードを設定' : 'パスワードを再設定' }}</h1>
    <template v-if="stage === 'request'">
      <p class="muted">登録したメールアドレスに、確認コードを送ります。</p>
      <form @submit.prevent="send">
        <label for="reset-email">メールアドレス</label>
        <input id="reset-email" v-model="email" type="email" maxlength="128" autocomplete="email" required :disabled="busy">
        <button class="editor-button primary" type="submit" :disabled="busy || cooldown > 0">{{ busy ? '送信中…' : cooldown > 0 ? `${cooldown}秒後に再試行` : '確認コードを送信' }}</button>
      </form>
      <button type="button" class="editor-button resume-button" :disabled="busy" @click="openConfirmation">確認コードをお持ちの方</button>
      <template v-if="providers?.google">
        <p class="muted">Googleで登録した方は、ShareOJのパスワードはありません。Googleでログインしてください。</p>
        <p><GoogleLoginLink>Googleでログイン</GoogleLoginLink></p>
      </template>
    </template>
    <template v-else-if="stage === 'confirm'">
      <p class="muted">メールに届いた確認コードと、新しいパスワードを入力してください。</p>
      <form @submit.prevent="reset">
        <label for="reset-confirm-email">メールアドレス</label>
        <input id="reset-confirm-email" v-model="email" type="email" maxlength="128" autocomplete="email" required :disabled="busy">
        <label for="reset-code">確認コード</label>
        <input id="reset-code" v-model="code" inputmode="numeric" maxlength="2048" autocomplete="one-time-code" required :disabled="busy">
        <label for="reset-password">新しいパスワード</label>
        <input id="reset-password" v-model="password" type="password" minlength="12" maxlength="256" autocomplete="new-password" aria-describedby="reset-password-help" required :disabled="busy">
        <p id="reset-password-help" class="muted">{{ passwordPolicyText }}</p>
        <label for="reset-repeat">新しいパスワード（確認）</label>
        <input id="reset-repeat" v-model="repeatedPassword" type="password" maxlength="256" autocomplete="new-password" required :disabled="busy">
        <button class="editor-button primary" type="submit" :disabled="busy">{{ busy ? '確認中…' : 'パスワードを再設定' }}</button>
        <button class="editor-button" type="button" :disabled="busy || cooldown > 0 || !email.trim()" @click="send">{{ cooldown > 0 ? `再送まで${cooldown}秒` : '確認コードを再送' }}</button>
      </form>
    </template>
    <template v-else>
      <p>新しいパスワードでログインしてください。</p>
      <p v-if="signedOut">ほかの端末でのログインは、1時間以内に終了します。</p>
      <p v-else>ほかの端末でのログインは終了できませんでした。心当たりのない端末がある場合は、時間をおいてもう一度再設定してください。</p>
    </template>
    <p v-if="error" role="alert" class="editor-error">{{ error }}</p>
    <p v-if="notice" role="status">{{ notice }}</p>
    <p><NuxtLink to="/login">{{ stage === 'complete' ? 'ログインへ進む' : 'ログインに戻る' }}</NuxtLink></p>
  </section>
</template>

<style scoped>
.account-reset { max-width: 28rem; margin: 3rem auto; padding: 0 1rem; }
h1 { font-size: 1.7rem; }
form { display: grid; gap: .8rem; margin-top: 1.5rem; }
input { min-width: 0; width: 100%; min-height: 2.75rem; padding: .5rem; border: 1px solid #aaa; border-radius: .25rem; font: inherit; }
#reset-password-help { margin: 0; font-size: .875rem; }
.resume-button { margin-top: 1rem; }
</style>
