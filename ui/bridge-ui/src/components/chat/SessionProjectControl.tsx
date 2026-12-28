import { useMemo, useRef, useState } from 'react'
import type { JSX } from 'react'
import { useLoadedSessionsById } from '@kayushkin/chat-core'
import { useProjectStore } from '../../useProjectStore'
import { FILED_BY } from '../../useProjectStore'
import {
  chatKindText,
  projectPathName,
  projectTree,
  proposedFilingBySession,
  sessionFilingGuess,
  sessionFilingProposal,
  sessionFilings,
  sessionProjectPlace,
  sessionsFiledByProject,
  type SessionProjectSubject,
} from '../../projects'
import { SessionFilingNote } from './SessionFilingProposal'
import { projectPickerRows } from '../../sessionHeader'
import { LineIcon } from './LineIcon'
import { useCloseOnOutsideOrEscape, useHeightLeftInWindow } from './useHeaderPopup'
import styles from './Chat.module.css'

// Which project the open session is filed under in project-store, and the
// picker that files it, moves it, or takes it out. It is drawn twice: in the
// header row as a folder and the project's name before the session name, and
// as a Project line in the header's ⋯ menu, which is there at every width
// while the row's copy folds to the folder alone and then away. Either opens
// the same list: a search box, every project with the number of sessions
// filed under it, and "No project". An area, a project that takes no chats, is
// a heading over what sits under it and cannot be picked. Moving writes the new link before deleting
// the old one, so a refusal leaves the session where it was; the refusal is
// shown verbatim. Drawn only when the host proxies project-store.
//
// A session another session started, with no filing of its own, sits under the
// project of the session that started it (`sessionProjectPlace`), and the
// control says so: that project's name, marked as taken from the starter, with
// nothing ticked in the list, since picking one there files this session itself.
//
// A chat the session filer filed as a guess, or found no project for, says so:
// a question mark after the project's name on the row, and at the top of the
// list what the filer thought and why, with the decisions that need no list.
// While the filing is open, picking a project in the list accepts the filing
// with that project, and "No project" dismisses it, so project-store records the
// decision rather than a bare link beside an undecided filing.

/** The picker's value for "filed nowhere". No project id is empty. */
const NOT_FILED = ''

export function SessionProjectControl({
  session,
  placement,
}: {
  /** The open session: its id, what started it and what kind it is, which
   *  together decide the project it sits under (its summary carries all four). */
  session: SessionProjectSubject
  /** `row`: the folder before the session name, its list in a pop-up under it.
   *  `menu`: the Project line of the ⋯ menu, its list opening in the menu. */
  placement: 'row' | 'menu'
}): JSX.Element | null {
  const { sessionId } = session
  const { enabled, loaded, projects, sessionLinks, proposedFilings, sessionIdsWithNothingToFile, moveSession, decideSessionFiling } = useProjectStore()
  const loadedSessionsById = useLoadedSessionsById()
  const [open, setOpen] = useState(false)
  const [search, setSearch] = useState('')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const wrapRef = useRef<HTMLSpanElement | null>(null)
  const panelRef = useRef<HTMLDivElement | null>(null)
  const close = () => {
    setOpen(false)
    setSearch('')
  }
  // The menu's list is part of the menu, which closes itself.
  useCloseOnOutsideOrEscape(wrapRef, open && placement === 'row', close)
  const heightLeft = useHeightLeftInWindow(panelRef, open && placement === 'row')

  const projectsById = useMemo(() => new Map(projects.map((p) => [p.id, p])), [projects])
  const tree = useMemo(() => projectTree(projects), [projects])
  const filingsBySession = useMemo(() => sessionFilings(sessionLinks), [sessionLinks])
  const filings = useMemo(() => filingsBySession.get(sessionId) ?? [], [filingsBySession, sessionId])
  const place = useMemo(
    () => sessionProjectPlace(session, filingsBySession, projectsById, sessionIdsWithNothingToFile, (id) => loadedSessionsById.get(id)),
    [session, filingsBySession, projectsById, sessionIdsWithNothingToFile, loadedSessionsById],
  )
  const rows = useMemo(
    () => projectPickerRows(tree, sessionsFiledByProject(sessionLinks), search),
    [tree, sessionLinks, search],
  )
  const guess = useMemo(() => sessionFilingGuess(filings, projectsById), [filings, projectsById])
  const chatKind = chatKindText(filings)
  const waitingFiling = useMemo(() => proposedFilingBySession(proposedFilings).get(sessionId), [proposedFilings, sessionId])

  if (!enabled || !loaded) return null

  const filedUnder = filings.map((l) => projectsById.get(l.project_id)).filter((p) => p !== undefined)
  const current = filedUnder[0]?.id ?? NOT_FILED
  // The projects of the session that started this one, when this one has no
  // filing of its own.
  const takenFromStarter =
    place.kind === 'projects' && place.filedSessionId !== sessionId
      ? place.projectIds.map((id) => projectsById.get(id)).filter((p) => p !== undefined)
      : []
  const shownUnder = filedUnder.length ? filedUnder : takenFromStarter
  // The filer's waiting proposal, for a session nothing files yet.
  const proposal = waitingFiling && shownUnder.length === 0 ? sessionFilingProposal(waitingFiling, projectsById) : null
  const namesOf = (list: typeof shownUnder) => list.map((p) => `${projectPathName(p, projectsById)} (${p.id})`).join(', ')
  const title = filedUnder.length
    ? guess
      ? `${guess.summary} Open this to keep it there or move it.`
      : `Filed under ${namesOf(filedUnder)}. Pick another project to move it.`
    : takenFromStarter.length && place.kind === 'projects'
      ? `Under ${namesOf(takenFromStarter)}, the project of the session that started it (${place.filedSessionId}). Pick a project to file this session itself.`
      : proposal
        ? `${proposal.summary} Open this to file it, pick another project, or leave it unfiled.`
        : 'File this session under a project'

  // The filing a pick decides, while the filer left one open.
  const openFilingId = guess?.filingId ?? proposal?.filing.id ?? null

  const choose = (next: string) => {
    if (next === current) {
      close()
      return
    }
    setSaving(true)
    setError(null)
    const written =
      openFilingId === null
        ? moveSession(sessionId, next === NOT_FILED ? null : next)
        : next === NOT_FILED
          ? decideSessionFiling(openFilingId, 'dismiss', null, FILED_BY)
          : decideSessionFiling(openFilingId, 'accept', next, FILED_BY)
    written
      .then(close)
      .catch((e: unknown) => setError(e instanceof Error ? e.message : String(e)))
      .finally(() => setSaving(false))
  }

  const list = open && (
    <div
      ref={panelRef}
      className={placement === 'row' ? `bc-header-popup ${styles.projectPickerPanel}` : styles.projectPickerInline}
      role="dialog"
      aria-label="File this session under a project"
      style={placement === 'row' && heightLeft !== undefined ? { maxHeight: heightLeft } : undefined}
    >
      {(guess || proposal) && (
        <SessionFilingNote
          filing={guess ? { guess } : { proposal: proposal! }}
          decide={decideSessionFiling}
          decidedBy={FILED_BY}
          onDecided={close}
        />
      )}
      <input
        className={styles.projectPickerSearch}
        type="search"
        placeholder="Find a project…"
        aria-label="Find a project"
        value={search}
        onChange={(e) => setSearch(e.target.value)}
        autoFocus={placement === 'row'}
      />
      <div className={styles.projectPickerList} role="listbox" aria-label="Projects">
        {rows.map((row) => row.project.takes_chats ? (
          <button
            key={row.project.id}
            type="button"
            role="option"
            aria-selected={row.project.id === current}
            className={styles.projectPickerOption}
            style={{ paddingLeft: 8 + row.depth * 14 }}
            disabled={saving}
            title={`${projectPathName(row.project, projectsById)} (${row.project.id})${row.project.chat_scope ? `. ${row.project.chat_scope}` : ''}`}
            onClick={() => choose(row.project.id)}
          >
            <span className={styles.projectPickerTick} aria-hidden>{row.project.id === current ? '✓' : ''}</span>
            <span className={styles.projectPickerName}>{row.name}</span>
            <span className={styles.projectPickerCount} title={`${row.sessionCount} sessions filed here`}>{row.sessionCount}</span>
          </button>
        ) : (
          <div key={row.project.id} role="presentation" className={styles.projectPickerHeading} style={{ paddingLeft: 8 + row.depth * 14 }}
            title={`${projectPathName(row.project, projectsById)} (${row.project.id}) groups other projects and takes no chats`}>
            {row.name}
          </div>
        ))}
        {rows.length === 0 && <div className={styles.projectPickerEmpty}>No project matches.</div>}
        <button
          type="button"
          role="option"
          aria-selected={current === NOT_FILED}
          className={`${styles.projectPickerOption} ${styles.projectPickerNone}`}
          disabled={saving}
          onClick={() => choose(NOT_FILED)}
        >
          <span className={styles.projectPickerTick} aria-hidden>{current === NOT_FILED ? '✓' : ''}</span>
          <span className={styles.projectPickerName}>{filedUnder.length ? 'No project (take it out)' : 'No project'}</span>
        </button>
      </div>
      {chatKind && <div className={styles.projectPickerKind}>Kind of chat: {chatKind}</div>}
      {error && (
        <div className={styles.projectFilingError} role="alert" title={error}>
          {error}
        </div>
      )}
    </div>
  )

  const name = guess ? `${guess.project.name}?` : shownUnder[0]?.name ?? (proposal?.project ? `${proposal.project.name}?` : 'No project')
  const toggle = (
    <button
      type="button"
      className={`${styles.projectPickerToggle}${open ? ` ${styles.projectPickerToggleOpen}` : ''}`}
      data-filed={shownUnder.length > 0 || undefined}
      data-filed-through-starter={(filedUnder.length === 0 && takenFromStarter.length > 0) || undefined}
      data-filing-guessed={guess ? '' : undefined}
      data-filing-proposed={proposal ? (proposal.project ? 'project' : 'none') : undefined}
      aria-haspopup="dialog"
      aria-expanded={open}
      aria-label={`Project this session is filed under: ${name}`}
      title={title}
      disabled={saving}
      onClick={() => (open ? close() : setOpen(true))}
    >
      <LineIcon name="folder" small />
      <span className={styles.projectPickerToggleName}>{name}</span>
      {shownUnder.length > 1 && <span className={styles.projectPickerToggleMore}>+{shownUnder.length - 1}</span>}
      <span className={styles.projectPickerToggleCaret}><LineIcon name="caret" small /></span>
    </button>
  )

  if (placement === 'menu') {
    return (
      <div className={styles.detailsSection}>
        <span className={styles.detailsSectionLabel}>Project</span>
        {toggle}
        {list}
      </div>
    )
  }
  return (
    <span className={`bc-header-project ${styles.projectPicker}`} ref={wrapRef}>
      {toggle}
      {list}
    </span>
  )
}
