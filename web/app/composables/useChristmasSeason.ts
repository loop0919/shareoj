// Whether the Christmas decorations show. The browser decides after hydration, so the server's HTML never depends on the
// date: a page cached in November still turns them on in December, and they turn themselves off in January.
export function useChristmasSeason() {
  const season = useState('christmas-season', () => false)
  onMounted(() => { season.value = isChristmasSeason(new Date()) })
  return season
}
