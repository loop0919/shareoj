<script setup lang="ts">
// The "O" of the ShareOJ wordmark. In December it wears a Santa hat; the hat is absolute, so it moves nothing, and it
// is hidden from assistive technology so the wordmark still reads "ShareOJ".
const season = useChristmasSeason()
</script>

<template>
  <span class="wordmark-o">O<svg v-if="season" class="christmas-hat" viewBox="0 0 32 28" aria-hidden="true">
    <path class="christmas-hat-cone" d="M4 21Q8 7 20 4Q27 3 28.5 11Q25 8 22.5 10.5Q21.5 15 26 20Z" />
    <rect class="christmas-hat-trim" x="2" y="18" width="26" height="6.5" rx="3.25" />
    <circle class="christmas-hat-trim" cx="28.5" cy="11.5" r="3.2" />
  </svg></span>
</template>

<style scoped>
.wordmark-o { position: relative; }
.christmas-hat { position: absolute; left: -.12em; top: -.34em; width: .66em; height: auto; overflow: visible; rotate: -14deg; pointer-events: none; }
.christmas-hat-cone { fill: light-dark(#c8323c, #e5484d); }
/* The outline keeps the white trim visible on the white page. */
.christmas-hat-trim { fill: #fff; stroke: light-dark(#cfd7e0, #fff); stroke-width: 1.2; }
@media (prefers-reduced-motion: no-preference) {
  .christmas-hat { animation: christmas-hat-in .4s ease-out both; }
}
@keyframes christmas-hat-in { from { opacity: 0; translate: 0 -.1em; } }
</style>
