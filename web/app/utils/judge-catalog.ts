// No runtime can be picked while the judge is in maintenance or its state could not be fetched.
export function usableRuntimes<T>(catalog: { items?: T[], maintenance?: boolean } | null | undefined, error: unknown): T[] {
  return error || catalog?.maintenance ? [] : catalog?.items ?? []
}

export function restoredRuntime(saved: string, replacements: Record<string, string> | undefined): string {
  return replacements && Object.hasOwn(replacements, saved) ? replacements[saved]! : saved
}

// New judge code starts in C++23 (GCC) unless only others are offered; with none it keeps that name, shown as unavailable.
export function preferredRuntime(items: { id: string }[]): string {
  return items.find(item => item.id === 'cpp23-gcc')?.id ?? items[0]?.id ?? 'cpp23-gcc'
}

// Text only prints its source, so it cannot be a checker, interactor, aggregator or test data generator.
export function judgeCodeRuntimes<T extends { id: string }>(items: T[]): T[] {
  return items.filter(item => item.id !== 'text')
}

// Keep a saved program on its original compiler without offering it for new code.
export function savedJudgeCodeRuntimes<T extends { id: string }>(catalog: { items?: T[], compatibility?: T[], maintenance?: boolean } | null | undefined, error: unknown, saved?: string): T[] {
  const items = usableRuntimes(catalog, error)
  const original = catalog?.compatibility?.find(item => item.id === saved)
  return judgeCodeRuntimes(items.length && original ? [...items, original] : items)
}

// The runtimes on offer under their language's heading, in the catalogue's order of languages, as the 言語 filter of
// the submission lists shows them. A runtime that no language lists (an older API's catalogue) follows under no heading.
export function runtimeGroups<T extends { id: string }>(items: T[], languages: readonly { label: string, runtimes: readonly { id: string }[] }[] | undefined): { label: string, runtimes: T[] }[] {
  const groups = (languages ?? [])
    .map(language => ({ label: language.label, runtimes: items.filter(item => language.runtimes.some(runtime => runtime.id === item.id)) }))
    .filter(group => group.runtimes.length)
  const grouped = new Set(groups.flatMap(group => group.runtimes))
  const rest = items.filter(item => !grouped.has(item))
  return rest.length ? [...groups, { label: '', runtimes: rest }] : groups
}
