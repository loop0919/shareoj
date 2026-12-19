// The Christmas decorations show through December in Japan time, the site's own clock, whatever the viewer's zone.
export function isChristmasSeason(at: Date): boolean {
  return new Intl.DateTimeFormat('en-US', { month: 'numeric', timeZone: 'Asia/Tokyo' }).format(at) === '12'
}
