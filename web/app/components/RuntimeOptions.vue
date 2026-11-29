<script setup lang="ts">
// The options of a language select: each runtime on offer under its language's heading, as the 言語 filter of the
// submission lists shows them. It goes inside a <select>, after the select's own options.
import { runtimeGroups } from '~/utils/judge-catalog'

const props = defineProps<{ items: { id: string, label: string }[], languages?: readonly { label: string, runtimes: readonly { id: string }[] }[] }>()
const groups = computed(() => runtimeGroups(props.items, props.languages))
</script>
<template>
  <template v-for="group in groups" :key="group.label">
    <optgroup v-if="group.label" :label="group.label">
      <option v-for="item in group.runtimes" :key="item.id" :value="item.id">{{ item.label }}</option>
    </optgroup>
    <option v-for="item in group.runtimes" v-else :key="item.id" :value="item.id">{{ item.label }}</option>
  </template>
</template>
