<script setup lang="ts">
// Snow falling behind the top page in December. It is decoration only: it sits under the content, takes no clicks,
// adds nothing to the layout, and stays off under reduced motion.
type Flake = { x: number, y: number, r: number, speed: number, drift: number, sway: number, phase: number, alpha: number }
const season = useChristmasSeason()
const reduced = ref(true)
const canvas = ref<HTMLCanvasElement>()
let motion: MediaQueryList | undefined
let frame = 0
let stopSnow = () => {}
const onMotion = () => { reduced.value = !!motion?.matches }

function snow(el: HTMLCanvasElement) {
  const context = el.getContext('2d')
  if (!context) return () => {}
  let width = 0
  let height = 0
  let flakes: Flake[] = []
  const flake = (y: number): Flake => {
    const r = .8 + Math.random() ** 2 * 2.6
    // Bigger flakes are nearer, so they fall faster and look brighter.
    return { x: Math.random() * width, y, r, speed: 18 + r * 16, drift: 6 + Math.random() * 18, sway: .4 + Math.random() * .8, phase: Math.random() * Math.PI * 2, alpha: .45 + r / 3.4 * .5 }
  }
  const resize = () => {
    width = innerWidth
    height = innerHeight
    const scale = Math.min(devicePixelRatio || 1, 2)
    el.width = Math.round(width * scale)
    el.height = Math.round(height * scale)
    context.setTransform(scale, 0, 0, scale, 0, 0)
    const count = Math.min(140, Math.max(24, Math.round(width * height / 12000)))
    flakes = flakes.slice(0, count)
    while (flakes.length < count) flakes.push(flake(Math.random() * height))
  }
  resize()
  addEventListener('resize', resize)
  let color = ''
  let last = 0
  let frames = 0
  const step = (now: number) => {
    // Re-read the colour now and then, so a theme change recolours the flakes.
    if (frames++ % 60 === 0) color = getComputedStyle(el).color
    const seconds = last ? Math.min(now - last, 50) / 1000 : 0
    last = now
    context.clearRect(0, 0, width, height)
    context.fillStyle = color
    for (const f of flakes) {
      f.y += f.speed * seconds
      f.phase += f.sway * seconds
      if (f.y - f.r > height) Object.assign(f, flake(-f.r))
      context.globalAlpha = f.alpha
      context.beginPath()
      context.arc(f.x + Math.sin(f.phase) * f.drift, f.y, f.r, 0, Math.PI * 2)
      context.fill()
    }
    frame = requestAnimationFrame(step)
  }
  frame = requestAnimationFrame(step)
  return () => {
    cancelAnimationFrame(frame)
    removeEventListener('resize', resize)
  }
}

onMounted(() => {
  motion = matchMedia('(prefers-reduced-motion: reduce)')
  onMotion()
  motion.addEventListener('change', onMotion)
})
watch(canvas, (el) => {
  stopSnow()
  stopSnow = el ? snow(el) : () => {}
})
onBeforeUnmount(() => {
  motion?.removeEventListener('change', onMotion)
  stopSnow()
})
</script>

<template>
  <canvas v-if="season && !reduced" ref="canvas" class="home-snow" aria-hidden="true" />
</template>

<style scoped>
/* Fixed to the viewport and behind the page's content, so the text stays on a plain background. */
.home-snow { position: fixed; inset: 0; z-index: -1; display: block; width: 100%; height: 100%; pointer-events: none; color: light-dark(#9db3c9, #e6edf3); }
</style>
