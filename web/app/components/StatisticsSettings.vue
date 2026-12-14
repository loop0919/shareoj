<script setup lang="ts">
const { data, error, refresh } = useFetch('/api/my/visibility', { server: false, deep: true })
const saving = ref(false)
const saved = ref(false)
const failed = ref(false)
function changed() {
  saved.value = failed.value = false
  if (data.value && !data.value.public) data.value.activity = data.value.named = false
}
async function save() {
  if (saving.value || !data.value) return
  saving.value = true
  changed()
  try {
    data.value = await $fetch('/api/my/visibility', { method: 'PUT', body: data.value })
    saved.value = true
  } catch { failed.value = true }
  finally { saving.value = false }
}
</script>
<template>
  <section aria-labelledby="statistics-title">
    <h2 id="statistics-title">実績</h2>
    <p v-if="error" role="alert">公開設定を取得できませんでした。<button class="editor-button" @click="refresh()">再試行</button></p>
    <form v-else-if="data" @submit.prevent="save">
      <fieldset :disabled="saving" @change="changed">
        <label><input type="checkbox" v-model="data.public"> 実績を公開する</label>
        <p class="muted">オフにすると、自分だけが実績を閲覧できます。下の2項目もオフになります。</p>
        <label><input type="checkbox" v-model="data.activity" :disabled="!data.public"> 活動ヒートマップを公開する</label>
        <label><input type="checkbox" v-model="data.named" :disabled="!data.public"> ランキングにユーザー名を表示する</label>
        <p class="muted">オフにしても順位と記録は匿名で表示されます。公開中の提出や大会の順位表には影響しません。</p>
        <button class="editor-button" type="submit">{{ saving ? '保存中…' : '変更を保存' }}</button>
        <p v-if="saved" role="status">保存しました。</p>
        <p v-if="failed" role="alert">保存できませんでした。もう一度お試しください。</p>
      </fieldset>
    </form>
    <LoadingSpinner v-else />
  </section>
</template>
<style scoped>
fieldset { margin: 0; padding: 0; border: none; min-width: 0; }
label { display: flex; align-items: center; gap: .7rem; min-height: 44px; font-weight: 600; }
input { accent-color: var(--color-accent); width: 1.15rem; height: 1.15rem; flex-shrink: 0; }
p { font-size: .9rem; }
</style>
