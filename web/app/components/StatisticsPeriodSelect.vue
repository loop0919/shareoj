<script setup lang="ts">
defineProps<{ years: number[], monthly: boolean }>()
const year = defineModel<number>('year', { required: true })
const month = defineModel<number>('month', { required: true })
</script>
<template>
  <select v-model="year" class="editor-button" aria-label="年">
    <option v-for="n in years" :key="n" :value="n">{{ n }}年</option>
  </select>
  <select v-if="monthly" v-model="month" class="editor-button" aria-label="月">
    <option v-for="n in 12" :key="n" :value="n">{{ n }}月</option>
  </select>
</template>
