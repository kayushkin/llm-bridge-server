import { memo, useState } from 'react'
import type { JSX } from 'react'
import type { ProjectTreeRow, SessionFilingGuess, SessionFilingProposal } from '../../projects'
import type { DecideSessionFiling } from '../../useProjectStore'
import { tooltip } from '../../tooltip'
import { ProjectOptions } from './ProjectOptions'
import styles from './Chat.module.css'

// What project-store's session filer left open about a chat, where the person
// already looks: a line under the chat's row in the sidebar, and a note at the
// top of the header's project list. There are two kinds:
//
//   - a guess: the filer filed the chat under its best pick at low odds. The
//     line says so and offers its next pick, any other project, and ✓ to say
//     the guess is right.
//   - a proposal: no project covers the chat, so it sits in "Not filed" with a
//     list of projects to pick from and ✕ to leave it there.
//
// Until 2026-12-28 the filer filed nothing it was not sure of and left every
// such chat as a proposal; none of the first 166 was ever decided. So a guess
// is filed first and asked about second.
//
// Both decide through `useProjectStore().decideSessionFiling`, which is
// project-store's own accept and dismiss routes: nothing is filed here by
// another road. A refusal is shown verbatim.

/** Who a decision made on a sidebar row names in project-store's `decided_by`. */
export const SIDEBAR_FILING_AUTHOR = 'bridge-ui chat sidebar'

const LEAVE_UNFILED_HINT = 'Leave it unfiled. The filer asks again only if the chat’s goal changes.'

function messageOf(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

/** One decision at a time, with the store's refusal kept to show. `onDecided`
 *  runs once project-store has the decision. */
function useFilingDecision(
  filingId: string,
  decide: DecideSessionFiling,
  decidedBy: string,
  onDecided?: () => void,
): { busy: boolean; error: string | null; run: (decision: 'accept' | 'dismiss', projectId: string | null) => void } {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const run = (decision: 'accept' | 'dismiss', projectId: string | null): void => {
    setBusy(true)
    setError(null)
    decide(filingId, decision, projectId, decidedBy)
      .then(onDecided)
      .catch((e: unknown) => setError(messageOf(e)))
      .finally(() => setBusy(false))
  }
  return { busy, error, run }
}

function RefusalOnRow({ error }: { error: string }): JSX.Element {
  return (
    <span className={styles.filingProposalError} role="alert" {...tooltip(error)}>
      {error}
    </span>
  )
}

/** The line under the row of a chat the filer filed as a guess: its odds, the
 *  filer's next pick as a one-click move, a list of every other project, and ✓
 *  to confirm. */
export const SessionFilingGuessLine = memo(function SessionFilingGuessLine({
  guess,
  namesItsProject = false,
  sessionName,
  projectTreeRows,
  decide,
}: {
  guess: SessionFilingGuess
  /** Whether the line says which project was guessed, where the header above does not. */
  namesItsProject?: boolean
  sessionName: string
  /** Every project in tree order, for the list of other places. */
  projectTreeRows: readonly ProjectTreeRow[]
  decide: DecideSessionFiling
}): JSX.Element {
  const { busy, error, run } = useFilingDecision(guess.filingId, decide, SIDEBAR_FILING_AUTHOR)
  return (
    <div
      className={`bc-session-filing-guess ${styles.filingProposal}`}
      data-session-filing-id={guess.filingId}
      data-session-id={guess.sessionId}
    >
      {namesItsProject ? (
        <span className={styles.filingProposalText} {...tooltip(guess.summary)}>
          <span className={styles.filingProposalName}>{guess.project.name}?</span>
          <span className={styles.filingProposalOdds}>{guess.odds}</span>
        </span>
      ) : (
        <span className={styles.filingProposalOdds} {...tooltip(guess.summary)}>
          {guess.odds} sure
        </span>
      )}
      {guess.runnerUp && (
        <button
          type="button"
          className={`${styles.filingProposalButton} ${styles.filingGuessMove}`}
          disabled={busy}
          aria-label={`Move ${sessionName} to ${guess.runnerUpName}`}
          {...tooltip(`Move this chat to ${guess.runnerUpName}, the filer’s next pick`)}
          onClick={() => run('accept', guess.runnerUp?.id ?? null)}
        >
          → {guess.runnerUp.name}
        </button>
      )}
      <select
        className={guess.runnerUp ? `${styles.filingProposalSelect} ${styles.filingGuessSelect}` : styles.filingProposalSelect}
        value=""
        disabled={busy}
        aria-label={`Move ${sessionName} to another project`}
        {...tooltip('Move this chat to another project')}
        onChange={(e) => {
          if (e.target.value) run('accept', e.target.value)
        }}
      >
        {/* Beside a next pick the list is only a mark, so the pick's name has the room. */}
        <option value="">{guess.runnerUp ? '⋯' : 'Move…'}</option>
        <ProjectOptions rows={projectTreeRows} />
      </select>
      <button
        type="button"
        className={styles.filingProposalButton}
        disabled={busy}
        aria-label={`${sessionName} belongs under ${guess.projectName}`}
        {...tooltip(`${guess.projectName} is right`)}
        onClick={() => run('accept', null)}
      >
        {busy ? '…' : '✓'}
      </button>
      {error && <RefusalOnRow error={error} />}
    </div>
  )
})

/** The line under the row of a chat no project covers: a list of projects to
 *  pick from and ✕ to leave the chat unfiled. A proposal from before
 *  2026-12-28 can name a project, and then offers that one with File. */
export const SessionFilingProposalLine = memo(function SessionFilingProposalLine({
  proposal,
  sessionName,
  projectTreeRows,
  decide,
}: {
  proposal: SessionFilingProposal
  sessionName: string
  /** Every project in tree order, for the list a proposal with no project offers. */
  projectTreeRows: readonly ProjectTreeRow[]
  decide: DecideSessionFiling
}): JSX.Element {
  const { busy, error, run } = useFilingDecision(proposal.filing.id, decide, SIDEBAR_FILING_AUTHOR)
  return (
    <div
      className={`bc-session-filing-proposal ${styles.filingProposal}`}
      data-session-filing-id={proposal.filing.id}
      data-session-id={proposal.filing.session_id}
    >
      {proposal.project ? (
        <>
          <span className={styles.filingProposalText} {...tooltip(proposal.summary)}>
            <span className={styles.filingProposalName}>{proposal.projectName}?</span>
            <span className={styles.filingProposalOdds}>{proposal.odds}</span>
          </span>
          <button
            type="button"
            className={styles.filingProposalButton}
            disabled={busy}
            aria-label={`File ${sessionName} under ${proposal.projectName}`}
            {...tooltip(`File this chat under ${proposal.projectName}`)}
            onClick={() => run('accept', null)}
          >
            {busy ? '…' : 'File'}
          </button>
        </>
      ) : (
        <select
          className={styles.filingProposalSelect}
          value=""
          disabled={busy}
          aria-label={`File ${sessionName} under a project`}
          {...tooltip(proposal.summary)}
          onChange={(e) => {
            if (e.target.value) run('accept', e.target.value)
          }}
        >
          <option value="">No project fits. File under…</option>
          <ProjectOptions rows={projectTreeRows} />
        </select>
      )}
      <button
        type="button"
        className={styles.filingProposalButton}
        disabled={busy}
        aria-label={`Leave ${sessionName} unfiled`}
        {...tooltip(LEAVE_UNFILED_HINT)}
        onClick={() => run('dismiss', null)}
      >
        ✕
      </button>
      {error && <RefusalOnRow error={error} />}
    </div>
  )
})

/** The note at the top of the header's project list: what the filer guessed or
 *  could not place, and why, with the decisions that need no list. Picking any
 *  project in the list below decides the filing with that project instead. */
export function SessionFilingNote({
  filing,
  decide,
  decidedBy,
  onDecided,
}: {
  filing: { guess: SessionFilingGuess } | { proposal: SessionFilingProposal }
  decide: DecideSessionFiling
  decidedBy: string
  onDecided: () => void
}): JSX.Element {
  const filingId = 'guess' in filing ? filing.guess.filingId : filing.proposal.filing.id
  const { busy, error, run } = useFilingDecision(filingId, decide, decidedBy, onDecided)
  const why = 'guess' in filing ? filing.guess.why : filing.proposal.filing.why
  return (
    <div className={`bc-session-filing-note ${styles.projectProposal}`} data-session-filing-id={filingId}>
      <div className={styles.projectProposalText}>
        {'guess' in filing ? (
          <>
            The session filer guessed <strong>{filing.guess.projectName}</strong> ({filing.guess.odds}). Is it right?
          </>
        ) : filing.proposal.project ? (
          <>
            The session filer suggests <strong>{filing.proposal.projectName}</strong> ({filing.proposal.odds}).
          </>
        ) : (
          <>The session filer found no project that covers this chat. Pick one below.</>
        )}
        {why && <span className={styles.projectProposalWhy}> {why}</span>}
      </div>
      <div className={styles.projectProposalButtons}>
        {'guess' in filing ? (
          <>
            <button type="button" className="bc-ctrl-btn" disabled={busy} onClick={() => run('accept', null)}>
              Yes, keep it here
            </button>
            {filing.guess.runnerUp && (
              <button type="button" className="bc-ctrl-btn" disabled={busy} title={filing.guess.runnerUpName}
                onClick={() => run('accept', filing.guess.runnerUp?.id ?? null)}>
                Move to {filing.guess.runnerUp.name}
              </button>
            )}
          </>
        ) : (
          <>
            {filing.proposal.project && (
              <button type="button" className="bc-ctrl-btn" disabled={busy} onClick={() => run('accept', null)}>
                File under {filing.proposal.project.name}
              </button>
            )}
            <button type="button" className="bc-ctrl-btn" disabled={busy} title={LEAVE_UNFILED_HINT} onClick={() => run('dismiss', null)}>
              Leave unfiled
            </button>
          </>
        )}
      </div>
      {error && (
        <div className={styles.projectFilingError} role="alert" title={error}>
          {error}
        </div>
      )}
    </div>
  )
}
