import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type { JSX, ReactNode, SyntheticEvent } from 'react'
import { Link } from 'react-router-dom'
import { readRetryingUnanswered, UnansweredReadError, UNANSWERED_READ_RECHECK_MS } from '@kayushkin/chat-core'
import type {
  ChangeProposal,
  LaterCheck,
  ProposalDecisionKind,
  ProposalList,
  ReviewRun,
  ReviewRunList,
  TimeLaterCheck,
  TimeTable,
  Vocabulary,
} from '@kayushkin/session-review-types'
import {
  DecisionAccept,
  DecisionDismiss,
  DecisionRecordApplied,
  DefaultTimeTableDays,
  ProposalDrafting,
} from '@kayushkin/session-review-types'
import { useBridgeConfig } from '../context'
import type { PollSnapshot } from '../sharedPoll'
import {
  PROPOSALS_READ_LIMIT,
  TIME_TABLE_WINDOW_CHOICES_DAYS,
  acceptProposalBody,
  answeredValue,
  countText,
  decisionControlDrawn,
  decisionControlName,
  decisionsMade,
  describedKind,
  dismissProposalBody,
  draftingText,
  evidenceRunsText,
  failureGroupRows,
  failureShareText,
  formatLocalTime,
  formatPValue,
  formatReviewDuration,
  laterCheckWindowsCompared,
  measurementText,
  moreStepKindsText,
  postSessionReviewWrite,
  proposalAim,
  proposalControls,
  proposalElementId,
  proposalFailureText,
  proposalSections,
  proposalsShown,
  proposedCount,
  readReviewRun,
  recordAppliedBody,
  runToShow,
  sessionReviewProposalDecisionPath,
  sessionReviewRunsPath,
  sessionReviewUnavailable,
  startRunBody,
  stepKindTimeHoverText,
  timeLaterCheckMedianText,
  timeTableView,
  timeWasteGroupRows,
  wholeUtcDaysText,
  wordsOf,
  writeFailureText,
  type DescribedValue,
  type KeyPart,
  type KindTimeRow,
  type ProposalAim,
  type SessionReviewRead,
  type StateTimeRow,
  type StepKindsOfRow,
  type TimeTableView,
} from '../sessionReview'
import { tooltip } from '../tooltip'
import type { FetchFn } from '../types'
import { useBridgeHarnesses } from '../useBridgeHarnesses'
import { useSessionReviewReads } from '../useSessionReview'
import { ReferenceMarkdown, TextWithReferenceChips } from './chat/ReferenceText'
import chatStyles from './chat/Chat.module.css'
import styles from './BridgeSessionReview.module.css'

/**
 * Session review: what finished chats teach, beside the signals page.
 *
 * Three parts. Proposals, the changes a run drafted, for a person to accept,
 * dismiss or record as applied. The latest run, its failure groups and its
 * groups of lost time, each opening its evidence. Where the time went, the
 * time table of a window of whole UTC days. Every rule that needs no React is
 * in `src/sessionReview.ts`, and the reads are shared polls in
 * `src/useSessionReview.ts`.
 */

const PARTS = ['Proposals', 'Latest run', 'Where the time went'] as const
type Part = (typeof PARTS)[number]

type HarnessLabel = (harness: string) => string

export function BridgeSessionReview(): JSX.Element {
  const { fetch: fetchFn, basePath, routes } = useBridgeConfig()
  const [part, setPart] = useState<Part>('Proposals')
  const [windowDays, setWindowDays] = useState<number>(DefaultTimeTableDays)
  const reads = useSessionReviewReads(windowDays)
  const { harnessMap } = useBridgeHarnesses()
  const harnessLabel = useCallback<HarnessLabel>(harness => harnessMap.get(harness)?.label || harness, [harnessMap])
  const vocabulary = answeredValue(reads.vocabulary.data)

  // A decision's answer is drawn at once, before the list is read again.
  const [answeredProposals, setAnsweredProposals] = useState<ReadonlyMap<string, ChangeProposal>>(() => new Map())
  const keepAnsweredProposal = useCallback((proposal: ChangeProposal) => {
    setAnsweredProposals(current => new Map(current).set(proposal.id, proposal))
  }, [])
  const listedProposals = answeredValue(reads.proposals.data)?.proposals ?? null
  const proposals = useMemo(
    () => (listedProposals === null ? null : proposalsShown(listedProposals, answeredProposals)),
    [listedProposals, answeredProposals],
  )

  const evidence = useRunEvidence(fetchFn, basePath)
  const [startedRun, setStartedRun] = useState<ReviewRun | null>(null)
  const [startingRun, setStartingRun] = useState(false)
  const [startRunFailure, setStartRunFailure] = useState<string | null>(null)
  const { refreshLatestRun, refreshProposals } = reads
  const keepRunEvidence = evidence.keep
  const startRun = useCallback(async () => {
    setStartingRun(true)
    setStartRunFailure(null)
    const outcome = await postSessionReviewWrite<ReviewRun>(fetchFn, sessionReviewRunsPath(basePath), startRunBody())
    setStartingRun(false)
    if (outcome.outcome === 'answered') {
      setStartedRun(outcome.value)
      keepRunEvidence(outcome.value)
      void refreshLatestRun()
      void refreshProposals()
      return
    }
    setStartRunFailure(writeFailureText(outcome))
    if (outcome.outcome === 'unanswered') void refreshLatestRun()
  }, [fetchFn, basePath, keepRunEvidence, refreshLatestRun, refreshProposals])

  // Every part stays mounted, so the card is in the page when its part shows.
  const showProposal = useCallback((proposalId: string) => {
    setPart('Proposals')
    requestAnimationFrame(() => document.getElementById(proposalElementId(proposalId))?.scrollIntoView({ block: 'start' }))
  }, [])

  const unavailable = sessionReviewUnavailable([reads.vocabulary.data, reads.proposals.data, reads.latestRun.data, reads.timeTable.data])

  return (
    <div className={chatStyles.signalsRoute}>
      <div className={`${chatStyles.signalsPage} ${styles.page}`} role="region" aria-label="Session review" data-session-review-page="">
        <div className={`${chatStyles.signalsPageHeader} ${styles.wide}`}>
          <h2 className={chatStyles.signalsPageTitle} data-session-review-title="">Session review</h2>
          <span className={chatStyles.signalsPageSpacer} />
          <button type="button" className="bc-ctrl-btn" onClick={reads.refreshAll}>Refresh</button>
          {routes.signals && <Link className="bc-ctrl-btn" to={routes.signals}>Back to signals</Link>}
        </div>
        {unavailable ? (
          <div className={`${chatStyles.signalsPageBody} ${styles.wide}`}>
            <p className={styles.unavailable} role="status">
              {unavailable.kind === 'off'
                ? <>Session review is off on this server. {unavailable.message}</>
                : 'This bridge server was built before session review, so it has no routes for it.'}
            </p>
          </div>
        ) : (
          <>
            <div className={`${chatStyles.signalGroups} ${styles.wide}`} data-session-review-tabs="" role="group" aria-label="Parts of the session review">
              {PARTS.map(label => (
                <button type="button" key={label} aria-pressed={label === part} onClick={() => setPart(label)}
                  {...(label === 'Proposals' && proposals !== null ? tooltip(`${countText(proposedCount(proposals), 'proposal')} waiting on a decision`) : {})}>
                  {label}
                  {label === 'Proposals' && proposals !== null && <span>{proposedCount(proposals)}</span>}
                </button>
              ))}
            </div>
            {reads.vocabulary.error !== null && (
              <p className={`${styles.error} ${styles.banner}`} role="alert">
                {reads.vocabulary.error}. Kinds are shown as the server sent them.
              </p>
            )}
            <div className={`${chatStyles.signalsPageBody} ${styles.wide}`} hidden={part !== 'Proposals'}>
              <ProposalsPart
                read={reads.proposals}
                proposals={proposals}
                vocabulary={vocabulary}
                harnessLabel={harnessLabel}
                onAnswered={keepAnsweredProposal}
                refreshProposals={refreshProposals}
              />
            </div>
            <div className={`${chatStyles.signalsPageBody} ${styles.wide}`} hidden={part !== 'Latest run'}>
              <LatestRunPart
                read={reads.latestRun}
                startedRun={startedRun}
                startingRun={startingRun}
                startRunFailure={startRunFailure}
                onStartRun={() => void startRun()}
                vocabulary={vocabulary}
                harnessLabel={harnessLabel}
                evidence={evidence.byRun}
                onOpenEvidence={evidence.read}
                onShowProposal={showProposal}
              />
            </div>
            <div className={`${chatStyles.signalsPageBody} ${styles.wide}`} hidden={part !== 'Where the time went'}>
              <TimePart read={reads.timeTable} windowDays={windowDays} onWindowDays={setWindowDays} vocabulary={vocabulary} />
            </div>
          </>
        )}
      </div>
    </div>
  )
}

// ---- Run evidence ------------------------------------------------------------

type RunEvidence =
  | { readonly state: 'reading' }
  | { readonly state: 'read'; readonly run: ReviewRun }
  | { readonly state: 'failed'; readonly error: string }

/** One read of a run with its evidence, made when a person first opens one of
 *  its groups and kept while the page is open. A read that got no answer is
 *  asked again every UNANSWERED_READ_RECHECK_MS, as its error says. */
function useRunEvidence(fetchFn: FetchFn, basePath: string) {
  const [byRun, setByRun] = useState<ReadonlyMap<string, RunEvidence>>(() => new Map())
  const reading = useRef(new Set<string>())
  const recheckTimers = useRef(new Map<string, ReturnType<typeof setTimeout>>())
  useEffect(() => {
    const timers = recheckTimers.current
    return () => {
      for (const timer of timers.values()) clearTimeout(timer)
      timers.clear()
    }
  }, [])

  const settle = useCallback((runId: string, evidence: RunEvidence) => {
    setByRun(current => new Map(current).set(runId, evidence))
  }, [])

  const read = useCallback(function readRunEvidence(runId: string) {
    if (reading.current.has(runId)) return
    const timer = recheckTimers.current.get(runId)
    if (timer !== undefined) {
      clearTimeout(timer)
      recheckTimers.current.delete(runId)
    }
    reading.current.add(runId)
    settle(runId, { state: 'reading' })
    readRetryingUnanswered(() => readReviewRun(fetchFn, basePath, runId)).then(
      run => settle(runId, { state: 'read', run }),
      (err: unknown) => {
        reading.current.delete(runId)
        settle(runId, { state: 'failed', error: err instanceof Error ? err.message : String(err) })
        if (err instanceof UnansweredReadError) {
          recheckTimers.current.set(runId, setTimeout(() => {
            recheckTimers.current.delete(runId)
            readRunEvidence(runId)
          }, UNANSWERED_READ_RECHECK_MS))
        }
      },
    )
  }, [fetchFn, basePath, settle])

  /** A run this page started: its answer carries the evidence already. */
  const keep = useCallback((run: ReviewRun) => {
    reading.current.add(run.id)
    settle(run.id, { state: 'read', run })
  }, [settle])

  return { byRun, read, keep }
}

// ---- Shared pieces -------------------------------------------------------------

/** A session id, verbatim, linking to its chat. */
function SessionLink({ sessionId }: { sessionId: string }): JSX.Element {
  const { routes } = useBridgeConfig()
  if (!routes.chat) return <code className={styles.id}>{sessionId}</code>
  return <Link className={styles.id} to={`${routes.chat}?session=${encodeURIComponent(sessionId)}`}>{sessionId}</Link>
}

/** A kind, state or reason: in words with its description, or as the server
 *  sent it when the vocabulary does not list it. */
function Described({ value, showDescription = false }: { value: DescribedValue; showDescription?: boolean }): JSX.Element {
  if (value.standing === 'not_in_vocabulary') {
    return (
      <span>
        <code className={styles.id}>{value.raw}</code> <span className={styles.unknownMark}>not in the vocabulary</span>
      </span>
    )
  }
  if (showDescription && value.description) {
    return (
      <span>
        <span className={styles.kindLabel}>{value.label}</span> <span className={styles.muted}>{value.description}</span>
      </span>
    )
  }
  return <span className={styles.kindLabel} {...tooltip(value.description)}>{value.label}</span>
}

function KeyParts({ parts }: { parts: readonly KeyPart[] }): ReactNode {
  if (parts.length === 0) return <span className={styles.muted}>no key</span>
  return parts.map((part, index) => (
    <span key={part.name}>
      {index > 0 && ' · '}
      {part.name}:{' '}
      {part.standing === 'not_in_vocabulary'
        ? <><code className={styles.id}>{part.value}</code> <span className={styles.unknownMark}>not in the vocabulary</span></>
        : <span {...tooltip(part.description)}>{part.value}</span>}
    </span>
  ))
}

function Loading({ words }: { words: string }): JSX.Element {
  return <p className={chatStyles.signalsPageEmpty}><span className="bc-delayed-loading-message">{words}</span></p>
}

function ReadError({ error }: { error: string | null }): ReactNode {
  return error === null ? null : <p className={styles.error} role="alert">{error}</p>
}

// ---- Proposals -----------------------------------------------------------------

function ProposalsPart({
  read,
  proposals,
  vocabulary,
  harnessLabel,
  onAnswered,
  refreshProposals,
}: {
  read: PollSnapshot<SessionReviewRead<ProposalList> | null>
  proposals: readonly ChangeProposal[] | null
  vocabulary: Vocabulary | null
  harnessLabel: HarnessLabel
  onAnswered: (proposal: ChangeProposal) => void
  refreshProposals: () => Promise<void>
}): JSX.Element {
  return (
    <>
      <ReadError error={read.error} />
      {proposals === null ? (
        read.loading && <Loading words="Loading the proposals…" />
      ) : proposals.length === 0 ? (
        <p className={chatStyles.signalsPageEmpty}>No proposals yet. A review run drafts them from what it finds.</p>
      ) : (
        // One list, the section headings among the cards, so a card that
        // changes state moves without being drawn afresh and keeps what it
        // says about its last decision.
        <div className={styles.proposalList}>
          {proposals.length >= PROPOSALS_READ_LIMIT && (
            <p className={styles.note}>The page reads the newest {PROPOSALS_READ_LIMIT} proposals; older ones are not listed.</p>
          )}
          {proposalSections(proposals).flatMap(section => [
            <h3 key={`section ${section.title}`} className={chatStyles.signalsPageSectionTitle}>
              {section.title} · {section.proposals.length}
            </h3>,
            ...section.proposals.map(proposal => (
              <ProposalCard
                key={proposal.id}
                proposal={proposal}
                vocabulary={vocabulary}
                harnessLabel={harnessLabel}
                onAnswered={onAnswered}
                refreshProposals={refreshProposals}
              />
            )),
          ])}
        </div>
      )}
    </>
  )
}

function ProposalCard({
  proposal,
  vocabulary,
  harnessLabel,
  onAnswered,
  refreshProposals,
}: {
  proposal: ChangeProposal
  vocabulary: Vocabulary | null
  harnessLabel: HarnessLabel
  onAnswered: (proposal: ChangeProposal) => void
  refreshProposals: () => Promise<void>
}): JSX.Element {
  const { fetch: fetchFn, basePath } = useBridgeConfig()
  const [note, setNote] = useState('')
  const [reason, setReason] = useState('')
  const [changeRef, setChangeRef] = useState('')
  const [pending, setPending] = useState<ProposalDecisionKind | null>(null)
  const [failure, setFailure] = useState<{ readonly decision: ProposalDecisionKind; readonly text: string } | null>(null)
  const controls = proposalControls(proposal)
  const aim = proposalAim(proposal, vocabulary, harnessLabel)
  const dismissBody = dismissProposalBody(reason)
  const appliedBody = recordAppliedBody(changeRef)
  const busy = pending !== null
  const failureToShow = proposal.failure ? proposalFailureText(proposal.failure) : null

  const decide = async (decision: ProposalDecisionKind, body: object) => {
    setPending(decision)
    setFailure(null)
    const outcome = await postSessionReviewWrite<ChangeProposal>(fetchFn, sessionReviewProposalDecisionPath(basePath, proposal.id, decision), body)
    setPending(null)
    if (outcome.outcome === 'answered') {
      onAnswered(outcome.value)
      setNote('')
      setReason('')
      setChangeRef('')
      void refreshProposals()
      return
    }
    // A 409 carries the proposal as the server has it: draw that.
    if (outcome.outcome === 'state_conflict') onAnswered(outcome.proposal)
    setFailure({ decision, text: writeFailureText(outcome) })
    if (outcome.outcome === 'state_conflict' || outcome.outcome === 'unanswered') void refreshProposals()
  }

  const failureBeside = (decision: ProposalDecisionKind): ReactNode =>
    failure?.decision === decision ? <p className={styles.error} role="alert">{failure.text}</p> : null

  // One form for each decision the server allows now, in the server's order.
  const controlFor = (decision: ProposalDecisionKind): ReactNode => {
    if (decision === DecisionAccept) {
      return (
        <div key={decision} className={styles.control}>
          <label className={styles.field}>
            <span>Note to keep with the acceptance (optional)</span>
            <textarea rows={2} value={note} disabled={busy} onChange={event => setNote(event.target.value)} />
          </label>
          <button type="button" className="bc-ctrl-btn" disabled={busy} onClick={() => void decide(decision, acceptProposalBody(note))}>
            {pending === decision ? 'Accepting…' : decisionControlName(decision)}
          </button>
          {failureBeside(decision)}
        </div>
      )
    }
    if (decision === DecisionDismiss) {
      return (
        <div key={decision} className={styles.control}>
          <label className={styles.field}>
            <span>Why dismiss it (needed)</span>
            <textarea rows={2} value={reason} disabled={busy} onChange={event => setReason(event.target.value)} />
          </label>
          <button type="button" className="bc-ctrl-btn" disabled={busy || dismissBody === null}
            onClick={() => { if (dismissBody) void decide(decision, dismissBody) }}>
            {pending === decision ? 'Dismissing…' : decisionControlName(decision)}
          </button>
          {failureBeside(decision)}
        </div>
      )
    }
    if (decision === DecisionRecordApplied) {
      return (
        <div key={decision} className={styles.control}>
          <label className={styles.field}>
            <span>The change you made: a commit as repo@sha, a prompt section’s id or a skill’s id</span>
            <input type="text" value={changeRef} disabled={busy} onChange={event => setChangeRef(event.target.value)} />
          </label>
          <button type="button" className="bc-ctrl-btn" disabled={busy || appliedBody === null}
            onClick={() => { if (appliedBody) void decide(decision, appliedBody) }}>
            {pending === decision ? 'Recording…' : decisionControlName(decision)}
          </button>
          {failureBeside(decision)}
        </div>
      )
    }
    return null
  }

  return (
    <article className={styles.card} id={proposalElementId(proposal.id)} data-session-review-card="" data-proposal-state={proposal.state}>
      <header className={styles.cardHead}>
        <span className={styles.state}>{wordsOf(proposal.state)}</span>
        <code className={styles.id}>{proposal.id}</code>
        <span className={styles.muted}>made {formatLocalTime(proposal.created_at)}</span>
        {proposal.updated_at !== proposal.created_at && <span className={styles.muted}>changed {formatLocalTime(proposal.updated_at)}</span>}
      </header>
      {proposal.draft ? (
        <h4 className={styles.draftTitle}>{proposal.draft.title}</h4>
      ) : proposal.state === ProposalDrafting ? (
        <p className={styles.note}>
          {draftingText(proposal)}{proposal.operation_id ? <> Its operation is <code className={styles.id}>{proposal.operation_id}</code>.</> : null}
        </p>
      ) : null}
      <dl className={styles.facts}>
        <AimFacts aim={aim} />
        {proposal.draft && (
          <>
            <dt>Fix kind</dt>
            <dd><Described value={describedKind(proposal.draft.fix_kind, vocabulary?.fix_kinds ?? null)} showDescription /></dd>
            <dt>Target</dt>
            <dd><code className={styles.id}>{proposal.draft.target}</code></dd>
          </>
        )}
        {proposal.measurement && (
          <>
            <dt>Time</dt>
            <dd><strong>{measurementText(proposal.measurement)}</strong></dd>
            <dt>How measured</dt>
            <dd>{proposal.measurement.method}</dd>
          </>
        )}
      </dl>
      {proposal.draft && <ReferenceMarkdown text={proposal.draft.body} className={`${styles.draftBody} bc-orchestrator-md bc-turns-md`} />}
      {failureToShow && <p className={failureToShow.isFault ? styles.error : styles.line}>{failureToShow.text}</p>}
      {decisionsMade(proposal).map(decision => (
        <p key={decision.made} className={styles.line}>
          {decision.made} by <TextWithReferenceChips text={decision.by} /> on {formatLocalTime(decision.at)}.
          {decision.note && <> {decision.noteLabel}: <span className={styles.quote}>{decision.note}</span></>}
        </p>
      ))}
      {proposal.applied && (
        <p className={styles.line}>
          Applied as <TextWithReferenceChips text={proposal.applied.change_ref} /> on {formatLocalTime(proposal.applied.at)}, recorded
          by <TextWithReferenceChips text={proposal.applied.recorded_by} />.
        </p>
      )}
      {proposal.later_check && <FailureLaterCheck check={proposal.later_check} />}
      {proposal.time_later_check && <TimeLaterCheckView check={proposal.time_later_check} />}
      {controls.decisions.length > 0 && <div className={styles.controls}>{controls.decisions.map(controlFor)}</div>}
      {controls.decisionsWithoutAForm.length > 0 && (
        <p className={styles.note}>
          The server also allows{' '}
          {controls.decisionsWithoutAForm.map((decision, index) => (
            <span key={decision}>{index > 0 && ', '}<code className={styles.id}>{decision}</code></span>
          ))}
          , which this page has no form for.
        </p>
      )}
      {controls.allowedDecisionsMissing && (
        <p className={styles.error}>
          This server does not say which decisions the proposal allows, so the page offers none. It was built before proposals named their
          allowed decisions.
        </p>
      )}
      {failure && !decisionControlDrawn(failure.decision, controls) && (
        <p className={styles.error} role="alert">{decisionControlName(failure.decision)}: {failure.text}</p>
      )}
    </article>
  )
}

function AimFacts({ aim }: { aim: ProposalAim }): ReactNode {
  if (aim.kind === 'failure') {
    return (
      <>
        <dt>Aim</dt>
        <dd>The failure <Described value={aim.failureKind} showDescription /></dd>
        <dt>Group</dt>
        <dd>{aim.groupId ? <code className={styles.id}>{aim.groupId}</code> : <span className={styles.muted}>none named</span>}</dd>
      </>
    )
  }
  if (aim.kind === 'time') {
    return (
      <>
        <dt>Aim</dt>
        <dd>Time lost to <Described value={aim.wasteKind} showDescription /></dd>
        <dt>Counted by</dt>
        <dd><KeyParts parts={aim.keyParts} /></dd>
        <dt>Group</dt>
        <dd><code className={styles.id}>{aim.groupId}</code></dd>
      </>
    )
  }
  return (
    <>
      <dt>Aim</dt>
      <dd className={styles.muted}>The server named none.</dd>
    </>
  )
}

function LaterCheckHeading({ verdict, compared, succeeded }: { verdict: string; compared: boolean; succeeded: boolean }): JSX.Element {
  return (
    <h4 className={styles.laterCheckTitle}>
      Later check: {wordsOf(verdict)}
      {compared && <span className={styles.muted}> · {succeeded ? 'the change did what it was for' : 'the change did not do what it was for'}</span>}
    </h4>
  )
}

function PValues({ check }: { check: { readonly p_value_cut?: number; readonly p_value_worse?: number } }): ReactNode {
  if (!laterCheckWindowsCompared(check)) return null
  return (
    <p className={styles.note}>
      p-value that it fell: {check.p_value_cut === undefined ? 'not worked out' : formatPValue(check.p_value_cut)}; that it rose:{' '}
      {check.p_value_worse === undefined ? 'not worked out' : formatPValue(check.p_value_worse)}.
    </p>
  )
}

function FailureLaterCheck({ check }: { check: LaterCheck }): JSX.Element {
  return (
    <section className={styles.laterCheck}>
      <LaterCheckHeading verdict={check.verdict} compared={laterCheckWindowsCompared(check)} succeeded={check.succeeded} />
      <p className={styles.line}>{check.explanation}</p>
      <div className={styles.tableWrap}>
        <table className={styles.table}>
          <thead>
            <tr><th>{check.window_days} days</th><th>From</th><th>To</th><th>Chats with the failure</th></tr>
          </thead>
          <tbody>
            {([['Before', check.before], ['After', check.after]] as const).map(([name, window]) => (
              <tr key={name}>
                <td>{name}</td>
                <td>{formatLocalTime(window.start)}</td>
                <td>{formatLocalTime(window.end)}</td>
                <td>{failureShareText(window)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <PValues check={check} />
    </section>
  )
}

function TimeLaterCheckView({ check }: { check: TimeLaterCheck }): JSX.Element {
  return (
    <section className={styles.laterCheck}>
      <LaterCheckHeading verdict={check.verdict} compared={laterCheckWindowsCompared(check)} succeeded={check.succeeded} />
      <p className={styles.line}>{check.explanation}</p>
      {check.measure && <p className={styles.note}>One sample is {check.measure}.</p>}
      <div className={styles.tableWrap}>
        <table className={styles.table}>
          <thead>
            <tr><th>{check.window_days} days</th><th>From</th><th>To</th><th>Samples</th><th>Middle sample</th><th>Time lost</th></tr>
          </thead>
          <tbody>
            {([['Before', check.before], ['After', check.after]] as const).map(([name, window]) => (
              <tr key={name}>
                <td>{name}</td>
                <td>{formatLocalTime(window.start)}</td>
                <td>{formatLocalTime(window.end)}</td>
                <td className={styles.number}>{window.samples}</td>
                <td className={styles.number}>{timeLaterCheckMedianText(check.sample_unit, window.median)}</td>
                <td className={styles.number}>{formatReviewDuration(window.lost_seconds)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <PValues check={check} />
    </section>
  )
}

// ---- The latest run ----------------------------------------------------------

function LatestRunPart({
  read,
  startedRun,
  startingRun,
  startRunFailure,
  onStartRun,
  vocabulary,
  harnessLabel,
  evidence,
  onOpenEvidence,
  onShowProposal,
}: {
  read: PollSnapshot<SessionReviewRead<ReviewRunList> | null>
  startedRun: ReviewRun | null
  startingRun: boolean
  startRunFailure: string | null
  onStartRun: () => void
  vocabulary: Vocabulary | null
  harnessLabel: HarnessLabel
  evidence: ReadonlyMap<string, RunEvidence>
  onOpenEvidence: (runId: string) => void
  onShowProposal: (proposalId: string) => void
}): JSX.Element {
  const answered = answeredValue(read.data)
  const run = runToShow(answered?.runs[0] ?? null, startedRun)
  return (
    <>
      <div className={styles.runStart}>
        <button type="button" className="bc-ctrl-btn" disabled={startingRun} onClick={onStartRun}>
          {startingRun ? 'Running a review…' : 'Run a review (it may draft proposals with a model)'}
        </button>
        <p className={styles.note}>
          A run groups the findings and the lost time of the server’s default window, and drafts a proposal with a model for each
          group that passes its bar.
        </p>
        {startRunFailure !== null && <p className={styles.error} role="alert">{startRunFailure}</p>}
      </div>
      <ReadError error={read.error} />
      {run === null ? (
        answered !== null ? <p className={chatStyles.signalsPageEmpty}>No review has run yet.</p> : read.loading && <Loading words="Loading the latest run…" />
      ) : (
        <RunView
          run={run}
          vocabulary={vocabulary}
          harnessLabel={harnessLabel}
          evidence={evidence.get(run.id)}
          onOpenEvidence={onOpenEvidence}
          onShowProposal={onShowProposal}
        />
      )}
    </>
  )
}

function RunView({
  run,
  vocabulary,
  harnessLabel,
  evidence,
  onOpenEvidence,
  onShowProposal,
}: {
  run: ReviewRun
  vocabulary: Vocabulary | null
  harnessLabel: HarnessLabel
  evidence: RunEvidence | undefined
  onOpenEvidence: (runId: string) => void
  onShowProposal: (proposalId: string) => void
}): JSX.Element {
  const failureRows = failureGroupRows(run.groups, vocabulary)
  const timeRows = timeWasteGroupRows(run.time_waste_groups, vocabulary, harnessLabel)
  const openEvidence = (event: SyntheticEvent<HTMLDetailsElement>) => {
    if (event.currentTarget.open) onOpenEvidence(run.id)
  }
  const retry = () => onOpenEvidence(run.id)
  return (
    <>
      <section className={chatStyles.signalsPageSection}>
        <h3 className={chatStyles.signalsPageSectionTitle}>The latest run</h3>
        <dl className={styles.facts}>
          <dt>Run</dt>
          <dd><code className={styles.id}>{run.id}</code></dd>
          <dt>Started</dt>
          <dd>{formatLocalTime(run.created_at)} by <TextWithReferenceChips text={run.started_by} /></dd>
          <dt>Findings from</dt>
          <dd>{formatLocalTime(run.window_start)} to {formatLocalTime(run.window_end)}</dd>
          <dt>Chats in that window</dt>
          <dd>{run.chats_in_window}</dd>
          <dt>Turn reviews</dt>
          <dd>{run.reviews_reviewed} reviewed, {run.reviews_reviewing} still under review, {run.reviews_failed} failed</dd>
          <dt>Time from</dt>
          <dd>{wholeUtcDaysText(run.time_window_start, run.time_window_end)}</dd>
        </dl>
      </section>
      <section className={chatStyles.signalsPageSection}>
        <h3 className={chatStyles.signalsPageSectionTitle}>Failure groups · {failureRows.length}</h3>
        {failureRows.length === 0 && <p className={chatStyles.signalsPageEmpty}>The run found no failures in its window.</p>}
        {failureRows.map(row => (
          <details key={row.id} className={styles.group} data-session-review-card="" onToggle={openEvidence}>
            <summary className={styles.groupSummary}>
              <span className={styles.groupKind}><Described value={row.failureKind} /></span>
              <span>{countText(row.chats, 'chat')}</span>
              <span>{countText(row.findings, 'finding')}</span>
              <span>{row.proposalId ? <>led to <code className={styles.id}>{row.proposalId}</code></> : 'led to no proposal'}</span>
              <code className={`${styles.id} ${styles.groupId}`}>{row.id}</code>
            </summary>
            <div className={styles.groupBody}>
              {row.failureKind.description && <p className={styles.note}>{row.failureKind.description}</p>}
              {row.proposalId && <ShowProposal proposalId={row.proposalId} onShowProposal={onShowProposal} />}
              <EvidenceOf evidence={evidence} onRetry={retry}>
                {loaded => <FailureFindings run={loaded} groupId={row.id} />}
              </EvidenceOf>
            </div>
          </details>
        ))}
      </section>
      <section className={chatStyles.signalsPageSection}>
        <h3 className={chatStyles.signalsPageSectionTitle}>Time waste groups · {timeRows.length}</h3>
        {timeRows.length === 0 && <p className={chatStyles.signalsPageEmpty}>The run found no lost time in its window.</p>}
        {timeRows.map(row => (
          <details key={row.id} className={styles.group} data-session-review-card="" onToggle={openEvidence}>
            <summary className={styles.groupSummary}>
              <span className={styles.groupKind}><Described value={row.wasteKind} /></span>
              <span><KeyParts parts={row.keyParts} /></span>
              <span>{formatReviewDuration(row.seconds)} lost</span>
              <span>{countText(row.sessions, 'session')}</span>
              <span {...tooltip(row.bar)}>{row.earnsProposal ? 'earns a proposal' : 'below its bar'}</span>
              <span>{row.proposalId ? <>led to <code className={styles.id}>{row.proposalId}</code></> : 'led to no proposal'}</span>
              <code className={`${styles.id} ${styles.groupId}`}>{row.id}</code>
            </summary>
            <div className={styles.groupBody}>
              {row.wasteKind.description && <p className={styles.note}>{row.wasteKind.description}</p>}
              {row.bar && <p className={styles.note}>{row.bar}</p>}
              {row.proposalId && <ShowProposal proposalId={row.proposalId} onShowProposal={onShowProposal} />}
              <EvidenceOf evidence={evidence} onRetry={retry}>
                {loaded => <TimeWasteEvidenceView run={loaded} groupId={row.id} vocabulary={vocabulary} />}
              </EvidenceOf>
            </div>
          </details>
        ))}
      </section>
    </>
  )
}

function ShowProposal({ proposalId, onShowProposal }: { proposalId: string; onShowProposal: (proposalId: string) => void }): JSX.Element {
  return (
    <p className={styles.line}>
      This group led to <code className={styles.id}>{proposalId}</code>.{' '}
      <button type="button" className="bc-ctrl-btn" onClick={() => onShowProposal(proposalId)}>Show the proposal</button>
    </p>
  )
}

function EvidenceOf({
  evidence,
  onRetry,
  children,
}: {
  evidence: RunEvidence | undefined
  onRetry: () => void
  children: (run: ReviewRun) => ReactNode
}): ReactNode {
  if (evidence === undefined || evidence.state === 'reading') return <Loading words="Reading the evidence…" />
  if (evidence.state === 'failed') {
    return (
      <p className={styles.error} role="alert">
        {evidence.error} <button type="button" className="bc-ctrl-btn" onClick={onRetry}>Try again</button>
      </p>
    )
  }
  return children(evidence.run)
}

function FailureFindings({ run, groupId }: { run: ReviewRun; groupId: string }): JSX.Element {
  const group = run.groups.find(candidate => candidate.id === groupId)
  if (!group) return <p className={styles.error}>The run as read holds no group {groupId}.</p>
  const findings = group.members ?? []
  if (findings.length === 0) return <p className={styles.note}>The run recorded no findings for this group.</p>
  return (
    <div className={styles.tableWrap}>
      <table className={styles.table}>
        <thead>
          <tr><th>Turn ended</th><th>Session</th><th>Evidence</th><th>Reason</th></tr>
        </thead>
        <tbody>
          {findings.map(finding => (
            <tr key={`${finding.turn_review_id} ${finding.evidence_kind} ${finding.evidence_ref}`}>
              <td className={styles.nowrap}>{formatLocalTime(finding.turn_ended_at)}</td>
              <td><SessionLink sessionId={finding.session_id} /></td>
              <td>{wordsOf(finding.evidence_kind)} <code className={styles.id}>{finding.evidence_ref}</code></td>
              <td>{finding.reason}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

function TimeWasteEvidenceView({ run, groupId, vocabulary }: { run: ReviewRun; groupId: string; vocabulary: Vocabulary | null }): JSX.Element {
  const group = run.time_waste_groups.find(candidate => candidate.id === groupId)
  if (!group) return <p className={styles.error}>The run as read holds no group {groupId}.</p>
  const evidence = group.evidence
  if (!evidence) return <p className={styles.note}>The run as read carries no evidence for this group.</p>
  return (
    <>
      <h4 className={styles.evidenceTitle}>The sessions that lost the most</h4>
      {evidence.sessions.length === 0 ? <p className={styles.note}>None.</p> : (
        <div className={styles.tableWrap}>
          <table className={styles.table}>
            <thead><tr><th>Session</th><th>Time lost</th></tr></thead>
            <tbody>
              {evidence.sessions.map(session => (
                <tr key={session.session_id}>
                  <td><SessionLink sessionId={session.session_id} /></td>
                  <td className={styles.number}>{formatReviewDuration(session.seconds)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {evidence.steps.length > 0 && (
        <>
          <h4 className={styles.evidenceTitle}>Its longest steps</h4>
          {evidenceRunsText(evidence) && <p className={styles.note}>{evidenceRunsText(evidence)}</p>}
          <div className={styles.tableWrap}>
            <table className={styles.table}>
              <thead><tr><th>Session</th><th>Kind</th><th>Step</th><th>Started</th><th>Length</th><th>Ended</th></tr></thead>
              <tbody>
                {evidence.steps.map(step => (
                  <tr key={`${step.session_id} ${step.tool_id}`}>
                    <td><SessionLink sessionId={step.session_id} /></td>
                    <td><Described value={describedKind(step.kind, vocabulary?.step_kinds ?? null)} /></td>
                    <td>
                      <span className={styles.stepLabel}>{step.label || step.tool_name}</span>
                      <span className={styles.muted}> {step.label && `${step.tool_name} `}<code className={styles.id}>{step.tool_id}</code></span>
                      {step.repeats_tool_id && <span className={styles.muted}> repeats <code className={styles.id}>{step.repeats_tool_id}</code></span>}
                    </td>
                    <td className={styles.nowrap}>{formatLocalTime(step.started_at)}</td>
                    <td className={styles.number}>{formatReviewDuration(step.seconds)}</td>
                    <td>{wordsOf(step.ended_as)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </>
      )}
      {evidence.silences.length > 0 && (
        <>
          <h4 className={styles.evidenceTitle}>Its longest silences</h4>
          <div className={styles.tableWrap}>
            <table className={styles.table}>
              <thead><tr><th>Session</th><th>Started</th><th>Length</th><th>State</th></tr></thead>
              <tbody>
                {evidence.silences.map(silence => (
                  <tr key={`${silence.session_id} ${silence.started_at}`}>
                    <td><SessionLink sessionId={silence.session_id} /></td>
                    <td className={styles.nowrap}>{formatLocalTime(silence.started_at)}</td>
                    <td className={styles.number}>{formatReviewDuration(silence.seconds)}</td>
                    <td>{wordsOf(silence.state)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </>
      )}
    </>
  )
}

// ---- Where the time went -------------------------------------------------------

function TimePart({
  read,
  windowDays,
  onWindowDays,
  vocabulary,
}: {
  read: PollSnapshot<SessionReviewRead<TimeTable> | null>
  windowDays: number
  onWindowDays: (days: number) => void
  vocabulary: Vocabulary | null
}): JSX.Element {
  const table = answeredValue(read.data)
  const view = useMemo(() => (table === null ? null : timeTableView(table, vocabulary)), [table, vocabulary])
  return (
    <>
      <div className={styles.windowPicker} role="group" aria-label="Window in whole UTC days">
        <span className={styles.muted}>Window:</span>
        {TIME_TABLE_WINDOW_CHOICES_DAYS.map(days => (
          <button key={days} type="button" className={`bc-ctrl-btn${days === windowDays ? ' bc-ctrl-btn-active' : ''}`}
            aria-pressed={days === windowDays} onClick={() => onWindowDays(days)}>
            {days} days
          </button>
        ))}
      </div>
      <ReadError error={read.error} />
      {view === null ? read.loading && <Loading words="Loading the time table…" /> : <TimeTableSections view={view} />}
    </>
  )
}

function TimeTableSections({ view }: { view: TimeTableView }): JSX.Element {
  const { coverage } = view
  return (
    <>
      <p className={styles.line}>{view.windowText}, today included.</p>
      <section className={chatStyles.signalsPageSection}>
        <h3 className={chatStyles.signalsPageSectionTitle}>Coverage</h3>
        <dl className={styles.facts}>
          <dt>Sessions with time</dt>
          <dd>{coverage.sessionsWithTime}</dd>
          <dt>Sessions left out</dt>
          <dd>
            {coverage.sessionsLeftOut.length === 0 ? 'none' : (
              <ul className={styles.plainList}>
                {coverage.sessionsLeftOut.map(row => (
                  <li key={row.reason.raw}>{countText(row.sessions, 'session')}: <Described value={row.reason} showDescription /></li>
                ))}
              </ul>
            )}
          </dd>
          <dt>In the tool-running state</dt>
          <dd>{formatReviewDuration(coverage.toolRunningSeconds)}</dd>
          <dt>Timed steps in the foreground</dt>
          <dd>{formatReviewDuration(coverage.foregroundStepSeconds)}</dd>
          <dt>Unsorted shell commands</dt>
          <dd>
            {formatReviewDuration(coverage.unsortedSeconds)}
            {coverage.unsortedShareOfToolRunning && ` (${coverage.unsortedShareOfToolRunning} of the tool-running time)`}
          </dd>
        </dl>
      </section>
      <section className={chatStyles.signalsPageSection}>
        <h3 className={chatStyles.signalsPageSectionTitle}>Time in each state</h3>
        {view.states.length === 0 ? <p className={chatStyles.signalsPageEmpty}>No session spent time in an active state.</p> : <StateTable rows={view.states} />}
      </section>
      <div className={styles.twoColumns}>
        <section className={chatStyles.signalsPageSection}>
          <h3 className={chatStyles.signalsPageSectionTitle}>Foreground, by step kind</h3>
          <p className={styles.note}>The time sessions waited on each kind of step, each moment counted once.</p>
          <KindTable rows={view.foreground} />
        </section>
        <section className={chatStyles.signalsPageSection}>
          <h3 className={chatStyles.signalsPageSectionTitle}>Background, by step kind</h3>
          <p className={styles.note}>The time steps ran beside other work.</p>
          <KindTable rows={view.background} />
        </section>
      </div>
      <section className={chatStyles.signalsPageSection}>
        <h3 className={chatStyles.signalsPageSectionTitle}>By repository</h3>
        {view.repositories.length === 0 ? <p className={chatStyles.signalsPageEmpty}>No step time in any repository.</p> : (
          <div className={styles.tableWrap}>
            <table className={styles.table}>
              <thead>
                <tr>
                  <th>Repository</th><th>Sessions</th><th>Foreground</th><th>Background</th><th>Largest step kinds</th>
                  <th>Reruns with no change</th><th>Cut off at a time limit</th>
                </tr>
              </thead>
              <tbody>
                {view.repositories.map(row => (
                  <tr key={row.key}>
                    <td {...tooltip(row.repositoryId ? `repo-store's id ${row.repositoryId}` : null)}>{row.label}</td>
                    <td className={styles.number}>{row.sessions}</td>
                    <td className={styles.number}>{formatReviewDuration(row.foregroundSeconds)}</td>
                    <td className={styles.number}>{formatReviewDuration(row.backgroundSeconds)}</td>
                    <td><StepKindsCell kinds={row.stepKinds} /></td>
                    <td className={styles.number}>{formatReviewDuration(row.rerunSeconds)}</td>
                    <td className={styles.number}>{formatReviewDuration(row.cutOffSeconds)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
      <section className={chatStyles.signalsPageSection}>
        <h3 className={chatStyles.signalsPageSectionTitle}>By machine</h3>
        {view.machines.length === 0 ? <p className={chatStyles.signalsPageEmpty}>No time on any machine.</p> : (
          <div className={styles.tableWrap}>
            <table className={styles.table}>
              <thead>
                <tr><th>Machine</th><th>Sessions</th><th>States</th><th>Foreground</th><th>Heavy steps at once</th></tr>
              </thead>
              <tbody>
                {view.machines.map(row => (
                  <tr key={row.key}>
                    <td {...tooltip(row.machineId && row.machineId !== row.label ? row.machineId : null)}>{row.label}</td>
                    <td className={styles.number}>{row.sessions}</td>
                    <td>
                      <span className={styles.kindList}>
                        {row.states.length === 0 && <span className={styles.muted}>none</span>}
                        {row.states.map(state => <span key={state.state}>{state.label} {formatReviewDuration(state.seconds)}</span>)}
                      </span>
                    </td>
                    <td>
                      <span className={styles.number}>{formatReviewDuration(row.foregroundSeconds)}</span>{' '}
                      <StepKindsCell kinds={row.foregroundStepKinds} />
                    </td>
                    <td className={styles.number}>{formatReviewDuration(row.contentionSeconds)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
      <section className={chatStyles.signalsPageSection}>
        <h3 className={chatStyles.signalsPageSectionTitle}>Longest steps</h3>
        {view.longestSteps.length === 0 ? <p className={chatStyles.signalsPageEmpty}>No timed steps.</p> : (
          <div className={styles.tableWrap}>
            <table className={styles.table}>
              <thead>
                <tr><th>Session</th><th>Repository</th><th>Kind</th><th>Step</th><th>Started</th><th>Length</th><th>Ended</th></tr>
              </thead>
              <tbody>
                {view.longestSteps.map(row => (
                  <tr key={row.key}>
                    <td><SessionLink sessionId={row.sessionId} /></td>
                    <td>{row.repositoryLabel}</td>
                    <td>
                      <Described value={row.kind} />
                      {row.inBackground && <span className={styles.muted}>, in the background</span>}
                    </td>
                    <td>
                      <span className={styles.stepLabel}>{row.label || row.toolName}</span>
                      <span className={styles.muted}> {row.label && `${row.toolName} `}on {row.machineLabel}</span>
                      {row.repeatsToolId && <span className={styles.muted}> repeats <code className={styles.id}>{row.repeatsToolId}</code></span>}
                    </td>
                    <td className={styles.nowrap}>{formatLocalTime(row.startedAt)}</td>
                    <td className={styles.number}>{formatReviewDuration(row.seconds)}</td>
                    <td>{row.endedAs}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
    </>
  )
}

function StateTable({ rows }: { rows: readonly StateTimeRow[] }): JSX.Element {
  return (
    <div className={styles.tableWrap}>
      <table className={styles.table}>
        <thead><tr><th>State</th><th>Time</th><th>Share</th></tr></thead>
        <tbody>
          {rows.map(row => (
            <tr key={row.state}>
              <td>{row.label}</td>
              <td className={styles.number}>{formatReviewDuration(row.seconds)}</td>
              <td className={styles.number}>{row.share}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

function KindTable({ rows }: { rows: readonly KindTimeRow[] }): JSX.Element {
  if (rows.length === 0) return <p className={chatStyles.signalsPageEmpty}>No time.</p>
  return (
    <div className={styles.tableWrap}>
      <table className={styles.table}>
        <thead><tr><th>Step kind</th><th>Time</th><th>Share</th></tr></thead>
        <tbody>
          {rows.map(row => (
            <tr key={row.kind.raw} data-step-kind={row.kind.raw}>
              <td><Described value={row.kind} /></td>
              <td className={styles.number}>{formatReviewDuration(row.seconds)}</td>
              <td className={styles.number}>{row.share}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

function StepKindsCell({ kinds }: { kinds: StepKindsOfRow }): JSX.Element {
  if (kinds.shown.length === 0) return <span className={styles.muted}>none</span>
  return (
    <span className={styles.kindList}>
      {kinds.shown.map(time => (
        <span key={time.kind.raw} {...tooltip(stepKindTimeHoverText(time))}>
          {time.kind.standing === 'not_in_vocabulary' ? <code className={styles.id}>{time.kind.raw}</code> : time.kind.label}{' '}
          {formatReviewDuration(time.seconds)}
        </span>
      ))}
      {kinds.more.length > 0 && <span className={styles.muted} {...tooltip(moreStepKindsText(kinds.more))}>+{kinds.more.length} more</span>}
    </span>
  )
}
