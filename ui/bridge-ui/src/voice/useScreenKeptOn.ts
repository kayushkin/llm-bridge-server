import { useEffect } from 'react'

/** Keeps a phone's screen on while `needed`. A dark screen would take the
 *  microphone away in the middle of a conversation nobody is touching. The
 *  browser drops the lock when the page is hidden, so it is asked for again. */
export function useScreenKeptOn(needed: boolean): void {
  useEffect(() => {
    if (!needed || !('wakeLock' in navigator)) return
    let lock: WakeLockSentinel | null = null
    let over = false
    const ask = async () => {
      if (document.visibilityState !== 'visible') return
      try {
        const granted = await navigator.wakeLock.request('screen')
        if (over) await granted.release()
        else lock = granted
      } catch (error) {
        // A phone saving its battery says no. Talking works without it.
        console.warn('[voice] the screen may go dark during the conversation:', error)
      }
    }
    void ask()
    document.addEventListener('visibilitychange', ask)
    return () => {
      over = true
      document.removeEventListener('visibilitychange', ask)
      void lock?.release()
    }
  }, [needed])
}
