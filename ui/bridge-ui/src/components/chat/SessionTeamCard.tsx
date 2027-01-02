import { useState, type JSX, type ReactNode } from 'react'
import type { SessionTeamMember, SessionTeamQuestion } from '@kayushkin/project-store-types'
import {
  TEAM_DECIDED_IN_SIDEBAR,
  oddsText,
  rowsOfAClosedTeam,
  teamAnswerSentence,
  standingCountsInFull,
  teamSections,
  type TeamCard,
  type TeamMemberView,
} from '../../sessionTeams'
import type { DecideSessionTeam, UndoableTeamDecision } from '../../useSessionTeams'
import { tooltip } from '../../tooltip'
import { AddressedButton } from '../AddressedButton'
import { ClosedSidebarCardRows, SidebarCardSections, SidebarCardStrip } from './SidebarCard'
import { StatusDot } from './StatusDot'
import styles from './Chat.module.css'

// A team in the sidebar: one card in the place of its lead's row, holding the lead's
// own row, a strip that says in one line how the members stand, and, open, the members
// by what each does. The rules are in `src/sessionTeams.ts`; the rows themselves are
// the list's own, handed in, so a member reads and answers as any chat does.

export function SessionTeamCard({
  card,
  open,
  finishedToggled,
  openSessionId,
  pageAddress,
  pageOpen,
  leadRows,
  memberRows,
  onToggle,
  onToggleFinished,
  onOpenPage,
}: {
  card: TeamCard
  open: boolean
  /** Whether a person turned the list of finished members from how it starts. */
  finishedToggled: boolean
  /** The chat on screen, whose row a closed card keeps in sight. */
  openSessionId: string | null
  pageAddress: string | null
  /** Whether this team's page is on screen. */
  pageOpen: boolean
  /** The lead's own row and what the list draws under it. */
  leadRows: ReactNode
  /** A member's row and the helpers under it. */
  memberRows: (view: TeamMemberView) => ReactNode
  onToggle: () => void
  onToggleFinished: () => void
  onOpenPage: () => void
}): JSX.Element {
  const leadName = card.team.lead.name
  const { sections, finished } = teamSections(card.views)
  return (
    <section
      className={`bc-sidebar-card bc-session-team ${styles.sidebarCard}`}
      data-lead-session-id={card.team.lead.session_id}
      data-open={open ? '' : undefined}
      aria-label={`${leadName} and its team`}
    >
      {leadRows}
      <SidebarCardStrip
        title={<span>{card.views.length === 1 ? '1 member' : `${card.views.length} members`}</span>}
        rows={card.views}
        open={open}
        toggleLabel={`${open ? 'Hide' : 'Show'} the ${card.views.length} in the team of ${leadName}: ${standingCountsInFull(card.views)}`}
        hoverLabel={standingCountsInFull(card.views)}
        pageAddress={pageAddress}
        pageOpen={pageOpen}
        pageLabel={`Open the team page of ${leadName}`}
        pageHoverLabel="Open the team page"
        onToggle={onToggle}
        onOpenPage={onOpenPage}
      />
      {open ? (
        <SidebarCardSections
          sections={sections.map(({ heading, views }) => ({ heading, rows: views }))}
          unnamedSectionLabel="Members"
          finished={finished}
          finishedToggled={finishedToggled}
          drawRow={memberRows}
          onToggleFinished={onToggleFinished}
        />
      ) : (
        <ClosedSidebarCardRows rows={rowsOfAClosedTeam(card.views, openSessionId)} drawRow={memberRows} />
      )}
    </section>
  )
}

/** A member whose own row has not come from the server yet: its name and how it
 *  stands, as the team says, at a row's height, so nothing moves when the row comes. */
export function TeamMemberPlaceholderRow({
  member,
  name,
  address,
  onSelect,
}: {
  member: SessionTeamMember
  name: string
  address: string | null
  onSelect: (sessionId: string) => void
}): JSX.Element {
  return (
    <div className="bc-session-item bc-session-row-grid bc-session-team-member">
      <span className="bc-session-status">
        <StatusDot state={member.state} />
      </span>
      <AddressedButton href={address} className="bc-session-item-main" onPress={() => onSelect(member.session_id)}>
        <span className="bc-session-label">{name}</span>
      </AddressedButton>
      <span className="bc-session-slot-empty" aria-hidden />
      <span aria-hidden />
    </div>
  )
}

function messageOf(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

/** The line under a chat the model thinks works for another, at odds too low to put it
 *  there: whose team, how sure, and Yes or No. */
export function SessionTeamQuestionLine({
  question,
  chatName,
  decide,
}: {
  question: SessionTeamQuestion
  chatName: string
  decide: DecideSessionTeam
}): JSX.Element {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const answer = (answer: 'part_of' | 'not_part_of'): void => {
    setBusy(true)
    setError(null)
    const given = { answer, sessionId: question.session_id, leadSessionId: question.lead_session_id }
    decide(given, TEAM_DECIDED_IN_SIDEBAR, teamAnswerSentence(given, chatName, question.lead_name))
      .catch((e: unknown) => setError(messageOf(e)))
      .finally(() => setBusy(false))
  }
  return (
    <div className={`bc-session-team-question ${styles.filingProposal}`} data-session-id={question.session_id}>
      <span className={styles.filingProposalText} {...tooltip(question.why)}>
        <span className={styles.filingProposalName}>Part of {question.lead_name}?</span>
        <span className={styles.filingProposalOdds}>{oddsText(question.confidence)}</span>
      </span>
      <button
        type="button"
        className={styles.filingProposalButton}
        disabled={busy}
        aria-label={`${chatName} is in the team of ${question.lead_name}`}
        {...tooltip(`Put this chat in the team of ${question.lead_name}`)}
        onClick={() => answer('part_of')}
      >
        {busy ? '…' : 'Yes'}
      </button>
      <button
        type="button"
        className={styles.filingProposalButton}
        disabled={busy}
        aria-label={`${chatName} is not in the team of ${question.lead_name}`}
        {...tooltip('No. It stays where it is, and nobody asks again')}
        onClick={() => answer('not_part_of')}
      >
        ✕
      </button>
      {error && (
        <span className={styles.filingProposalError} role="alert" {...tooltip(error)}>
          {error}
        </span>
      )}
    </div>
  )
}

/** What was just said of a chat's place, and the way to take it back: a chat that left
 *  a team has nothing else on screen that leads back to it. */
export function SessionTeamUndoLine({
  undoable,
  decide,
  onForget,
}: {
  undoable: UndoableTeamDecision
  decide: DecideSessionTeam
  onForget: () => void
}): JSX.Element {
  const [error, setError] = useState<string | null>(null)
  return (
    <div className={`bc-session-team-undo ${styles.sessionTeamUndo}`} role="status">
      <span>{error ?? undoable.sentence}</span>
      <button
        type="button"
        className={styles.filingProposalButton}
        onClick={() => {
          setError(null)
          decide(undoable.undo, undoable.decidedBy, '').catch((e: unknown) => setError(messageOf(e)))
        }}
      >
        Undo
      </button>
      <button type="button" className={styles.filingProposalButton} aria-label="Dismiss" onClick={onForget}>
        ✕
      </button>
    </div>
  )
}
