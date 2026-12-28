import { createContext, useContext, useState } from 'react'
import type { ReactNode } from 'react'
import { useBeforePaintEffect } from '../useBeforePaintEffect'

/** The three looks bridge-ui styles. `zine` is the risograph-print theme
 *  (zine.css: cream paper, navy ink, orange and pink, the crab mascot); `light`
 *  and `dark` are theme.css's plain ones. */
export type BridgeTheme = 'zine' | 'light' | 'dark'
export const BRIDGE_THEMES: readonly BridgeTheme[] = ['zine', 'light', 'dark']

/** The look every host shows until a person chooses another on the Settings
 *  page. It is decided here and nowhere else, so no host can drift from it. */
export const DEFAULT_BRIDGE_THEME: BridgeTheme = 'zine'

/** How the Settings page names each look. */
export const BRIDGE_THEME_LABEL: Record<BridgeTheme, string> = {
  zine: 'Zine',
  light: 'Light',
  dark: 'Dark',
}

interface BridgeThemeContextValue {
  theme: BridgeTheme
  /** Shows `theme` now and remembers it in this browser. */
  chooseTheme: (theme: BridgeTheme) => void
}

const BridgeThemeContext = createContext<BridgeThemeContextValue | null>(null)

function isBridgeTheme(value: string | null): value is BridgeTheme {
  return value !== null && (BRIDGE_THEMES as readonly string[]).includes(value)
}

/** The look for a browser whose storage key holds `storedChoice`: the look a
 *  person chose there, and the default for a key that is empty or holds
 *  anything that is not a look. */
export function bridgeThemeOfStoredChoice(storedChoice: string | null): BridgeTheme {
  return isBridgeTheme(storedChoice) ? storedChoice : DEFAULT_BRIDGE_THEME
}

/** Fetches the page's font faces for Latin text before any text needs them. A browser
 *  asks for a face only once a letter is drawn in it, so the first chat a page opened
 *  was drawn in a stand-in font and every line moved when the real one came. Only the
 *  zine look has faces of its own (zine.css). */
async function loadLatinFontFaces(): Promise<void> {
  const latin = [...document.fonts].filter((face) => face.unicodeRange.toUpperCase().startsWith('U+0-FF'))
  const loads = await Promise.allSettled(latin.map((face) => face.load()))
  for (const load of loads) {
    if (load.status === 'rejected') console.error('bridge-ui: a font did not load, so its text stays in a stand-in font', load.reason)
  }
}

export interface BridgeThemeProviderProps {
  /** The localStorage key that remembers a person's choice. Each host names
   *  its own, so two hosts on one origin do not share a choice by accident. */
  storageKey: string
  children: ReactNode
}

/** Sets `data-theme` on the document element, which is what theme.css and
 *  zine.css key on, and remembers the choice under `storageKey`. The key holds
 *  only a choice someone made, never the default, so changing the default
 *  reaches everyone who never picked. */
export function BridgeThemeProvider({ storageKey, children }: BridgeThemeProviderProps) {
  const [theme, setTheme] = useState<BridgeTheme>(() => bridgeThemeOfStoredChoice(localStorage.getItem(storageKey)))

  useBeforePaintEffect(() => {
    document.documentElement.dataset.theme = theme
    if (theme === 'zine') void loadLatinFontFaces()
  }, [theme])

  const chooseTheme = (chosen: BridgeTheme) => {
    localStorage.setItem(storageKey, chosen)
    setTheme(chosen)
  }

  return (
    <BridgeThemeContext.Provider value={{ theme, chooseTheme }}>
      {children}
    </BridgeThemeContext.Provider>
  )
}

export function useBridgeTheme(): BridgeThemeContextValue {
  const context = useContext(BridgeThemeContext)
  if (!context) {
    throw new Error('useBridgeTheme must be used within a BridgeThemeProvider')
  }
  return context
}

/** The same, for a page that a host may mount with no BridgeThemeProvider
 *  because it sets the look itself: null there, so the page offers no choice
 *  it could not carry out. */
export function useBridgeThemeIfProvided(): BridgeThemeContextValue | null {
  return useContext(BridgeThemeContext)
}
