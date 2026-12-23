<script setup lang="ts">
import { contestProblemPath, contestProblemTitle } from '~~/shared/types/contest'
import type { FavoriteProblem } from '~~/shared/types/favorites'
import { shortId } from '~~/shared/utils/short-id'

const items = ref<FavoriteProblem[]>([])
const hasMore = ref(false)
const loading = ref(true)
const failed = ref(false)

async function load() {
  loading.value = true
  failed.value = false
  try {
    const page = await $fetch('/api/my/favorites', { query: { offset: items.value.length } })
    items.value.push(...page.items)
    hasMore.value = page.hasMore
  } catch { failed.value = true }
  finally { loading.value = false }
}
onMounted(load)
</script>

<template>
  <section class="draft-library" aria-labelledby="favorites-heading">
    <header class="draft-library-heading">
      <div>
        <h2 id="favorites-heading">お気に入りの問題</h2>
        <p class="muted">この一覧は自分だけが見られます。</p>
      </div>
    </header>
    <div v-if="items.length" class="content-table-scroll">
      <table class="content-table content-table--cards" aria-labelledby="favorites-heading">
        <thead><tr><th scope="col">タイトル</th><th scope="col">作問者</th><th scope="col">難易度</th><th scope="col">正解状況</th></tr></thead>
        <tbody>
          <tr v-for="problem in items" :key="problem.id" :class="{ solved: problem.solved }">
            <th scope="row">
              <template v-if="problem.contest">
                <NuxtLink :to="contestProblemPath(problem.contest.id, problem.contest.position)">{{ contestProblemTitle(problem.contest.position, problem.title) }}</NuxtLink>
                <small class="muted">{{ problem.contest.title }}</small>
              </template>
              <NuxtLink v-else :to="`/problems/${shortId(problem.id)}`">{{ problem.title }}</NuxtLink>
            </th>
            <td class="line-cell" data-label="作問者"><UserLink :handle="problem.author" /></td>
            <template v-if="problem.contest">
              <td class="unavailable">—</td><td class="unavailable">—</td>
            </template>
            <template v-else>
              <td class="lead-cell"><DifficultyBadge :level="problem.difficulty" /></td>
              <td class="corner-cell">{{ problem.solved ? 'AC 済み' : '未AC' }}</td>
            </template>
          </tr>
        </tbody>
      </table>
    </div>
    <LoadingSpinner v-if="loading" label="お気に入りを読み込み中" />
    <p v-else-if="failed" role="alert">お気に入りを取得できませんでした。 <button class="editor-button" @click="load">再試行</button></p>
    <button v-else-if="hasMore" class="editor-button" @click="load">さらに読み込む</button>
    <EmptyState v-else-if="!items.length" kind="problem" title="お気に入りの問題はまだありません。" description="問題ページの「☆ お気に入り」を押すと、ここに表示されます。" />
  </section>
</template>

<style scoped>
#favorites-heading { margin: 0 0 8px; }
.content-table tr.solved { background: var(--color-accent-soft); }
@media (max-width: 39.999rem) { .content-table td.unavailable { display: none; } }
small { display: block; font-weight: 400; }
.content-table-scroll + button { margin-top: 16px; }
</style>
