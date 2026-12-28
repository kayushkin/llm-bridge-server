import { useCallback, useState, type CSSProperties } from 'react'
import { drawnMediaSize, parseMediaSizes, serializeMediaSizes, withMediaSize, type MediaSize } from '../../sharedMediaSizes'
import { chatKey } from './storageKeys'

const SIZES_KEY = chatKey('shared-media-sizes')
let remembered: ReadonlyMap<string, MediaSize> | null = null

function rememberedSizes(): ReadonlyMap<string, MediaSize> {
  if (remembered === null) {
    let stored: string | null = null
    try {
      stored = window.localStorage.getItem(SIZES_KEY)
    } catch {
      // Storage switched off: sizes last until the page is reloaded.
    }
    remembered = parseMediaSizes(stored)
  }
  return remembered
}

function rememberSize(key: string, size: MediaSize): void {
  remembered = withMediaSize(rememberedSizes(), key, size)
  try {
    window.localStorage.setItem(SIZES_KEY, serializeMediaSizes(remembered))
  } catch {
    // Storage full or switched off: the size still holds for this page.
  }
}

/** The style that gives a picture or video its place before it has loaded, and the call
 *  that says how large it turned out to be. */
export function useDrawnMediaSize(
  key: string,
  limits: MediaSize,
): { style: CSSProperties; learn: (natural: MediaSize) => void } {
  const [natural, setNatural] = useState(() => rememberedSizes().get(key))
  const learn = useCallback(
    (size: MediaSize) => {
      if (!(size.width > 0 && size.height > 0)) return
      const known = rememberedSizes().get(key)
      if (known?.width !== size.width || known.height !== size.height) rememberSize(key, size)
      setNatural((held) => (held?.width === size.width && held.height === size.height ? held : size))
    },
    [key],
  )
  const { width, height } = drawnMediaSize(natural, limits)
  return { style: { width, height: 'auto', aspectRatio: `${width} / ${height}` }, learn }
}
