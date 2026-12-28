import { readErrorBody } from '@kayushkin/chat-core'
import { useCallback, useEffect, useMemo, useState } from 'react'
import type { JSX } from 'react'
import type { Link, Project, SessionFiling } from '@kayushkin/project-store-types'
import { useBridgeConfig } from '../../context'
import {
  PROJECTS_PAGE_AUTHOR,
  acceptSessionFilingBody,
  dismissSessionFilingBody,
  projectPathName,
  projectTree,
  proposedSessionFilingsPath,
  sessionFilingDecisionPath,
  sessionFilingGuesses,
  sessionFilingOdds,
  sessionFilingsToDecide,
  type SessionFilingGuess,
  type SessionFilingListAnswer,
} from '../../projects'
import { AddressedButton } from '../AddressedButton'
import { ProjectOptions } from './ProjectOptions'
import { useSessionAddress } from './useSessionAddress'
import styles from './ProjectsView.module.css'

// What project-store's session filer left open, on the projects landing page:
// first its guesses, chats it filed at low odds, the least sure first, each with
// its reason, its next pick and a way to say the guess is right; then the chats
// no project covers, to file or leave unfiled. project-store records who
// decided. Closed until opened, since the list can run long. The same decisions
// are on each chat's row in the sidebar.

async function readJSON<T>(response: Response, what: string): Promise<T> {
  if (!response.ok) {
    const body = await readErrorBody(response)
    throw new Error(`${what}: ${response.status} ${response.statusText}${body ? ` — ${body}` : ''}`)
  }
  return (await response.json()) as T
}

export interface SessionsToFileProps {
  projects: Project[]
  /** Every filed session's link, which says which filings are guesses. */
  sessionLinks: Link[]
  /** Open a session in the chat. */
  onSelectSession: (sessionId: string) => void
  /** A session was filed, so the filed sessions must be read again. */
  onChanged: () => void
  /** Changes when the page is refreshed. */
  reloadSignal: number
}

export function SessionsToFile({ projects, sessionLinks, onSelectSession, onChanged, reloadSignal }: SessionsToFileProps): JSX.Element | null {
  const { fetch: fetchFn, projectsBasePath } = useBridgeConfig()
  const [filings, setFilings] = useState<SessionFiling[] | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState<string | null>(null)
  const [decided, setDecided] = useState(0)
  const guesses = useMemo(
    () => sessionFilingGuesses(sessionLinks, new Map(projects.map((p) => [p.id, p]))),
    [sessionLinks, projects],
  )

  useEffect(() => {
    if (!projectsBasePath) return
    let canceled = false
    fetchFn(proposedSessionFilingsPath(projectsBasePath))
      .then((r) => readJSON<SessionFilingListAnswer>(r, 'sessions to file'))
      .then((answer) => {
        if (canceled) return
        setFilings(sessionFilingsToDecide(answer.session_filings))
        setError(null)
      })
      .catch((e: Error) => { if (!canceled) setError(e.message) })
    return () => { canceled = true }
  }, [fetchFn, projectsBasePath, reloadSignal, decided])

  const decide = useCallback(
    async (filingId: string, decision: 'accept' | 'dismiss', projectId: string | null) => {
      if (!projectsBasePath) return
      setBusy(filingId)
      setError(null)
      try {
        const body = decision === 'accept' ? acceptSessionFilingBody(PROJECTS_PAGE_AUTHOR, projectId) : dismissSessionFilingBody(PROJECTS_PAGE_AUTHOR)
        await readJSON<unknown>(
          await fetchFn(sessionFilingDecisionPath(projectsBasePath, filingId, decision), {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body,
          }),
          decision === 'accept' ? 'file the session' : 'leave the session unfiled',
        )
        if (decision === 'accept') onChanged()
      } catch (e) {
        setError(e instanceof Error ? e.message : String(e))
      } finally {
        setBusy(null)
        setDecided((n) => n + 1)
      }
    },
    [fetchFn, projectsBasePath, onChanged],
  )

  if (!projectsBasePath) return null
  if (filings === null && error) return <p className={styles.error}>{error}</p>
  // Until the filings arrive, the heading holds its place with no count, so
  // the table below it does not move down when they do.
  if (filings === null) {
    return (
      <section className={styles.section}>
        <details className={styles.toFile}>
          <summary className={styles.toFileSummary}>
            <span className={`${styles.sectionTitle} page-title`}>Sessions to file</span>
            <span className={styles.toFileCount}>…</span>
          </summary>
        </details>
      </section>
    )
  }
  if (filings.length === 0 && guesses.length === 0 && !error) return null
  return (
    <SessionsToFileList
      guesses={guesses}
      filings={filings}
      projects={projects}
      busyFilingId={busy}
      error={error}
      onSelectSession={onSelectSession}
      onFile={(filingId, projectId) => void decide(filingId, 'accept', projectId)}
      onLeaveUnfiled={(filingId) => void decide(filingId, 'dismiss', null)}
    />
  )
}

export interface SessionsToFileListProps {
  /** The chats filed at low odds, in the order to show them. */
  guesses: SessionFilingGuess[]
  /** The chats no project covers, in the order to show them. */
  filings: SessionFiling[]
  projects: Project[]
  /** The filing a decision is being sent for; every button waits on it. */
  busyFilingId: string | null
  error: string | null
  onSelectSession: (sessionId: string) => void
  /** File under `projectId`, or under the project the filing picked when null,
   *  which keeps a guess where it is. */
  onFile: (filingId: string, projectId: string | null) => void
  onLeaveUnfiled: (filingId: string) => void
}

/** The list itself, drawn from what it is given. */
export function SessionsToFileList({ guesses, filings, projects, busyFilingId, error, onSelectSession, onFile, onLeaveUnfiled }: SessionsToFileListProps): JSX.Element {
  const sessionAddress = useSessionAddress()
  const projectsById = useMemo(() => new Map(projects.map((p) => [p.id, p])), [projects])
  const tree = useMemo(() => projectTree(projects), [projects])
  const busy = busyFilingId !== null
  return (
    <section className={styles.section}>
      <details className={styles.toFile}>
        <summary className={styles.toFileSummary}>
          <span className={`${styles.sectionTitle} page-title`}>Sessions to file</span>
          <span className={styles.toFileCount}>{guesses.length + filings.length}</span>
        </summary>
        <p className={styles.muted}>
          Chats the session filer filed as a guess, the least sure first, and then chats it found no project for. Say
          whether each guess is right, or move it. When you make a new project, the filer tries it against the chats it
          could not place.
        </p>
        {error && <p className={styles.error}>{error}</p>}
        <ul className={styles.suggestionList}>
          {guesses.map((guess) => {
            const name = guess.sessionLabel || guess.sessionId
            return (
              <li key={guess.filingId} className={`${styles.suggestion} ${styles.toFileRow}`} data-session-filing-id={guess.filingId}>
                <div className={styles.suggestionText}>
                  <AddressedButton href={sessionAddress(guess.sessionId)} className={styles.cardName} onPress={() => onSelectSession(guess.sessionId)} title="Open this chat">
                    {name}
                  </AddressedButton>
                  <div>Filed under {guess.projectName}, at {guess.odds} odds.</div>
                  {guess.why && <div className={styles.muted}>{guess.why}</div>}
                  <div className={`${styles.muted} ${styles.mono}`}>{guess.sessionId} · {guess.filingId}</div>
                </div>
                <div className={styles.toFileButtons}>
                  <button type="button" className="bc-ctrl-btn" disabled={busy} onClick={() => onFile(guess.filingId, null)}
                    title={`Keep it under ${guess.projectName}`}>
                    {busyFilingId === guess.filingId ? '…' : 'Right'}
                  </button>
                  {guess.runnerUp && (
                    <button type="button" className="bc-ctrl-btn" disabled={busy} onClick={() => onFile(guess.filingId, guess.runnerUp?.id ?? null)}
                      title={`The filer's next pick: ${guess.runnerUpName}`}>
                      Move to {guess.runnerUp.name}
                    </button>
                  )}
                  <select className={styles.textInput} value="" disabled={busy} aria-label={`Move ${name} to another project`}
                    onChange={(e) => { if (e.target.value) onFile(guess.filingId, e.target.value) }}>
                    <option value="">Another project…</option>
                    <ProjectOptions rows={tree} />
                  </select>
                </div>
              </li>
            )
          })}
          {filings.map((filing) => {
            const proposed = projectsById.get(filing.project_id)
            const odds = sessionFilingOdds(filing)
            const name = filing.session_label || filing.session_id
            return (
              <li key={filing.id} className={`${styles.suggestion} ${styles.toFileRow}`} data-session-filing-id={filing.id}>
                <div className={styles.suggestionText}>
                  <AddressedButton href={sessionAddress(filing.session_id)} className={styles.cardName} onPress={() => onSelectSession(filing.session_id)} title="Open this chat">
                    {name}
                  </AddressedButton>
                  {filing.goal && <div>{filing.goal}</div>}
                  {filing.why && <div className={styles.muted}>{filing.why}</div>}
                  <div className={`${styles.muted} ${styles.mono}`}>{filing.session_id} · {filing.id} · {filing.model}</div>
                </div>
                <div className={styles.toFileButtons}>
                  {proposed && (
                    <button type="button" className="bc-ctrl-btn" disabled={busy} onClick={() => onFile(filing.id, null)}
                      title={`The filer's pick, at ${odds} odds`}>
                      {busyFilingId === filing.id ? '…' : `File under ${projectPathName(proposed, projectsById)} (${odds})`}
                    </button>
                  )}
                  <select className={styles.textInput} value="" disabled={busy} aria-label={`File ${name} under a project`}
                    onChange={(e) => { if (e.target.value) onFile(filing.id, e.target.value) }}>
                    <option value="">{proposed ? 'Another project…' : 'File under project…'}</option>
                    <ProjectOptions rows={tree} />
                  </select>
                  <button type="button" className="bc-ctrl-btn" disabled={busy} onClick={() => onLeaveUnfiled(filing.id)}
                    title="Leave this chat unfiled. The filer asks again only if the chat's goal changes.">
                    Leave unfiled
                  </button>
                </div>
              </li>
            )
          })}
        </ul>
      </details>
    </section>
  )
}
