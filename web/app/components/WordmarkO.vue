<script setup lang="ts">
// The "O" of the ShareOJ wordmark. In December it wears a Santa hat pulled a little over its top; the hat is absolute,
// so it moves nothing, and it is hidden from assistive technology so the wordmark still reads "ShareOJ".
const season = useChristmasSeason()
</script>

<template>
  <span class="wordmark-o">O<svg v-if="season" class="christmas-hat" viewBox="0 0 40 32" aria-hidden="true">
    <path class="christmas-hat-cone" d="M5 24C7 13 16 4 27 4C33 4 36 9 35.5 13C32 10 29 10 28.5 13C28 17 31 21 34 24Z" />
    <rect class="christmas-hat-trim" x="2" y="21" width="34" height="8" rx="4" />
    <circle class="christmas-hat-trim" cx="35.5" cy="13.5" r="4" />
  </svg></span>
</template>

<style scoped>
/* An inline block with a line height of 1 puts the top of the "O" at about the same place in every font, so the brim
 * covers the top of the letter wherever the wordmark is set. */
.wordmark-o { position: relative; display: inline-block; line-height: 1; }
.christmas-hat { position: absolute; left: .02em; top: -.28em; width: .8em; height: auto; overflow: visible; rotate: -10deg; pointer-events: none; }
.christmas-hat-cone { fill: light-dark(#c8323c, #e5484d); }
/* The outline keeps the white trim visible on the white page. */
.christmas-hat-trim { fill: #fff; stroke: light-dark(#cfd7e0, #fff); stroke-width: 1.4; }
@media (prefers-reduced-motion: no-preference) {
  .christmas-hat { animation: christmas-hat-in .4s ease-out both; }
}
@keyframes christmas-hat-in { from { opacity: 0; translate: 0 -.1em; } }
</style>
