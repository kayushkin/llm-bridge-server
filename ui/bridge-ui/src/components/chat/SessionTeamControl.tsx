import { useRef, useState, type JSX } from 'react'
import { SessionTeamAnswerNotPartOf, type SessionTeam, type SessionTeamMember } from '@kayushkin/project-store-types'
import { TEAM_DECIDED_IN_HEADER, memberRoleWords, teamAnswerSentence, teamLinkSentence } from '../../sessionTeams'
import { useSessionTeams } from '../../useSessionTeams'
import { useBridgeConfig } from '../../context'
import { chatTeamAddress } from '../../chatAddresses'
import { tooltip } from '../../tooltip'
import { AddressedButton } from '../AddressedButton'
import { useCloseOnOutsideOrEscape, usePopupKeptInsideHeader } from './useHeaderPopup'
import { useSessionAddress } from './useSessionAddress'
import styles from './Chat.module.css'

// What the open chat's header says of its team. In a team: whose it is, before the
// name, and after it the chat's part, which opens why it is there and the way out.
// Leading one: how many work for it, which opens the team's page. The ⋯ menu says the
// same at every width, since the row folds these away.

interface TeamPlace {
  /** The team the chat is in, when it works for another. */
  membership: { team: SessionTeam; member: SessionTeamMember } | undefined
  /** The team it leads, when others work for it. */
  ledTeam: SessionTeam | undefined
}

function useTeamPlace(sessionId: string): TeamPlace {
  const { index } = useSessionTeams()
  return { membership: index.byMember.get(sessionId), ledTeam: index.byLead.get(sessionId) }
}

function teamSizeWords(team: SessionTeam): string {
  return `team of ${team.members.length}`
}

/** "Lead ›", before the chat's own name. */
export function SessionTeamLeadCrumb({ sessionId, onSelectSession }: { sessionId: string; onSelectSession: (sessionId: string) => void }): JSX.Element | null {
  const { membership } = useTeamPlace(sessionId)
  const sessionAddress = useSessionAddress()
  if (!membership) return null
  const { lead } = membership.team
  return (
    <span className={`bc-header-team-lead ${styles.teamCrumb}`}>
      <AddressedButton
        href={sessionAddress(lead.session_id)}
        className={styles.teamCrumbLink}
        onPress={() => onSelectSession(lead.session_id)}
        {...tooltip(`Works for ${lead.name}`)}
      >
        {lead.name}
      </AddressedButton>
      <span aria-hidden>›</span>
    </span>
  )
}

/** After the name: a member's part in its team, and the team a lead has. */
export function SessionTeamChips({
  sessionId,
  chatName,
  onOpenTeam,
}: {
  sessionId: string
  chatName: string
  onOpenTeam?: (leadSessionId: string) => void
}): JSX.Element | null {
  const { membership, ledTeam } = useTeamPlace(sessionId)
  const { routes } = useBridgeConfig()
  const [open, setOpen] = useState(false)
  const wrapRef = useRef<HTMLSpanElement | null>(null)
  const panelRef = useRef<HTMLDivElement | null>(null)
  useCloseOnOutsideOrEscape(wrapRef, open, () => setOpen(false))
  const shiftLeft = usePopupKeptInsideHeader(panelRef, open)
  if (!membership && !ledTeam) return null
  return (
    <>
      {membership && (
        <span className={styles.teamRole} ref={wrapRef}>
          <button
            type="button"
            className={`bc-header-team-chip ${styles.teamChip}`}
            aria-haspopup="dialog"
            aria-expanded={open}
            aria-label={`${memberRoleWords(membership.member.role)} in the team of ${membership.team.lead.name}`}
            {...tooltip('Why it is in this team')}
            onClick={() => setOpen((shown) => !shown)}
          >
            {memberRoleWords(membership.member.role)}
          </button>
          {open && (
            <div
              ref={panelRef}
              className={`bc-header-popup ${styles.teamPanel}`}
              role="dialog"
              aria-label={`The team of ${membership.team.lead.name}`}
              style={shiftLeft !== 0 ? { transform: `translateX(${shiftLeft}px)` } : undefined}
            >
              <MembershipNote membership={membership} chatName={chatName} onOpenTeam={onOpenTeam} onDone={() => setOpen(false)} />
            </div>
          )}
        </span>
      )}
      {ledTeam && (
        <AddressedButton
          href={onOpenTeam ? chatTeamAddress(routes.chat, sessionId) : null}
          className={`bc-header-team-chip ${styles.teamChip}`}
          onPress={() => onOpenTeam?.(sessionId)}
          {...tooltip('Open the team page')}
        >
          {teamSizeWords(ledTeam)}
        </AddressedButton>
      )}
    </>
  )
}

/** The Team lines of the ⋯ menu. */
export function SessionTeamMenuSection({
  sessionId,
  chatName,
  onOpenTeam,
  onDone,
}: {
  sessionId: string
  chatName: string
  onOpenTeam?: (leadSessionId: string) => void
  onDone: () => void
}): JSX.Element | null {
  const { membership, ledTeam } = useTeamPlace(sessionId)
  const { routes } = useBridgeConfig()
  if (!membership && !ledTeam) return null
  return (
    <div className={styles.detailsSection}>
      <span className={styles.detailsSectionLabel}>Team</span>
      {membership && <MembershipNote membership={membership} chatName={chatName} onOpenTeam={onOpenTeam} onDone={onDone} />}
      {ledTeam && (
        <AddressedButton
          href={onOpenTeam ? chatTeamAddress(routes.chat, sessionId) : null}
          className="bc-ctrl-btn"
          onPress={() => {
            onDone()
            onOpenTeam?.(sessionId)
          }}
        >
          Leads a {teamSizeWords(ledTeam)}
        </AddressedButton>
      )}
    </div>
  )
}

/** Why the chat is in the team, and the two things to do about it. */
function MembershipNote({
  membership,
  chatName,
  onOpenTeam,
  onDone,
}: {
  membership: { team: SessionTeam; member: SessionTeamMember }
  chatName: string
  onOpenTeam?: (leadSessionId: string) => void
  onDone: () => void
}): JSX.Element {
  const { decide } = useSessionTeams()
  const { routes } = useBridgeConfig()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const { lead } = membership.team
  const leave = (): void => {
    setBusy(true)
    setError(null)
    const answer = { answer: SessionTeamAnswerNotPartOf, sessionId: membership.member.session_id, leadSessionId: lead.session_id } as const
    decide(answer, TEAM_DECIDED_IN_HEADER, teamAnswerSentence(answer, chatName, lead.name))
      .then(onDone)
      .catch((e: unknown) => {
        setError(e instanceof Error ? e.message : String(e))
        setBusy(false)
      })
  }
  return (
    <div className={`bc-header-team-note ${styles.teamNote}`}>
      <p className={styles.teamNoteWords}>{teamLinkSentence(membership.member.link, lead.name)}</p>
      <div className={styles.teamNoteButtons}>
        {onOpenTeam && (
          <AddressedButton
            href={chatTeamAddress(routes.chat, lead.session_id)}
            className="bc-ctrl-btn"
            onPress={() => {
              onDone()
              onOpenTeam(lead.session_id)
            }}
          >
            Open the team
          </AddressedButton>
        )}
        <button type="button" className="bc-ctrl-btn" disabled={busy} onClick={leave}>
          Not part of it
        </button>
      </div>
      {error && <p className={styles.projectFilingError} role="alert">{error}</p>}
    </div>
  )
}
