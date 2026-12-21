<script setup lang="ts">
defineProps<{ author: string, testers?: string[] }>()
</script>

<template>
  <p>作問者 <UserLink :handle="author" /></p>
  <p v-if="testers?.length">テスター <template v-for="(tester, index) in testers" :key="tester"><span v-if="index">、</span><UserLink :handle="tester" /></template></p>
</template>
