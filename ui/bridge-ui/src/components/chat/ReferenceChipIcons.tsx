// The drawn icons of the chips this library owns: a flat second-ink shape
// printed a little off under an ink line, the way the zine skin prints. The
// line takes the text color; the shape takes `--ref-chip-icon-fill`, which the
// stylesheet sets per theme. A record type with no chip of its own shows the
// glyph its row in reference-store's list names instead.

import type { JSX } from 'react'

export type ReferenceChipIconName =
  | 'todo'
  | 'todo-done'
  | 'todo-held'
  | 'note'
  | 'commit'
  | 'project'
  | 'repo'
  | 'lock'
  | 'server'
  | 'copy'
  | 'open'
  | 'close'

const FILL = { fill: 'var(--ref-chip-icon-fill)' } as const

const ICON_SHAPES: Record<ReferenceChipIconName, JSX.Element> = {
  todo: (
    <>
      <rect x="3.4" y="3.6" width="11" height="11" rx="2.5" style={FILL} />
      <rect x="2" y="2" width="11" height="11" rx="2.5" fill="none" stroke="currentColor" strokeWidth="1.9" />
    </>
  ),
  'todo-done': (
    <>
      <rect x="3.4" y="3.6" width="11" height="11" rx="2.5" style={FILL} />
      <rect x="2" y="2" width="11" height="11" rx="2.5" fill="none" stroke="currentColor" strokeWidth="1.9" />
      <path d="M4.6 7.6l2.2 2.2 4.6-5.4" fill="none" stroke="var(--ref-chip-icon-mark)" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" />
    </>
  ),
  'todo-held': (
    <>
      <rect x="3.4" y="3.6" width="11" height="11" rx="2.5" style={FILL} />
      <rect x="2" y="2" width="11" height="11" rx="2.5" fill="none" stroke="currentColor" strokeWidth="1.9" />
      <path d="M6 5.3v4.6M9 5.3v4.6" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" />
    </>
  ),
  note: (
    <>
      <path d="M4.6 3.4h6l3 3v8.4h-9z" style={FILL} />
      <path d="M3 1.8h6l3 3v9H3z" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinejoin="round" />
      <path d="M5.3 8h4.4M5.3 10.8h4.4" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
    </>
  ),
  commit: (
    <>
      <circle cx="9" cy="9.2" r="3.4" style={FILL} />
      <circle cx="8" cy="8" r="3.1" fill="none" stroke="currentColor" strokeWidth="2" />
      <path d="M.8 8h4M11.2 8h4" stroke="currentColor" strokeWidth="2" strokeLinecap="round" />
    </>
  ),
  project: (
    <>
      <path d="M3.2 5.8h4.2l1.5 1.5h6v7.3H3.2z" style={FILL} />
      <path d="M1.8 4.2h4.4l1.5 1.5h6.1V13H1.8z" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinejoin="round" />
    </>
  ),
  repo: (
    <>
      <path d="M4.8 3.8h8.6v11H6.3a1.5 1.5 0 01-1.5-1.5z" style={FILL} />
      <path d="M3.2 2.2h8.6v11H4.7a1.5 1.5 0 01-1.5-1.5z" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinejoin="round" />
      <path d="M3.2 11.7a1.5 1.5 0 011.5-1.5h7.1" fill="none" stroke="currentColor" strokeWidth="1.5" />
    </>
  ),
  lock: (
    <>
      <rect x="3" y="7" width="10" height="7" rx="1.5" fill="none" stroke="currentColor" strokeWidth="1.8" />
      <path d="M5.5 7V5a2.5 2.5 0 015 0v2" fill="none" stroke="currentColor" strokeWidth="1.8" />
    </>
  ),
  server: (
    <>
      <rect x="2.5" y="2.5" width="11" height="4.5" rx="1" fill="none" stroke="currentColor" strokeWidth="1.7" />
      <rect x="2.5" y="9" width="11" height="4.5" rx="1" fill="none" stroke="currentColor" strokeWidth="1.7" />
    </>
  ),
  copy: (
    <>
      <rect x="5" y="5" width="8.5" height="8.5" rx="1.5" fill="none" stroke="currentColor" strokeWidth="1.8" />
      <path d="M3 10.5V3.8C3 3.3 3.3 3 3.8 3h6.7" fill="none" stroke="currentColor" strokeWidth="1.8" />
    </>
  ),
  open: (
    <path d="M9 3h4v4M13 3L7.5 8.5M11.5 9.5V13H3V4.5h3.5" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" />
  ),
  close: <path d="M4 4l8 8M12 4l-8 8" stroke="currentColor" strokeWidth="2.1" strokeLinecap="round" />,
}

/** One drawn icon, sized to the text it sits in. Decorative: the words beside
 *  it say what it is. */
export function ReferenceChipIcon({ name }: { name: ReferenceChipIconName }): JSX.Element {
  return (
    <svg className="ref-chip-icon" viewBox="0 0 16 16" data-icon={name} aria-hidden focusable="false">
      {ICON_SHAPES[name]}
    </svg>
  )
}
