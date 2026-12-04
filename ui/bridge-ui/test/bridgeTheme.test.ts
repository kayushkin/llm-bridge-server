import { describe, expect, it } from 'vitest'
import { BRIDGE_THEMES, BRIDGE_THEME_LABEL, DEFAULT_BRIDGE_THEME, bridgeThemeOfStoredChoice } from '../src/shell/theme'

describe('the look a browser shows', () => {
  it('is zine for a browser where nobody chose', () => {
    expect(DEFAULT_BRIDGE_THEME).toBe('zine')
    expect(bridgeThemeOfStoredChoice(null)).toBe('zine')
  })
  it('is the look a person chose, whichever it was', () => {
    for (const theme of BRIDGE_THEMES) expect(bridgeThemeOfStoredChoice(theme)).toBe(theme)
  })
  it('is the default when the key holds something that is not a look', () => {
    expect(bridgeThemeOfStoredChoice('')).toBe(DEFAULT_BRIDGE_THEME)
    expect(bridgeThemeOfStoredChoice('sepia')).toBe(DEFAULT_BRIDGE_THEME)
    expect(bridgeThemeOfStoredChoice('Dark')).toBe(DEFAULT_BRIDGE_THEME)
  })
})

describe('the looks the Settings page offers', () => {
  it('includes the default', () => {
    expect(BRIDGE_THEMES).toContain(DEFAULT_BRIDGE_THEME)
  })
  it('names every look', () => {
    for (const theme of BRIDGE_THEMES) expect(BRIDGE_THEME_LABEL[theme]).toBeTruthy()
  })
})
