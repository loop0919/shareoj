<script setup lang="ts">
import { fullId } from '~~/shared/utils/short-id'

definePageMeta({ layout: false, key: route => route.path })
useResponseHeader('Cache-Control').value = 'no-store'
useResponseHeader('Vary').value = 'Cookie'
useSeoMeta({ title: '観戦用画面 | ShareOJ', robots: 'noindex' })
// This page has no site header or notifications. Keep the cross-tab streaming protection.
useStreamingSync()
const route = useRoute()
const id = fullId(route.params.id)
</script>

<template>
  <main>
    <StreamingCover />
    <h1 class="visually-hidden">コンテストの観戦用画面</h1>
    <ContestWatch :key="String(route.query.scope)" :id="id" :onsite="route.query.scope === 'onsite'" />
  </main>
</template>

<style scoped>
main { max-width: 52rem; margin-inline: auto; }
</style>
