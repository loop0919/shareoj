import { normalizeTag, type Tag } from '~~/shared/types/tag'

// Keep letter case for Enter, while matching kana and separators as before.
function fold(value: string) {
  return normalizeTag(value)
    .replace(/[ァ-ヶ]/g, ch => String.fromCharCode(ch.charCodeAt(0) - 0x60))
    .replace(/[\s\-_・.]/g, '')
}

// Prefer a case-sensitive match. Other spellings are still useful suggestions.
function score(name: string, query: string) {
  if (name === query) return 0
  name = name.toLowerCase()
  query = query.toLowerCase()
  if (name === query) return 1
  if (name.startsWith(query)) return 2
  if (name.includes(query)) return 3
  let from = 0
  for (const ch of query) {
    const next = name.indexOf(ch, from)
    if (next < 0) return undefined
    from = next + ch.length
  }
  return 4
}

export type TagMatch = Tag & { exact: boolean }

// Similar tags in use, best match first and then the most used.
export function searchTags(items: Tag[], query: string): TagMatch[] {
  const folded = fold(query)
  if (!folded) return []
  const ranked: { tag: Tag, score: number, uses: number }[] = []
  for (const tag of items) {
    const value = tag.name === query ? -1 : score(fold(tag.name), folded)
    if (value !== undefined) ranked.push({ tag, score: value, uses: tag.problemCount + tag.postCount })
  }
  return ranked.sort((a, b) => a.score - b.score || b.uses - a.uses || a.tag.name.localeCompare(b.tag.name))
    .map(r => ({ ...r.tag, exact: r.score <= 0 }))
}

export function tagUsage(tag: Tag) {
  return [tag.problemCount ? `問題 ${tag.problemCount}` : '', tag.postCount ? `記事 ${tag.postCount}` : ''].filter(Boolean).join('・')
}
