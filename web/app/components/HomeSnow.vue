<script setup lang="ts">
// Snow falling behind the top page in December. It is decoration only: it sits under the content, takes no clicks,
// adds nothing to the layout, and is hidden under reduced motion. CSS animations move it, so it needs no script
// loop and runs on the compositor.
const season = useChristmasSeason()
// The flakes are drawn only in the browser, after the season is known, so their random places never meet the server's HTML.
const flakes = Array.from({ length: 60 }, () => {
  const size = 2 + Math.random() ** 2 * 5
  const fall = 9 + (7 - size) * 2 + Math.random() * 4
  // Bigger flakes are nearer, so they fall faster and look brighter. A negative delay starts each one mid-fall.
  return {
    left: `${(Math.random() * 100).toFixed(2)}%`,
    opacity: (.45 + size / 7 * .5).toFixed(2),
    '--size': `${size.toFixed(1)}px`,
    '--fall': `${fall.toFixed(1)}s`,
    '--delay': `${(-Math.random() * fall).toFixed(1)}s`,
    '--sway': `${(6 + Math.random() * 18).toFixed(0)}px`,
    '--sway-time': `${(2.5 + Math.random() * 3).toFixed(1)}s`,
  }
})
</script>

<template>
  <div v-if="season" class="home-snow" aria-hidden="true">
    <span v-for="(style, index) in flakes" :key="index" class="home-snow-flake" :style="style" />
  </div>
</template>

<style scoped>
/* Fixed to the viewport and behind the page's content, so the text stays on a plain background. */
.home-snow { position: fixed; inset: 0; z-index: -1; overflow: hidden; pointer-events: none; color: light-dark(#9db3c9, #e6edf3); }
.home-snow-flake { position: absolute; top: 0; animation: home-snow-fall var(--fall) linear var(--delay) infinite; }
.home-snow-flake::before { content: ''; display: block; width: var(--size); height: var(--size); border-radius: 50%; background: currentColor; animation: home-snow-sway var(--sway-time) ease-in-out var(--delay) infinite alternate; }
/* Half as many flakes on a phone. */
@media (max-width: 37.5rem) { .home-snow-flake:nth-child(2n) { display: none; } }
@media (prefers-reduced-motion: reduce) { .home-snow { display: none; } }
@keyframes home-snow-fall { from { transform: translateY(-12px); } to { transform: translateY(calc(100vh + 12px)); } }
@keyframes home-snow-sway { from { transform: translateX(calc(var(--sway) * -1)); } to { transform: translateX(var(--sway)); } }
</style>
