import type { ReactNode } from 'react'
import { Link } from 'react-router-dom'
import { useBridgeTheme } from './theme'
import { tooltip } from '../tooltip'
import styles from './ShellBar.module.css'

export interface ShellBrandProps {
  /** The host's name, shown beside its mark (hidden on a phone). */
  name: string
  /** The mark in the light and dark themes, such as an emoji. */
  mark: ReactNode
  /** The mark in the zine theme. A host with no picture of its own leaves it
   *  out and gets `mark` there too. */
  zineMarkSrc?: string
}

/** A host's brand, for `<Bridge navStart>`: the start of the one top bar. It
 *  links to `/`, the chat. */
export function ShellBrand({ name, mark, zineMarkSrc }: ShellBrandProps) {
  const { theme } = useBridgeTheme()
  return (
    <Link to="/" className={styles.brand} draggable={false} aria-label={`${name} home`}>
      {theme === 'zine' && zineMarkSrc
        ? <img className={styles.brandCrab} src={zineMarkSrc} alt="" draggable={false} />
        : <span className={styles.brandMark} aria-hidden="true">{mark}</span>}
      <span className={styles.brandName}>{name}</span>
    </Link>
  )
}

export interface ShellControlsProps {
  /** Ends the sign-in. Its failure is the host's to show; the button only
   *  starts it. */
  onLogout: () => void
}

/** A host's controls, for `<Bridge navEnd>`: in the zine theme a "● LIVE"
 *  stamp with today's date, then log out. The look is chosen on the Settings
 *  page (its Appearance section), not here. */
export function ShellControls({ onLogout }: ShellControlsProps) {
  const { theme } = useBridgeTheme()
  return (
    <>
      {theme === 'zine' && <LiveStamp />}
      <button type="button" className={`${styles.control} ${styles.logout}`} onClick={onLogout} {...tooltip('Log out')} aria-label="Log out">
        <LogoutIcon />
        <span className={styles.controlLabel}>Log out</span>
      </button>
    </>
  )
}

/** The broadcast stamp: a blinking dot, LIVE, and the date as 2026.09.27. The
 *  date is read once per mount, which is often enough for a label. */
function LiveStamp() {
  const now = new Date()
  const date = `${now.getFullYear()}.${String(now.getMonth() + 1).padStart(2, '0')}.${String(now.getDate()).padStart(2, '0')}`
  return (
    <span className={styles.live} aria-hidden="true">
      <span className={styles.liveLabel}><span className={styles.liveDot} />LIVE</span>
      <span className={styles.liveDate}>{date}</span>
    </span>
  )
}

const iconProps = { viewBox: '0 0 24 24', fill: 'none', stroke: 'currentColor', strokeWidth: 2, strokeLinecap: 'round', strokeLinejoin: 'round', 'aria-hidden': true } as const

function LogoutIcon() {
  return (
    <svg {...iconProps}>
      <path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4" />
      <path d="M16 17l5-5-5-5" />
      <path d="M21 12H9" />
    </svg>
  )
}
