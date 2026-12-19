<script setup lang="ts">
// Snow falling behind the top page in December: snow crystals that turn slowly as they drift down, each at its own
// size, pace, sway and spin. It is decoration only: it sits under the content, takes no clicks, adds nothing to the
// layout, and is hidden under reduced motion. CSS animations move it, so it needs no script loop.
const season = useChristmasSeason()
const between = (low: number, high: number) => low + Math.random() * (high - low)
// The flakes are drawn only in the browser, after the season is known, so their random places never meet the server's HTML.
const flakes = Array.from({ length: 48 }, () => {
  const fall = between(16, 32)
  const sway = between(3.5, 8)
  // A negative delay starts each flake part-way through, so the screen is already snowing when the page opens.
  return {
    'left': `${between(0, 100).toFixed(2)}%`,
    'opacity': between(.5, .95).toFixed(2),
    '--size': `${between(6, 15).toFixed(1)}px`,
    '--fall': `${fall.toFixed(1)}s`,
    '--fall-delay': `${(-Math.random() * fall).toFixed(1)}s`,
    '--sway': `${between(12, 40).toFixed(0)}px`,
    '--sway-time': `${sway.toFixed(1)}s`,
    '--sway-delay': `${(-Math.random() * sway).toFixed(1)}s`,
    '--spin-time': `${between(6, 16).toFixed(1)}s`,
    '--spin-way': Math.random() < .5 ? 'normal' : 'reverse',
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
.home-snow-flake { position: absolute; top: 0; animation: home-snow-fall var(--fall) linear var(--fall-delay) infinite; }
/* A six-armed crystal. Sway and spin animate translate and rotate, separate properties, so they run side by side. */
.home-snow-flake::before {
  content: ''; display: block; width: var(--size); height: var(--size); background: currentColor;
  mask: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='-12 -12 24 24'%3E%3Cg fill='none' stroke='%23000' stroke-width='1.6' stroke-linecap='round'%3E%3Cpath d='M0-10V10M0-6l-2.6-2.6M0-6l2.6-2.6M0 6l-2.6 2.6M0 6l2.6 2.6' transform='rotate(0)'/%3E%3Cpath d='M0-10V10M0-6l-2.6-2.6M0-6l2.6-2.6M0 6l-2.6 2.6M0 6l2.6 2.6' transform='rotate(60)'/%3E%3Cpath d='M0-10V10M0-6l-2.6-2.6M0-6l2.6-2.6M0 6l-2.6 2.6M0 6l2.6 2.6' transform='rotate(120)'/%3E%3C/g%3E%3C/svg%3E") center / contain no-repeat;
  animation: home-snow-sway var(--sway-time) ease-in-out var(--sway-delay) infinite alternate, home-snow-spin var(--spin-time) linear infinite var(--spin-way);
}
/* Half as many flakes on a phone. */
@media (max-width: 37.5rem) { .home-snow-flake:nth-child(2n) { display: none; } }
@media (prefers-reduced-motion: reduce) { .home-snow { display: none; } }
@keyframes home-snow-fall { from { transform: translateY(-20px); } to { transform: translateY(calc(100vh + 20px)); } }
@keyframes home-snow-sway { from { translate: calc(var(--sway) * -1) 0; } to { translate: var(--sway) 0; } }
@keyframes home-snow-spin { to { rotate: 1turn; } }
</style>
