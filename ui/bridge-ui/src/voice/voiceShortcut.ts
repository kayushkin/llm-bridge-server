/** Alt+M dictates and Alt+Shift+M talks (Option on a Mac). By the key's place,
 *  since Option turns the letter into another character. Ctrl and ⌘ are left
 *  out: AltGr arrives as Ctrl+Alt and types letters on many keyboards. */
export function voiceShortcutOf(
  event: Pick<KeyboardEvent, 'code' | 'altKey' | 'ctrlKey' | 'metaKey' | 'shiftKey' | 'repeat'>,
): 'dictate' | 'talk' | null {
  if (event.code !== 'KeyM' || !event.altKey || event.ctrlKey || event.metaKey || event.repeat) return null
  return event.shiftKey ? 'talk' : 'dictate'
}

/** The words for a button's label, in the reader's own keyboard. */
export function voiceShortcutText(shortcut: 'dictate' | 'talk', platform: string): string {
  const alt = /^(mac|iphone|ipad)/i.test(platform) ? '⌥' : 'Alt+'
  if (shortcut === 'dictate') return `${alt}M`
  return alt === '⌥' ? '⌥⇧M' : 'Alt+Shift+M'
}
