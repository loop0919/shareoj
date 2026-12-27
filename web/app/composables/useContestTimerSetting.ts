export function useContestTimerSetting() {
  const saved = useCookie<unknown>('openoj-contest-top-timer', { maxAge: 60 * 60 * 24 * 365, sameSite: 'lax', path: '/' })
  return computed<boolean>({
    get: () => saved.value === true,
    set: enabled => { saved.value = enabled || undefined },
  })
}
