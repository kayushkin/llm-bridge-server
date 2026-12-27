import { memo, useState } from 'react'
import type { JSX } from 'react'
import type { ProjectTreeRow, SessionFilingProposal } from '../../projects'
import type { DecideSessionFiling } from '../../useProjectStore'
import { tooltip } from '../../tooltip'
import styles from './Chat.module.css'

// A chat's waiting filing, where the person already looks: the line under its
// row in the sidebar's "Not filed" group, and the note at the top of the
// header's project list. project-store's session filer leaves a proposal when
// it is not sure enough of a project to file the chat by itself; until
// 2026-12-26 the only place to decide one was the "Sessions to file" list on
// the Projects page, and none of the first 166 was ever decided.
//
// Both draw `sessionFilingProposal` (`projects.ts`) and decide through
// `useProjectStore().decideSessionFiling`, which is project-store's own accept
// and dismiss routes: nothing is filed here by another road. A refusal is
// shown verbatim.

/** Who a decision made on a sidebar row names in project-store's `decided_by`. */
export const SIDEBAR_FILING_AUTHOR = 'bridge-ui chat sidebar'

const LEAVE_UNFILED_HINT = 'Leave it unfiled. The filer asks again only if the chat’s goal changes.'

function messageOf(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

/** One decision at a time, with the store's refusal kept to show. */
function useFilingDecision(
  proposal: SessionFilingProposal,
  decide: DecideSessionFiling,
  decidedBy: string,
): { busy: boolean; error: string | null; run: (decision: 'accept' | 'dismiss', projectId: string | null) => void } {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const run = (decision: 'accept' | 'dismiss', projectId: string | null): void => {
    setBusy(true)
    setError(null)
    decide(proposal.filing.id, decision, projectId, decidedBy)
      .catch((e: unknown) => setError(messageOf(e)))
      .finally(() => setBusy(false))
  }
  return { busy, error, run }
}

/** The line under a chat's row: the proposed project and its odds with File,
 *  or a list of projects to pick from when the filer proposed none, and ✕ to
 *  leave the chat unfiled. */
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
  const { busy, error, run } = useFilingDecision(proposal, decide, SIDEBAR_FILING_AUTHOR)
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
          {projectTreeRows.map(({ project, depth }) => (
            <option key={project.id} value={project.id}>
              {'  '.repeat(depth)}
              {project.name}
            </option>
          ))}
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
      {error && (
        <span className={styles.filingProposalError} role="alert" {...tooltip(error)}>
          {error}
        </span>
      )}
    </div>
  )
})

/** The note at the top of the header's project list: what the filer proposes
 *  and why, with File under it and Leave unfiled. Picking any project in the
 *  list below accepts the filing with that project instead. */
export function SessionFilingProposalNote({
  proposal,
  decide,
  decidedBy,
  onDecided,
}: {
  proposal: SessionFilingProposal
  decide: DecideSessionFiling
  decidedBy: string
  onDecided: () => void
}): JSX.Element {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const run = (decision: 'accept' | 'dismiss'): void => {
    setBusy(true)
    setError(null)
    decide(proposal.filing.id, decision, null, decidedBy)
      .then(onDecided)
      .catch((e: unknown) => setError(messageOf(e)))
      .finally(() => setBusy(false))
  }
  return (
    <div className={`bc-session-filing-note ${styles.projectProposal}`} data-session-filing-id={proposal.filing.id}>
      <div className={styles.projectProposalText}>
        {proposal.project ? (
          <>
            The session filer suggests <strong>{proposal.projectName}</strong> ({proposal.odds}).
          </>
        ) : (
          <>The session filer found no project that fits. Pick one below.</>
        )}
        {proposal.filing.why && <span className={styles.projectProposalWhy}> {proposal.filing.why}</span>}
      </div>
      <div className={styles.projectProposalButtons}>
        {proposal.project && (
          <button type="button" className="bc-ctrl-btn" disabled={busy} onClick={() => run('accept')}>
            File under {proposal.project.name}
          </button>
        )}
        <button type="button" className="bc-ctrl-btn" disabled={busy} title={LEAVE_UNFILED_HINT} onClick={() => run('dismiss')}>
          Leave unfiled
        </button>
      </div>
      {error && (
        <div className={styles.projectFilingError} role="alert" title={error}>
          {error}
        </div>
      )}
    </div>
  )
}
