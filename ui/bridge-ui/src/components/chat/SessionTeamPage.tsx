import { useMemo, useState, type FormEvent, type JSX, type ReactNode } from 'react'
import { setSessionDone, useChatContext } from '@kayushkin/chat-core'
import type { SessionTeam } from '@kayushkin/project-store-types'
import { SessionTeamLinkByAPerson, SessionTeamLinkRecruited } from '@kayushkin/project-store-types'
import {
  costText,
  doToEach,
  endTeamSentence,
  finishedToPutAway,
  memberViews,
  messageAllRecipients,
  momentWords,
  refusalsText,
  standingCounts,
  teamLinkSentence,
  teamMachineCount,
  teamSections,
  teamSpendUSD,
  type TeamMemberView,
} from '../../sessionTeams'
import { useTeamOfLead } from '../../useSessionTeams'
import { tooltip } from '../../tooltip'
import { AddressedButton } from '../AddressedButton'
import { StatusDot } from './StatusDot'
import { useLiveTeamSessions } from './useLiveTeamSessions'
import { useSessionAddress } from './useSessionAddress'
import styles from './SessionTeamPage.module.css'

// One team opened out, where the thread is (`?view=team&lead=`): what it was asked for,
// how it stands, every member with what it does now, where and at what cost, and the
// three things a person does to a whole team. The rules are in `src/sessionTeams.ts`.

export function SessionTeamPage({
  leadSessionId,
  onSelectSession,
  onClose,
}: {
  leadSessionId: string
  onSelectSession: (sessionId: string) => void
  onClose: () => void
}): JSX.Element {
  const { team, error, loaded, refresh } = useTeamOfLead(leadSessionId)
  const sessionAddress = useSessionAddress()
  return (
    <div className={`bc-workspace bc-workspace-focused ${styles.page}`} role="region" aria-label="Team">
      <div className="bc-header">
        <div className={`bc-header-row ${styles.headerRow}`}>
          <span className={`bc-session-name ${styles.headerTitle}`}>Team</span>
          <button type="button" className={`bc-ctrl-btn ${styles.headerClose}`} onClick={onClose} aria-label="Close the team" {...tooltip('Close the team')}>
            ✕
          </button>
        </div>
      </div>
      {error && <p className={styles.error} role="alert">{error}</p>}
      <div className={styles.scroll}>
        {team ? (
          <TeamSheet team={team} onSelectSession={onSelectSession} refresh={refresh} />
        ) : loaded ? (
          <p className={styles.notice}>
            No chat works for this one.{' '}
            <AddressedButton href={sessionAddress(leadSessionId)} className="bc-ctrl-btn" onPress={() => onSelectSession(leadSessionId)}>
              Open the chat
            </AddressedButton>
          </p>
        ) : (
          <p className={`${styles.notice} bc-delayed-loading-message`}>Loading…</p>
        )}
      </div>
    </div>
  )
}

function TeamSheet({
  team,
  onSelectSession,
  refresh,
}: {
  team: SessionTeam
  onSelectSession: (sessionId: string) => void
  refresh: () => Promise<void>
}): JSX.Element {
  const liveOf = useLiveTeamSessions()
  const sessionAddress = useSessionAddress()
  const views = useMemo(() => memberViews(team, liveOf), [team, liveOf])
  const { sections, finished } = teamSections(views)
  // A team with nobody left at work is opened to see what each one did.
  const [finishedToggled, setFinishedToggled] = useState(false)
  const finishedShown = finishedToggled !== (sections.length === 0)
  const lead = team.lead
  const leadLive = liveOf(lead.session_id)
  const leadName = leadLive?.name || lead.name
  const rowsOf = (rows: readonly TeamMemberView[]): ReactNode =>
    rows.map((view) => <MemberRow key={view.member.session_id} view={view} leadName={leadName} onSelectSession={onSelectSession} />)

  return (
    <article className={`bc-team-page ${styles.sheet}`} aria-label={`The team of ${leadName}`}>
      <div className={styles.head}>
        <div className={styles.headWords}>
          <h2 className={`bc-team-page-title ${styles.title}`}>
            <StatusDot state={leadLive?.state ?? lead.state} />
            <AddressedButton href={sessionAddress(lead.session_id)} className={styles.titleLink} onPress={() => onSelectSession(lead.session_id)}>
              {leadName}
            </AddressedButton>
          </h2>
          {team.opening_request && <OpeningRequest words={team.opening_request} />}
        </div>
        <TeamActions views={views} leadName={leadName} refresh={refresh} />
      </div>
      <TeamFacts team={team} views={views} />
      <table className={styles.members}>
        <thead>
          <tr>
            <th className={styles.status}><span className={styles.forReaders}>State</span></th>
            <th>Chat</th>
            <th>Now</th>
            <th>Machine</th>
            <th className={styles.number}>Helpers</th>
            <th className={styles.number}>Cost</th>
          </tr>
        </thead>
        {sections.map((section) => (
          <tbody key={section.heading || 'members'}>
            {section.heading && (
              <tr className={styles.headingRow}>
                <th colSpan={6} scope="rowgroup" className="bc-team-page-role">{section.heading}</th>
              </tr>
            )}
            {rowsOf(section.views)}
          </tbody>
        ))}
        {finished.length > 0 && (
          <tbody className={styles.finished}>
            <tr className={styles.headingRow}>
              <td colSpan={6}>
                <button type="button" className={styles.finishedToggle} aria-expanded={finishedShown} onClick={() => setFinishedToggled((toggled) => !toggled)}>
                  <span aria-hidden>{finishedShown ? '▾' : '▸'}</span> {finished.length} finished
                  {!finishedShown && <span className={styles.finishedNames}>: {finished.map((view) => view.name).join(', ')}</span>}
                </button>
              </td>
            </tr>
            {finishedShown && rowsOf(finished)}
          </tbody>
        )}
      </table>
    </article>
  )
}

/** What the person asked the lead for, in their own words, cut to three lines until it
 *  is pressed. */
function OpeningRequest({ words }: { words: string }): JSX.Element {
  const [whole, setWhole] = useState(false)
  return (
    <button
      type="button"
      className={`bc-team-page-request ${styles.request}`}
      data-whole={whole ? '' : undefined}
      aria-expanded={whole}
      {...tooltip(whole ? 'Show less' : 'Show it whole')}
      onClick={() => setWhole((shown) => !shown)}
    >
      “{words.trim()}”
    </button>
  )
}

function TeamFacts({ team, views }: { team: SessionTeam; views: readonly TeamMemberView[] }): JSX.Element {
  const counts = standingCounts(views)
  const machines = teamMachineCount(team)
  const spend = teamSpendUSD(team)
  const facts: { value: string; words: string }[] = [
    { value: String(counts.waiting), words: counts.waiting === 1 ? 'waits on you' : 'wait on you' },
    { value: String(counts.working), words: 'working' },
    { value: String(counts.failed), words: 'failed' },
    { value: String(counts.standing_by), words: 'standing by' },
    { value: String(counts.finished), words: 'finished' },
    { value: String(machines), words: machines === 1 ? 'machine' : 'machines' },
  ].filter((fact) => fact.value !== '0')
  if (spend > 0) facts.push({ value: costText(spend), words: 'at list price' })
  return (
    <p className={`bc-team-page-facts ${styles.facts}`}>
      {facts.map((fact) => (
        <span key={fact.words}>
          <b>{fact.value}</b> {fact.words}
        </span>
      ))}
    </p>
  )
}

function MemberRow({
  view,
  leadName,
  onSelectSession,
}: {
  view: TeamMemberView
  leadName: string
  onSelectSession: (sessionId: string) => void
}): JSX.Element {
  const { member, name, standing } = view
  const sessionAddress = useSessionAddress()
  const joinedLater = member.link.basis === SessionTeamLinkRecruited || member.link.basis === SessionTeamLinkByAPerson
  return (
    <tr className={`bc-team-page-member ${styles.member}`} data-session-id={member.session_id} data-standing={standing}>
      <td className={styles.status}>
        <StatusDot state={member.state} />
      </td>
      <td className={styles.name}>
        <AddressedButton
          href={sessionAddress(member.session_id)}
          className={styles.nameLink}
          onPress={() => onSelectSession(member.session_id)}
          {...tooltip(teamLinkSentence(member.link, leadName))}
        >
          {name}
        </AddressedButton>
        {joinedLater && <span className={styles.joined}>joined {momentWords(member.link.at)}</span>}
      </td>
      <td className={styles.now}>{member.doing_now}</td>
      <td className={styles.machine}>{member.machine_name}</td>
      <td className={styles.number} data-label="helpers">{member.helpers > 0 ? member.helpers : ''}</td>
      <td className={styles.number}>{costText(member.spend_usd)}</td>
    </tr>
  )
}

/** What a press on one of the team's buttons has open under them. */
type OpenAction = 'message' | 'end' | null

function TeamActions({
  views,
  leadName,
  refresh,
}: {
  views: readonly TeamMemberView[]
  leadName: string
  refresh: () => Promise<void>
}): JSX.Element {
  const { store, api } = useChatContext()
  const [open, setOpen] = useState<OpenAction>(null)
  const [text, setText] = useState('')
  const [progress, setProgress] = useState<string | null>(null)
  const [outcome, setOutcome] = useState<{ words: string; refused: boolean } | null>(null)
  const recipients = messageAllRecipients(views)
  const toPutAway = finishedToPutAway(views)
  const notPutAway = views.filter((view) => !view.putAway)

  const act = async (
    on: readonly TeamMemberView[],
    doing: string,
    done: (count: number) => string,
    one: (view: TeamMemberView) => Promise<unknown>,
  ): Promise<boolean> => {
    setOutcome(null)
    const result = await doToEach(on, one, (tried) => setProgress(`${doing} ${tried + 1} of ${on.length}…`))
    setProgress(null)
    const refused = refusalsText(result.done, result.refusals)
    setOutcome({ words: [result.done > 0 ? done(result.done) : '', refused].filter(Boolean).join(' '), refused: refused !== '' })
    void refresh()
    return refused === ''
  }
  const putAway = (view: TeamMemberView): Promise<void> => setSessionDone({ store, api }, view.member.session_id, true)

  const sendToAll = async (event: FormEvent): Promise<void> => {
    event.preventDefault()
    const message = text.trim()
    if (message === '') return
    const allTookIt = await act(recipients, 'Sending to', (count) => `Sent to ${count}.`, (view) => api.send(view.member.session_id, message))
    // A refused message stays in the box, so it can be sent again by hand.
    if (!allTookIt) return
    setText('')
    setOpen(null)
  }
  const putAwayFinished = (): void => {
    void act(toPutAway, 'Putting away', (count) => `Put ${count} away.`, putAway)
  }
  const endTeam = async (): Promise<void> => {
    setOpen(null)
    await act(notPutAway, 'Ending', (count) => `Ended. ${count} put away.`, async (view) => {
      if (view.standing === 'working') await api.stop(view.member.session_id)
      await putAway(view)
    })
  }
  const busy = progress !== null

  return (
    <div className={styles.actions}>
      <div className={styles.buttons}>
        <button type="button" className="bc-ctrl-btn" disabled={busy || recipients.length === 0} aria-expanded={open === 'message'} onClick={() => setOpen(open === 'message' ? null : 'message')}>
          Message all
        </button>
        {toPutAway.length > 0 && (
          <button type="button" className="bc-ctrl-btn" disabled={busy} {...tooltip('Moves them to Archive. Nothing is deleted')} onClick={putAwayFinished}>
            Put away {toPutAway.length} finished
          </button>
        )}
        {notPutAway.length > 0 && (
          <button type="button" className="bc-ctrl-btn" disabled={busy} aria-expanded={open === 'end'} onClick={() => setOpen(open === 'end' ? null : 'end')}>
            End the team
          </button>
        )}
      </div>
      {open === 'message' && (
        <form className={`bc-team-page-panel ${styles.panel}`} onSubmit={(event) => void sendToAll(event)}>
          <label className={styles.panelWords} htmlFor="team-message">
            To {recipients.length}: {recipients.map((view) => view.name).join(', ')}
          </label>
          <textarea id="team-message" className={styles.message} rows={3} value={text} autoFocus onChange={(event) => setText(event.target.value)} />
          <div className={styles.buttons}>
            <button type="submit" className="bc-ctrl-btn" disabled={busy || text.trim() === ''}>Send to {recipients.length}</button>
            <button type="button" className="bc-ctrl-btn" onClick={() => setOpen(null)}>Cancel</button>
          </div>
        </form>
      )}
      {open === 'end' && (
        <div className={`bc-team-page-panel ${styles.panel}`} role="alertdialog" aria-label="End the team">
          <p className={styles.panelWords}>{endTeamSentence(views, leadName)}</p>
          <div className={styles.buttons}>
            <button type="button" className="bc-ctrl-btn" onClick={() => void endTeam()}>End it</button>
            <button type="button" className="bc-ctrl-btn" onClick={() => setOpen(null)}>Keep it</button>
          </div>
        </div>
      )}
      {(progress ?? outcome) && (
        <p className={outcome?.refused && !busy ? styles.refused : styles.panelWords} role="status">{progress ?? outcome?.words}</p>
      )}
    </div>
  )
}
