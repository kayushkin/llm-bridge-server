import type { JSX, ReactNode } from 'react'
import { standingCountsInFull, standingCountsText, standingPips, type Standing, type TeamStanding } from '../../sessionTeams'
import { tooltip } from '../../tooltip'
import { AddressedButton } from '../AddressedButton'
import styles from './Chat.module.css'

// The parts of a card that holds several chats in the sidebar: a team's
// (`SessionTeamCard.tsx`) and a subject's (`SubjectCard.tsx`). Each draws its own first
// line; the strip that says how its chats stand and the list it opens to are here, so the
// two read alike.

/** One mark per chat, in the color of how it stands. */
export function StandingPips({ rows }: { rows: readonly Standing[] }): JSX.Element {
  const { standings, more } = standingPips(rows)
  return (
    <span className={`bc-standing-pips ${styles.standingPips}`} aria-hidden>
      {standings.map((standing: TeamStanding, place) => (
        // The marks are a row of counts with nothing of their own, so their place is their key.
        <i key={place} data-standing={standing} />
      ))}
      {more > 0 && <span>+{more}</span>}
    </span>
  )
}

/** "4 standing by" on one line, whatever the sidebar's width: a line breaks between two
 *  counts and never inside one. */
function brokenOnlyBetweenCounts(countsText: string): string {
  return countsText.split(' · ').map((count) => count.replaceAll(' ', '\u00a0')).join(' · ')
}

/** How a card's chats stand, which opens and closes it, and the arrow to its page. */
export function SidebarCardStrip({
  title,
  rows,
  open,
  toggleLabel,
  pageAddress,
  pageOpen,
  pageLabel,
  pageHoverLabel,
  onToggle,
  onOpenPage,
}: {
  /** What the card is called, when it has no row above the strip that says so. */
  title?: ReactNode
  rows: readonly Standing[]
  open: boolean
  /** What the strip's button does, for a screen reader. */
  toggleLabel: string
  pageAddress: string | null
  pageOpen: boolean
  /** The arrow's name for a screen reader, and what it says on hover. */
  pageLabel: string
  pageHoverLabel: string
  onToggle: () => void
  onOpenPage: () => void
}): JSX.Element {
  return (
    <div className={`bc-sidebar-card-strip ${styles.sidebarCardStrip}`}>
      <button
        type="button"
        className={styles.sidebarCardToggle}
        aria-expanded={open}
        aria-label={toggleLabel}
        {...tooltip(standingCountsInFull(rows))}
        onClick={onToggle}
      >
        <span className={styles.sidebarCardStanding}>
          {title}
          <StandingPips rows={rows} />
          <span className={`bc-standing-counts ${styles.sidebarCardCounts}`}>{brokenOnlyBetweenCounts(standingCountsText(rows))}</span>
        </span>
        <span className={styles.sidebarCardChevron} aria-hidden>
          {open ? '▾' : '▸'}
        </span>
      </button>
      <AddressedButton
        href={pageAddress}
        className={styles.sidebarCardPageLink}
        data-page-open={pageOpen ? '' : undefined}
        onPress={onOpenPage}
        aria-label={pageLabel}
        {...tooltip(pageHoverLabel)}
      >
        ↗
      </AddressedButton>
    </div>
  )
}

/** An open card's list: a heading over each section, and the finished ones folded. */
export function SidebarCardSections<Row>({
  sections,
  unnamedSectionLabel,
  finished,
  finishedToggled,
  drawRow,
  onToggleFinished,
}: {
  /** A section with '' for a heading draws none. */
  sections: readonly { heading: string; rows: readonly Row[] }[]
  /** What a section with no heading is called for a screen reader. */
  unnamedSectionLabel: string
  finished: readonly Row[]
  /** Whether a person turned the list of finished ones from how it starts. */
  finishedToggled: boolean
  drawRow: (row: Row) => ReactNode
  onToggleFinished: () => void
}): JSX.Element {
  // Folded under the others, and open when there are no others.
  const finishedShown = finishedToggled !== (sections.length === 0)
  return (
    <div className={`bc-sidebar-card-rows ${styles.sidebarCardRows}`}>
      {sections.map((section) => (
        <div key={section.heading || unnamedSectionLabel} role="group" aria-label={section.heading || unnamedSectionLabel}>
          {section.heading && <div className={`bc-sidebar-card-heading ${styles.sidebarCardHeading}`}>{section.heading}</div>}
          {section.rows.map(drawRow)}
        </div>
      ))}
      {finished.length > 0 && (
        <button type="button" className={`bc-sidebar-card-finished ${styles.sidebarCardFinished}`} aria-expanded={finishedShown} onClick={onToggleFinished}>
          <span aria-hidden>{finishedShown ? '▾' : '▸'}</span>
          {finished.length} finished
        </button>
      )}
      {finishedShown && <div className={`bc-sidebar-card-finished-rows ${styles.sidebarCardFinishedRows}`}>{finished.map(drawRow)}</div>}
    </div>
  )
}

/** What a closed card still lists, or nothing. */
export function ClosedSidebarCardRows<Row>({ rows, drawRow }: { rows: readonly Row[]; drawRow: (row: Row) => ReactNode }): JSX.Element | null {
  if (rows.length === 0) return null
  return <div className={`bc-sidebar-card-rows ${styles.sidebarCardRows}`}>{rows.map(drawRow)}</div>
}
