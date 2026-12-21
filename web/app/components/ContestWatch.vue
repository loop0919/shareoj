<script setup lang="ts">
import { problemLabel } from '~~/shared/types/contest'

const props = defineProps<{ id: string, onsite: boolean }>()
const url = `/api/my/contests/${encodeURIComponent(props.id)}/watch`
const { data: rows, error, refresh } = await useFetch(url, {
  query: props.onsite ? { scope: 'onsite' } : {}, server: false, retry: 0,
})
const denied = computed(() => [401, 403, 404].includes(error.value?.statusCode ?? 0))
usePolling(() => refresh({ dedupe: 'defer' }), 5000, { enabled: () => !denied.value, whileHidden: () => true })
</script>

<template>
  <div class="watch">
    <p v-if="denied" role="alert">この画面はコンテストのスタッフだけが閲覧できます。</p>
    <p v-else-if="error" role="alert">提出を取得できませんでした。自動で再試行します。</p>
    <p v-else-if="!rows" role="status">提出を読み込んでいます。</p>
    <p v-else-if="!rows.length" role="status">まだ提出はありません。</p>
    <table v-else aria-label="最新の提出">
      <thead><tr><th scope="col">提出者</th><th scope="col">問題</th><th scope="col">判定</th></tr></thead>
      <tbody>
        <tr v-for="(row, index) in rows" :key="index">
          <th scope="row">{{ row.author }}</th>
          <td class="problem">{{ problemLabel(row.problemIndex) }}</td>
          <td><span class="verdict-badge" :data-verdict="row.verdict === 'WJ' ? undefined : row.verdict">{{ row.verdict }}</span></td>
        </tr>
      </tbody>
    </table>
  </div>
</template>

<style scoped>
.watch { container-type: inline-size; }
p { padding: 16px; text-align: center; color: var(--color-muted); }
table { width: 100%; border-spacing: 0; text-align: left; font-size: clamp(1rem, 5.5cqi, 2.5rem); line-height: 1.4; }
th, td { padding: .55em .8em; border-bottom: 1px solid var(--color-line); }
thead th { position: sticky; top: 0; background: var(--color-surface); color: var(--color-muted); font-size: .8125em; }
tbody th { font-weight: 600; overflow-wrap: anywhere; }
thead th:not(:first-child), td { width: 1%; text-align: center; white-space: nowrap; }
th:not(:first-child), td { padding-inline: .45em; }
.problem { color: var(--color-muted); font-family: var(--font-code); font-weight: 600; }
.verdict-badge { min-width: 4em; font-size: .875em; }
</style>
