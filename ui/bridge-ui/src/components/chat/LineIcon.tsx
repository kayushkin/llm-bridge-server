import type { JSX } from 'react'
import styles from './Chat.module.css'

/** The chat's line icons, in the session header, the composer and the transcript: a
 *  20×20 box, one stroke weight, drawn in the color of the text around them. They stand where a word or an emoji stood, so the
 *  control each is on keeps its `aria-label` and `title`; the icon itself is hidden
 *  from a screen reader. */
const ICON_PATHS = {
  turns: (
    <>
      <path d="M3 4h14v9.5H9.5L5.5 16.5v-3H3z" />
      <path d="M6.5 7.7h7M6.5 10.2h4.5" />
    </>
  ),
  outputs: <path d="M2 8h16v9H2zM4 8V5h12v3M6 5V2h8v3M8 11h4" />,
  timeline: (
    <>
      <path d="M5 3v14" />
      <circle cx="5" cy="5.5" r="1.7" fill="currentColor" />
      <circle cx="5" cy="10" r="1.7" fill="currentColor" />
      <circle cx="5" cy="14.5" r="1.7" fill="currentColor" />
      <path d="M9.5 5.5h7.5M9.5 10h5.5M9.5 14.5h6.5" />
    </>
  ),
  kanban: (
    <>
      <rect x="2.8" y="3.5" width="4" height="13" rx="1" />
      <rect x="8.2" y="3.5" width="4" height="8" rx="1" />
      <rect x="13.6" y="3.5" width="3.8" height="10.5" rx="1" />
    </>
  ),
  git: (
    <>
      <circle cx="6" cy="4.5" r="1.9" />
      <circle cx="6" cy="15.5" r="1.9" />
      <circle cx="14.2" cy="7.5" r="1.9" />
      <path d="M6 6.4v7.2M14.2 9.4c0 3-3.2 3.4-8.2 3.9" />
    </>
  ),
  attach: (
    <>
      <rect x="2.5" y="3.5" width="15" height="13" rx="1.5" />
      <path d="M6 8l3 2.5L6 13M11 13h3.5" />
    </>
  ),
  compact: (
    <>
      <path d="M3 10h14" />
      <path d="M10 2.5v4.7M7.6 5L10 7.4 12.4 5" />
      <path d="M10 17.5v-4.7M7.6 15L10 12.6l2.4 2.4" />
    </>
  ),
  check: <path d="M4 10.5l4 4 8-9" strokeWidth="2.3" />,
  cross: <path d="M5 5l10 10M15 5L5 15" strokeWidth="2.3" />,
  warning: (
    <>
      <path d="M10 3.2l7.6 13.3H2.4z" />
      <path d="M10 8.2v3.6" />
      <circle cx="10" cy="14" r="1" fill="currentColor" stroke="none" />
    </>
  ),
  stop: <rect x="5" y="5" width="10" height="10" rx="1" fill="currentColor" />,
  information: (
    <>
      <path d="M10 9.2v5.6" strokeWidth="2.3" />
      <circle cx="10" cy="5.2" r="1.4" fill="currentColor" stroke="none" />
    </>
  ),
  reopen: (
    <>
      <path d="M4.2 10a5.8 5.8 0 1 0 1.9-4.3" />
      <path d="M3.6 3.4v3.4H7" />
    </>
  ),
  more: (
    <>
      <circle cx="4.5" cy="10" r="1.5" fill="currentColor" stroke="none" />
      <circle cx="10" cy="10" r="1.5" fill="currentColor" stroke="none" />
      <circle cx="15.5" cy="10" r="1.5" fill="currentColor" stroke="none" />
    </>
  ),
  folder: (
    <path d="M2.5 5.5v10a1 1 0 0 0 1 1h13a1 1 0 0 0 1-1v-8a1 1 0 0 0-1-1H10L8.2 4.5H3.5a1 1 0 0 0-1 1z" />
  ),
  model: (
    <>
      <path d="M9.5 2.5l1.9 4.9 4.9 1.9-4.9 1.9-1.9 4.9-1.9-4.9L2.7 9.3l4.9-1.9z" />
      <path d="M15.8 13.2v3.6M14 15h3.6" />
    </>
  ),
  eye: (
    <>
      <path d="M2 10c2-3.7 4.8-5.5 8-5.5s6 1.8 8 5.5c-2 3.7-4.8 5.5-8 5.5S4 13.7 2 10z" />
      <circle cx="10" cy="10" r="2.3" />
    </>
  ),
  caret: <path d="M5.5 8l4.5 4.5L14.5 8" />,
} satisfies Record<string, JSX.Element>

export type LineIconName = keyof typeof ICON_PATHS

export function LineIcon({ name, small = false }: { name: LineIconName; small?: boolean }) {
  return (
    <svg
      className={`${styles.lineIcon}${small ? ` ${styles.lineIconSmall}` : ''}`}
      viewBox="0 0 20 20"
      aria-hidden
      focusable="false"
    >
      {ICON_PATHS[name]}
    </svg>
  )
}
