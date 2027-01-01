import { ApiError, readErrorBody } from '@kayushkin/chat-core'
import type {
  AcceptProposalRequest,
  ChangeProposal,
  DismissProposalRequest,
  FailureGroup,
  KindSeconds,
  LaterCheckWindowCount,
  MachineTime,
  Measurement,
  ProfileExclusionDescription,
  ProposalDecision,
  ProposalDecisionKind,
  RecordAppliedRequest,
  RepositoryTime,
  ReviewRun,
  SampleUnit,
  StartRunRequest,
  StateSeconds,
  StepKindDescription,
  TimeCoverage,
  TimeTable,
  TimeTableStep,
  TimeWasteEvidence,
  TimeWasteGroup,
  TimeWasteKey,
  Vocabulary,
} from '@kayushkin/session-review-types'
import {
  DecisionAccept,
  DecisionDismiss,
  DecisionRecordApplied,
  DefaultListLimit,
  DefaultTimeTableDays,
  MaximumTimeTableDays,
  ProposalAccepted,
  ProposalApplied,
  ProposalProposed,
  SampleUnitSeconds,
  SampleUnitShare,
  StepUnsorted,
  FailureNoChangeFound,
  WasteKeyCommand,
  WasteKeyHarness,
  WasteKeyMachine,
  WasteKeyRepository,
} from '@kayushkin/session-review-types'
import { failureOfResponse, POLL_INTERVAL_MS, type LoadResult } from './sharedPoll'
import type { FetchFn } from './types'

// The Session review page's rules: the routes it calls, how each answer
// becomes what the page shows, and the order and words it draws them in.
// llm-bridge-server's internal/sessions/sessionreview owns every record, and
// its README has the rules whose outcome the page shows. Nothing here names a
// failure kind, a waste kind or a reason a session was left out, and the one
// step kind it names is unsorted, which it always shows: the rest come from
// GET /session-review/vocabulary. Which decisions a proposal allows is the
// server's to say, in the proposal's allowed_decisions.

// ---- Routes ----------------------------------------------------------------

/** The windows the time table offers, in whole UTC days, today included. The
 *  server takes 1 to MaximumTimeTableDays. */
export const TIME_TABLE_WINDOW_CHOICES_DAYS: readonly number[] = [DefaultTimeTableDays, 14, 28, MaximumTimeTableDays]

/** How many proposals the page reads, newest first: the server's default
 *  list limit, from its types. */
export const PROPOSALS_READ_LIMIT = DefaultListLimit

/** How often each read is asked again. None is faster than the signals page,
 *  whose parts poll every 30 seconds. The proposals go at that pace because a
 *  draft moves from drafting to proposed at a read; the time table at a
 *  minute, as often as the profiler writes; the latest run at a minute, since
 *  a run starts only when someone starts one, and this page reads again after
 *  its own; the vocabulary, which changes only with a deploy, at five. */
export const PROPOSALS_REFRESH_MILLISECONDS = POLL_INTERVAL_MS
export const TIME_TABLE_REFRESH_MILLISECONDS = 60_000
export const LATEST_RUN_REFRESH_MILLISECONDS = 60_000
export const VOCABULARY_REFRESH_MILLISECONDS = 5 * 60_000

export function sessionReviewVocabularyPath(basePath: string): string {
  return `${basePath}/session-review/vocabulary`
}

export function sessionReviewTimeTablePath(basePath: string, windowDays: number): string {
  return `${basePath}/session-review/time?window_days=${encodeURIComponent(String(windowDays))}`
}

/** The newest run, without its groups' evidence. */
export function sessionReviewLatestRunPath(basePath: string): string {
  return `${basePath}/session-review/runs?limit=1`
}

/** POST starts a run. */
export function sessionReviewRunsPath(basePath: string): string {
  return `${basePath}/session-review/runs`
}

/** One run, with every group's evidence. */
export function sessionReviewRunPath(basePath: string, runId: string): string {
  return `${basePath}/session-review/runs/${encodeURIComponent(runId)}`
}

export function sessionReviewProposalsPath(basePath: string): string {
  return `${basePath}/session-review/proposals?limit=${PROPOSALS_READ_LIMIT}`
}

/** A decision's route: the decision is the last part of it. */
export function sessionReviewProposalDecisionPath(basePath: string, proposalId: string, decision: ProposalDecisionKind): string {
  return `${basePath}/session-review/proposals/${encodeURIComponent(proposalId)}/${decision}`
}

/** A run reads the server's default window: the body names none. The server
 *  refuses an empty body, so it is an empty object. */
export function startRunBody(): StartRunRequest {
  return {}
}

/** The note is optional; the server keeps it as written, trimmed here. */
export function acceptProposalBody(note: string): AcceptProposalRequest {
  return { note: note.trim() }
}

/** Null while the reason is blank: the server refuses a dismissal without one. */
export function dismissProposalBody(reason: string): DismissProposalRequest | null {
  const trimmed = reason.trim()
  return trimmed ? { reason: trimmed } : null
}

/** Null while the change is blank. The server takes the change as made now. */
export function recordAppliedBody(changeRef: string): RecordAppliedRequest | null {
  const trimmed = changeRef.trim()
  return trimmed ? { change_ref: trimmed } : null
}

// ---- Answers ---------------------------------------------------------------

/** The error codes the page answers in its own way. */
export const SESSION_REVIEW_OFF = 'session_review_off'
export const PERSON_REQUIRED = 'person_required'
export const PROPOSAL_STATE_CONFLICT = 'proposal_state_conflict'

/** A refusal as the server wrote it: `{"error":{"code","message"}}`, or for a
 *  body that is not that, no code and the body's readable words. */
export interface SessionReviewRefusal {
  readonly status: number
  readonly code: string
  readonly message: string
}

interface ErrorEnvelope {
  readonly error: { readonly code: string; readonly message: string }
  readonly proposal?: ChangeProposal
}

function errorEnvelopeOf(body: string): ErrorEnvelope | null {
  let parsed: unknown
  try {
    parsed = JSON.parse(body)
  } catch {
    return null
  }
  if (typeof parsed !== 'object' || parsed === null) return null
  const error = (parsed as { error?: unknown }).error
  if (typeof error !== 'object' || error === null) return null
  const { code, message } = error as { code?: unknown; message?: unknown }
  if (typeof code !== 'string') return null
  const proposal = (parsed as { proposal?: unknown }).proposal
  return {
    error: { code, message: typeof message === 'string' ? message : '' },
    proposal: typeof proposal === 'object' && proposal !== null ? (proposal as ChangeProposal) : undefined,
  }
}

/** `body` is the readable text of an error answer (chat-core's readErrorBody). */
export function refusalOf(status: number, body: string): SessionReviewRefusal {
  const envelope = errorEnvelopeOf(body)
  if (envelope) return { status, code: envelope.error.code, message: envelope.error.message }
  return { status, code: '', message: body }
}

/** The code and the message, and the status they came with. */
export function refusalText(refusal: SessionReviewRefusal): string {
  const message = refusal.message || 'no message'
  return refusal.code ? `${refusal.code}: ${message} (HTTP ${refusal.status})` : `${message} (HTTP ${refusal.status})`
}

function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

/** What one read answered, beside the value itself: that session review is
 *  off on this server (503 `session_review_off`), or that this server was
 *  built before it and has no such routes (the router's plain-text 404). */
export type SessionReviewRead<T> =
  | { readonly state: 'answered'; readonly value: T }
  | { readonly state: 'off'; readonly message: string }
  | { readonly state: 'no_routes' }

export function answeredValue<T>(read: SessionReviewRead<T> | null): T | null {
  return read?.state === 'answered' ? read.value : null
}

/** Why the page cannot show session review at all, from any of its reads:
 *  off before missing, since an answer saying off came from a server that has
 *  the routes. Null while every read answered or has not yet. */
export type SessionReviewUnavailable = { readonly kind: 'off'; readonly message: string } | { readonly kind: 'no_routes' }

export function sessionReviewUnavailable(reads: readonly (SessionReviewRead<unknown> | null)[]): SessionReviewUnavailable | null {
  for (const read of reads) if (read?.state === 'off') return { kind: 'off', message: read.message }
  return reads.some(read => read?.state === 'no_routes') ? { kind: 'no_routes' } : null
}

/** GET one route for a shared poll. A fetch that throws, or the web server's
 *  own page for a gateway status, never reached the bridge and is retried by
 *  the poll's rules; any answer the bridge wrote is the server's state and is
 *  shown at once. `what` starts the error text. */
export async function loadSessionReviewRead<T>(fetchFn: FetchFn, url: string, what: string): Promise<LoadResult<SessionReviewRead<T>>> {
  let response: Response
  try {
    response = await fetchFn(url)
  } catch (err) {
    return { ok: false, error: `${what}: ${errorText(err)}`, failure: 'unreachable' }
  }
  if (response.ok) {
    try {
      return { ok: true, value: { state: 'answered', value: (await response.json()) as T } }
    } catch (err) {
      return { ok: false, error: `${what}: the answer was not JSON (${errorText(err)})`, failure: 'refused' }
    }
  }
  const body = await readErrorBody(response)
  const envelope = errorEnvelopeOf(body)
  if (envelope?.error.code === SESSION_REVIEW_OFF) return { ok: true, value: { state: 'off', message: envelope.error.message } }
  if (response.status === 404 && envelope === null) return { ok: true, value: { state: 'no_routes' } }
  return { ok: false, error: `${what}: ${refusalText(refusalOf(response.status, body))}`, failure: failureOfResponse(response) }
}

/** One run with its evidence. A refusal throws chat-core's ApiError, so
 *  `readRetryingUnanswered` can tell it from a read that got no answer. */
export async function readReviewRun(fetchFn: FetchFn, basePath: string, runId: string): Promise<ReviewRun> {
  const path = sessionReviewRunPath(basePath, runId)
  const response = await fetchFn(path)
  if (!response.ok) {
    const body = await readErrorBody(response)
    throw new ApiError({ message: `Couldn’t read ${runId}: ${refusalText(refusalOf(response.status, body))}`, status: response.status, body, method: 'GET', path })
  }
  return (await response.json()) as ReviewRun
}

/** What a write came to. A write is never tried again by itself: one that got
 *  no answer may have been recorded, so the page reads the proposals again
 *  and lets the person look. */
export type SessionReviewWriteOutcome<T> =
  | { readonly outcome: 'answered'; readonly value: T }
  | { readonly outcome: 'person_required'; readonly message: string }
  | { readonly outcome: 'state_conflict'; readonly message: string; readonly proposal: ChangeProposal }
  | { readonly outcome: 'off'; readonly message: string }
  | { readonly outcome: 'refused'; readonly refusal: SessionReviewRefusal }
  | { readonly outcome: 'unanswered'; readonly message: string }

const GATEWAY_STATUSES: ReadonlySet<number> = new Set([502, 503, 504])

/** The outcome of a write the server did not answer with 2xx. `body` is the
 *  readable text of the answer. */
export function writeRefusalOutcome(status: number, body: string): SessionReviewWriteOutcome<never> {
  const envelope = errorEnvelopeOf(body)
  if (envelope === null && GATEWAY_STATUSES.has(status)) {
    // The web server's own page: the bridge never answered.
    return { outcome: 'unanswered', message: body ? `HTTP ${status}: ${body}` : `HTTP ${status}` }
  }
  if (envelope?.error.code === PERSON_REQUIRED) return { outcome: 'person_required', message: envelope.error.message }
  if (envelope?.error.code === PROPOSAL_STATE_CONFLICT && envelope.proposal) {
    return { outcome: 'state_conflict', message: envelope.error.message, proposal: envelope.proposal }
  }
  if (envelope?.error.code === SESSION_REVIEW_OFF) return { outcome: 'off', message: envelope.error.message }
  return { outcome: 'refused', refusal: refusalOf(status, body) }
}

/** POST a JSON body and read what came back. */
export async function postSessionReviewWrite<T>(fetchFn: FetchFn, url: string, body: object): Promise<SessionReviewWriteOutcome<T>> {
  let response: Response
  try {
    response = await fetchFn(url, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })
  } catch (err) {
    return { outcome: 'unanswered', message: errorText(err) }
  }
  if (!response.ok) return writeRefusalOutcome(response.status, await readErrorBody(response))
  try {
    return { outcome: 'answered', value: (await response.json()) as T }
  } catch (err) {
    return { outcome: 'refused', refusal: { status: response.status, code: '', message: `the answer was not JSON (${errorText(err)})` } }
  }
}

/** The words a write's failure is shown in, beside the control that sent it. */
export function writeFailureText(outcome: Exclude<SessionReviewWriteOutcome<unknown>, { outcome: 'answered' }>): string {
  switch (outcome.outcome) {
    case 'person_required':
      return outcome.message
    case 'state_conflict':
      return `${outcome.message}. The proposal is shown as the server has it now.`
    case 'off':
      return `Session review is off on this server: ${outcome.message}`
    case 'refused':
      return refusalText(outcome.refusal)
    case 'unanswered':
      return `The server did not answer (${outcome.message}), so this may or may not have been recorded. The page reads the server again.`
  }
}

// ---- Words -----------------------------------------------------------------

/** A value the server sends as an id, in words: its underscores as spaces. */
export function wordsOf(value: string): string {
  return value.replace(/_/g, ' ')
}

function capitalized(text: string): string {
  return text.charAt(0).toUpperCase() + text.slice(1)
}

/** "1 chat", "3 chats". */
export function countText(count: number, singular: string, plural: string = `${singular}s`): string {
  return `${count} ${count === 1 ? singular : plural}`
}

/** Whether the vocabulary lists a value. `vocabulary_not_read` claims
 *  neither, while the vocabulary is loading or could not be read. */
export type VocabularyStanding = 'in_vocabulary' | 'not_in_vocabulary' | 'vocabulary_not_read'

/** A kind, state or reason as the page shows it. The vocabulary gives a
 *  description and no label, so the label is the value in words; a value the
 *  vocabulary does not list is shown as sent, and never dropped. */
export interface DescribedValue {
  readonly raw: string
  readonly label: string
  /** The vocabulary's description, '' when it has none. */
  readonly description: string
  readonly standing: VocabularyStanding
}

export function describedKind(raw: string, entries: readonly { readonly kind: string; readonly description: string }[] | null): DescribedValue {
  if (entries === null) return { raw, label: raw, description: '', standing: 'vocabulary_not_read' }
  const entry = entries.find(candidate => candidate.kind === raw)
  if (!entry) return { raw, label: raw, description: '', standing: 'not_in_vocabulary' }
  return { raw, label: wordsOf(raw), description: entry.description, standing: 'in_vocabulary' }
}

export function describedExclusion(raw: string, entries: readonly ProfileExclusionDescription[] | null): DescribedValue {
  return describedKind(raw, entries === null ? null : entries.map(entry => ({ kind: entry.reason, description: entry.description })))
}

/** A repository by name; by repo-store's id when the server sent no name;
 *  id 0 is time in no repository. */
export function repositoryLabel(repositoryId: number | undefined, repositoryName: string | undefined): string {
  if (repositoryName) return repositoryName
  if (repositoryId !== undefined && repositoryId !== 0) return `repository ${repositoryId}`
  return 'no repository'
}

/** A machine by name; by harness-store's id when the server sent no name; no
 *  id is a session whose instance names no machine the server knows. */
export function machineLabel(machineId: string | undefined, machineName: string | undefined): string {
  if (machineName) return machineName
  if (machineId) return machineId
  return 'no known machine'
}

// ---- Durations, shares and times -------------------------------------------

const WHOLE_NUMBER = new Intl.NumberFormat('en-US')

/** "1 h 20 min", "4 min" or "35 s". */
export function formatReviewDuration(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 0) return `${seconds} s`
  const wholeSeconds = Math.round(seconds)
  if (wholeSeconds < 60) return seconds > 0 && wholeSeconds === 0 ? 'under 1 s' : `${wholeSeconds} s`
  const minutes = Math.round(seconds / 60)
  if (minutes < 60) return `${minutes} min`
  const hours = Math.floor(minutes / 60)
  const minutesLeft = minutes % 60
  return minutesLeft ? `${WHOLE_NUMBER.format(hours)} h ${minutesLeft} min` : `${WHOLE_NUMBER.format(hours)} h`
}

/** `part` as a whole percent of `whole`; '' when the whole is nothing. */
export function formatShare(part: number, whole: number): string {
  if (!(whole > 0)) return ''
  const percent = Math.round((part / whole) * 100)
  if (percent === 0 && part > 0) return 'under 1%'
  return `${percent}%`
}

/** Milliseconds since the epoch for an RFC 3339 instant. Go writes up to nine
 *  digits of a second, more than a date string is sure to parse. */
export function instantMilliseconds(instant: string): number {
  return Date.parse(instant.replace(/(\.\d{3})\d+/, '$1'))
}

/** An instant in the browser's own zone; the text as sent when it will not parse. */
export function formatLocalTime(instant: string): string {
  const milliseconds = instantMilliseconds(instant)
  if (Number.isNaN(milliseconds)) return instant
  return new Date(milliseconds).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' })
}

const MILLISECONDS_PER_DAY = 86_400_000

/** A window of whole UTC days, from the midnight it starts at up to the
 *  midnight it ends before: "7 whole UTC days, 2026-12-21 through 2026-12-27". */
export function wholeUtcDaysText(windowStart: string, windowEnd: string): string {
  const start = instantMilliseconds(windowStart)
  const end = instantMilliseconds(windowEnd)
  if (Number.isNaN(start) || Number.isNaN(end) || end <= start) return `${windowStart} to ${windowEnd}`
  const days = Math.round((end - start) / MILLISECONDS_PER_DAY)
  const firstDay = new Date(start).toISOString().slice(0, 10)
  const lastDay = new Date(end - 1).toISOString().slice(0, 10)
  return days === 1 ? `1 whole UTC day, ${firstDay}` : `${days} whole UTC days, ${firstDay} through ${lastDay}`
}

// ---- Proposals -------------------------------------------------------------

/** Proposed first, then accepted, then applied; every other state after. */
const PROPOSAL_STATES_IN_PAGE_ORDER: readonly string[] = [ProposalProposed, ProposalAccepted, ProposalApplied]

function pageRankOf(state: string): number {
  const rank = PROPOSAL_STATES_IN_PAGE_ORDER.indexOf(state)
  return rank === -1 ? PROPOSAL_STATES_IN_PAGE_ORDER.length : rank
}

/** The proposals in the page's order, keeping the server's order (newest
 *  first) within each state. */
export function proposalsInPageOrder(proposals: readonly ChangeProposal[]): ChangeProposal[] {
  return proposals
    .map((proposal, index) => ({ proposal, index }))
    .sort((a, b) => pageRankOf(a.proposal.state) - pageRankOf(b.proposal.state) || a.index - b.index)
    .map(entry => entry.proposal)
}

export interface ProposalSection {
  readonly title: string
  readonly proposals: readonly ChangeProposal[]
}

/** One section for each of the three states, then one for the rest; a
 *  section with nothing in it is left out. */
export function proposalSections(proposals: readonly ChangeProposal[]): ProposalSection[] {
  const ordered = proposalsInPageOrder(proposals)
  const sections: ProposalSection[] = PROPOSAL_STATES_IN_PAGE_ORDER.map(state => ({
    title: capitalized(wordsOf(state)),
    proposals: ordered.filter(proposal => proposal.state === state),
  }))
  sections.push({ title: 'Other states', proposals: ordered.filter(proposal => pageRankOf(proposal.state) === PROPOSAL_STATES_IN_PAGE_ORDER.length) })
  return sections.filter(section => section.proposals.length > 0)
}

export function proposedCount(proposals: readonly ChangeProposal[]): number {
  return proposals.filter(proposal => proposal.state === ProposalProposed).length
}

/** The decisions this page has a form for, each sending the body its route
 *  takes. Which of them a proposal allows now is the server's to say. */
const DECISIONS_WITH_A_FORM: readonly ProposalDecisionKind[] = [DecisionAccept, DecisionDismiss, DecisionRecordApplied]

/** What a proposal's card offers, read from the proposal's allowed_decisions. */
export interface ProposalControls {
  /** The decisions the server allows now that this page has a form for, in
   *  the server's order. */
  readonly decisions: readonly ProposalDecisionKind[]
  /** Any it allows that this page has no form for, shown by name. */
  readonly decisionsWithoutAForm: readonly ProposalDecisionKind[]
  /** The answer named no allowed decisions at all: a server built before
   *  allowed_decisions. The card says so and offers nothing. */
  readonly allowedDecisionsMissing: boolean
}

export function proposalControls(proposal: ChangeProposal): ProposalControls {
  const allowed: unknown = proposal.allowed_decisions
  if (!Array.isArray(allowed)) return { decisions: [], decisionsWithoutAForm: [], allowedDecisionsMissing: true }
  const decisions = allowed as readonly ProposalDecisionKind[]
  return {
    decisions: decisions.filter(decision => DECISIONS_WITH_A_FORM.includes(decision)),
    decisionsWithoutAForm: decisions.filter(decision => !DECISIONS_WITH_A_FORM.includes(decision)),
    allowedDecisionsMissing: false,
  }
}

export function decisionControlName(decision: ProposalDecisionKind): string {
  if (decision === DecisionAccept) return 'Accept'
  if (decision === DecisionDismiss) return 'Dismiss'
  if (decision === DecisionRecordApplied) return 'Record applied'
  return decision
}

/** Whether the control that sent `decision` is still drawn: after a 409 the
 *  proposal is redrawn as the server has it, and its message must stay in
 *  view when the control it came from is gone. */
export function decisionControlDrawn(decision: ProposalDecisionKind, controls: ProposalControls): boolean {
  return controls.decisions.includes(decision)
}

/** One decision a person made on a proposal, as its card states it. */
export interface DecisionMade {
  readonly made: 'Accepted' | 'Dismissed'
  readonly by: string
  readonly at: string
  /** What the note is: an acceptance's note, or a dismissal's reason. */
  readonly noteLabel: 'Note' | 'Reason'
  readonly note: string
}

function decisionMade(made: DecisionMade['made'], noteLabel: DecisionMade['noteLabel'], decision: ProposalDecision): DecisionMade {
  return { made, by: decision.by, at: decision.at, noteLabel, note: decision.note ?? '' }
}

/** Every decision a proposal records, the earliest first: its acceptance,
 *  which the server keeps after a dismissal, and its dismissal. */
export function decisionsMade(proposal: ChangeProposal): DecisionMade[] {
  const made: DecisionMade[] = []
  if (proposal.acceptance) made.push(decisionMade('Accepted', 'Note', proposal.acceptance))
  if (proposal.dismissal) made.push(decisionMade('Dismissed', 'Reason', proposal.dismissal))
  return made.sort((a, b) => instantMilliseconds(a.at) - instantMilliseconds(b.at))
}

/** The element a proposal's card is drawn as, for a link from a run's group. */
export function proposalElementId(proposalId: string): string {
  return `session-review-${proposalId}`
}

/** The copy of a proposal to draw: the one a decision answered, while it is
 *  newer than the listed one, so the card shows the server's answer before
 *  the list is read again. */
export function proposalShown(listed: ChangeProposal, answered: ChangeProposal | undefined): ChangeProposal {
  if (!answered || answered.id !== listed.id) return listed
  return instantMilliseconds(answered.updated_at) > instantMilliseconds(listed.updated_at) ? answered : listed
}

export function proposalsShown(listed: readonly ChangeProposal[], answered: ReadonlyMap<string, ChangeProposal>): ChangeProposal[] {
  return listed.map(proposal => proposalShown(proposal, answered.get(proposal.id)))
}

/** One part of what a time waste group, or a proposal for one, counts by. */
export interface KeyPart {
  readonly name: string
  readonly value: string
  readonly description: string
  readonly standing: VocabularyStanding | null
}

type NamedTimeWasteKey = TimeWasteKey & { readonly repository_name?: string; readonly machine_name?: string }

/** The repository, command, step kind, machine and harness a key names. A part the
 *  waste kind is counted by but the key leaves empty says so. */
export function timeWasteKeyParts(key: NamedTimeWasteKey, vocabulary: Vocabulary | null, harnessLabel: (harness: string) => string): KeyPart[] {
  const countedBy = vocabulary?.waste_kinds.find(kind => kind.kind === key.waste_kind)?.key
  const parts: KeyPart[] = []
  if (key.repository_id !== undefined || key.repository_name || countedBy === WasteKeyRepository || countedBy === WasteKeyCommand) {
    parts.push({ name: 'Repository', value: repositoryLabel(key.repository_id, key.repository_name), description: '', standing: null })
  }
  // A group recorded before waste was counted per command has none to show.
  if (key.command_name) {
    parts.push({ name: 'Command', value: key.command_name, description: '', standing: null })
  }
  if (key.step_kind) {
    const kind = describedKind(key.step_kind, vocabulary?.step_kinds ?? null)
    parts.push({ name: 'Step kind', value: kind.label, description: kind.description, standing: kind.standing })
  }
  if (key.machine_id || key.machine_name || countedBy === WasteKeyMachine) {
    parts.push({ name: 'Machine', value: machineLabel(key.machine_id, key.machine_name), description: '', standing: null })
  }
  if (key.harness || countedBy === WasteKeyHarness) {
    parts.push({ name: 'Harness', value: key.harness ? harnessLabel(key.harness) : 'no harness', description: '', standing: null })
  }
  return parts
}

/** What a proposal aims at: a failure kind, or a kind of wasted time and its key. */
export type ProposalAim =
  | { readonly kind: 'failure'; readonly failureKind: DescribedValue; readonly groupId: string }
  | { readonly kind: 'time'; readonly wasteKind: DescribedValue; readonly keyParts: readonly KeyPart[]; readonly groupId: string }
  | { readonly kind: 'none' }

export function proposalAim(proposal: ChangeProposal, vocabulary: Vocabulary | null, harnessLabel: (harness: string) => string): ProposalAim {
  if (proposal.time_waste) {
    return {
      kind: 'time',
      wasteKind: describedKind(proposal.time_waste.waste_kind, vocabulary?.waste_kinds ?? null),
      keyParts: timeWasteKeyParts(proposal.time_waste, vocabulary, harnessLabel),
      groupId: proposal.time_waste.group_id,
    }
  }
  if (proposal.failure_kind) {
    return {
      kind: 'failure',
      failureKind: describedKind(proposal.failure_kind, vocabulary?.failure_kinds ?? null),
      groupId: proposal.failure_group_id ?? '',
    }
  }
  return { kind: 'none' }
}

/** What a card says where a draft's title goes while there is none: a slow
 *  command waits for an agent to investigate it, and a failure for the model
 *  that drafts its proposal. */
export function draftingText(proposal: ChangeProposal): string {
  if (proposal.time_waste && !proposal.operation_id) {
    return 'Waiting for an agent to read this command’s scripts, time its parts and propose a change.'
  }
  return 'A model is drafting this proposal.'
}

/** Why a proposal has no draft. Finding no change worth making is an answer,
 *  not a fault. */
export function proposalFailureText(failure: { readonly code: string; readonly message: string }): { readonly text: string; readonly isFault: boolean } {
  if (failure.code === FailureNoChangeFound) return { text: `No change is worth proposing: ${failure.message}`, isFault: false }
  return { text: `The draft failed: ${failure.code}: ${failure.message}`, isFault: true }
}

/** A measured time. Under ten minutes it keeps its seconds, since a change
 *  worth half a minute must show in the two times it is between. */
function formatMeasuredTime(seconds: number): string {
  const whole = Math.round(seconds)
  if (whole < 60 || whole >= 600 || whole % 60 === 0) return formatReviewDuration(whole)
  return `${Math.floor(whole / 60)} min ${whole % 60} s`
}

/** The times an investigated proposal stands on, as its card states them. */
export function measurementText(measurement: Measurement): string {
  const runs = measurement.runs_measured === 1 ? '1 run' : `${measurement.runs_measured} runs`
  return `${formatMeasuredTime(measurement.seconds_now)} now, over ${runs}; about ${formatMeasuredTime(measurement.seconds_expected)} after the change`
}

/** How often and how long a group's steps ran; '' when it was recorded
 *  before runs were counted, or counts no steps. */
export function evidenceRunsText(evidence: TimeWasteEvidence): string {
  if (!evidence.runs) return ''
  const runs = evidence.runs === 1 ? '1 run' : `${evidence.runs} runs`
  return `${runs}, the middle one ${formatReviewDuration(evidence.median_step_seconds ?? 0)} long.`
}

// ---- Later checks ----------------------------------------------------------

/** Whether a later check compared its two windows: only then does it carry
 *  p-values, and only then does `succeeded` say anything. */
export function laterCheckWindowsCompared(check: { readonly p_value_cut?: number; readonly p_value_worse?: number }): boolean {
  return check.p_value_cut !== undefined || check.p_value_worse !== undefined
}

export function formatPValue(pValue: number): string {
  return pValue < 0.001 ? 'under 0.001' : pValue.toFixed(3)
}

/** "3 of 40 chats (8%)". */
export function failureShareText(window: LaterCheckWindowCount): string {
  if (window.chats_in_window === 0) return 'no chats'
  const share = formatShare(window.chats_with_failure, window.chats_in_window)
  return `${window.chats_with_failure} of ${window.chats_in_window} chats (${share})`
}

/** A time check's middle sample, in the unit the check names: a length for
 *  seconds, a whole percent for a share from 0 to 1. A unit this page does not
 *  know shows the number as sent, with the unit's name. */
export function timeLaterCheckMedianText(sampleUnit: SampleUnit, median: number | undefined): string {
  if (median === undefined) return 'no samples'
  if (sampleUnit === SampleUnitSeconds) return formatReviewDuration(median)
  if (sampleUnit === SampleUnitShare) return `${Math.round(median * 100)}%`
  return sampleUnit ? `${median} ${sampleUnit}` : `${median} (the server named no unit)`
}

// ---- The time table --------------------------------------------------------

export interface KindTimeRow {
  readonly kind: DescribedValue
  readonly seconds: number
  /** Of the list's whole time. */
  readonly share: string
}

export interface StateTimeRow {
  readonly state: string
  readonly label: string
  readonly seconds: number
  readonly share: string
}

export interface LeftOutRow {
  readonly reason: DescribedValue
  readonly sessions: number
}

export interface CoverageView {
  readonly sessionsWithTime: number
  readonly sessionsLeftOut: readonly LeftOutRow[]
  readonly toolRunningSeconds: number
  readonly foregroundStepSeconds: number
  readonly unsortedSeconds: number
  /** Unsorted time as a share of the time in the tool-running state. */
  readonly unsortedShareOfToolRunning: string
}

/** One step kind's time in a repository or on a machine. */
export interface StepKindTime {
  readonly kind: DescribedValue
  readonly seconds: number
  readonly foregroundSeconds: number
  readonly backgroundSeconds: number
}

/** The kinds a row names, the largest first, and the rest for its hover label. */
export interface StepKindsOfRow {
  readonly shown: readonly StepKindTime[]
  readonly more: readonly StepKindTime[]
}

export interface RepositoryTimeRow {
  readonly key: string
  readonly repositoryId: number
  readonly label: string
  readonly sessions: number
  readonly foregroundSeconds: number
  readonly backgroundSeconds: number
  readonly stepKinds: StepKindsOfRow
  readonly rerunSeconds: number
  readonly cutOffSeconds: number
}

export interface MachineTimeRow {
  readonly key: string
  readonly machineId: string
  readonly label: string
  readonly sessions: number
  readonly states: readonly StateTimeRow[]
  readonly foregroundSeconds: number
  readonly foregroundStepKinds: StepKindsOfRow
  readonly contentionSeconds: number
}

export interface LongestStepRow {
  readonly key: string
  readonly sessionId: string
  readonly toolId: string
  readonly toolName: string
  readonly repositoryLabel: string
  readonly machineLabel: string
  readonly kind: DescribedValue
  readonly label: string
  readonly seconds: number
  readonly startedAt: string
  readonly inBackground: boolean
  readonly endedAs: string
  readonly repeatsToolId: string
}

export interface TimeTableView {
  readonly windowText: string
  readonly coverage: CoverageView
  readonly states: readonly StateTimeRow[]
  readonly foreground: readonly KindTimeRow[]
  readonly background: readonly KindTimeRow[]
  readonly repositories: readonly RepositoryTimeRow[]
  readonly machines: readonly MachineTimeRow[]
  readonly longestSteps: readonly LongestStepRow[]
}

/** How many of a row's step kinds it names before the rest go in its hover
 *  label. Unsorted time is named whatever its size. */
export const STEP_KINDS_NAMED_PER_ROW = 3

function totalSeconds(list: readonly { readonly seconds: number }[]): number {
  return list.reduce((sum, entry) => sum + entry.seconds, 0)
}

/** Every kind in the server's order: the vocabulary's, then any kind it lacks,
 *  by name, so the rows add up to the whole. None is folded into another,
 *  unsorted included. */
export function kindTimeRows(list: readonly KindSeconds[], stepKinds: readonly StepKindDescription[] | null): KindTimeRow[] {
  const whole = totalSeconds(list)
  return list.map(entry => ({ kind: describedKind(entry.kind, stepKinds), seconds: entry.seconds, share: formatShare(entry.seconds, whole) }))
}

export function stateTimeRows(list: readonly StateSeconds[]): StateTimeRow[] {
  const whole = totalSeconds(list)
  return list.map(entry => ({ state: entry.state, label: wordsOf(entry.state), seconds: entry.seconds, share: formatShare(entry.seconds, whole) }))
}

export function coverageView(coverage: TimeCoverage, exclusions: readonly ProfileExclusionDescription[] | null): CoverageView {
  return {
    sessionsWithTime: coverage.sessions_with_time,
    sessionsLeftOut: coverage.sessions_left_out.map(entry => ({ reason: describedExclusion(entry.reason, exclusions), sessions: entry.sessions })),
    toolRunningSeconds: coverage.tool_running_seconds,
    foregroundStepSeconds: coverage.foreground_step_seconds,
    unsortedSeconds: coverage.unsorted_seconds,
    unsortedShareOfToolRunning: formatShare(coverage.unsorted_seconds, coverage.tool_running_seconds),
  }
}

/** A row's step kinds, foreground and background added up, the largest
 *  first. The first few are named, and unsorted time is named too wherever it
 *  falls, so it is never hidden behind the others. */
export function stepKindsOfRow(
  foreground: readonly KindSeconds[],
  background: readonly KindSeconds[],
  stepKinds: readonly StepKindDescription[] | null,
  named: number = STEP_KINDS_NAMED_PER_ROW,
): StepKindsOfRow {
  const byKind = new Map<string, { foreground: number; background: number; order: number }>()
  const add = (entry: KindSeconds, side: 'foreground' | 'background') => {
    const totals = byKind.get(entry.kind) ?? { foreground: 0, background: 0, order: byKind.size }
    totals[side] += entry.seconds
    byKind.set(entry.kind, totals)
  }
  for (const entry of foreground) add(entry, 'foreground')
  for (const entry of background) add(entry, 'background')
  const all = [...byKind.entries()]
    .map(([kind, totals]) => ({
      time: {
        kind: describedKind(kind, stepKinds),
        seconds: totals.foreground + totals.background,
        foregroundSeconds: totals.foreground,
        backgroundSeconds: totals.background,
      },
      order: totals.order,
    }))
    .sort((a, b) => b.time.seconds - a.time.seconds || a.order - b.order)
    .map(entry => entry.time)
  const shown = all.filter((time, index) => index < named || time.kind.raw === StepUnsorted)
  return { shown, more: all.filter(time => !shown.includes(time)) }
}

/** A step kind's hover label in a row: its two sides and what it means. */
export function stepKindTimeHoverText(time: StepKindTime): string {
  const sides = `${formatReviewDuration(time.foregroundSeconds)} in the foreground, ${formatReviewDuration(time.backgroundSeconds)} in the background.`
  if (time.kind.standing === 'not_in_vocabulary') return `${sides} The vocabulary does not list this kind.`
  return time.kind.description ? `${sides} ${time.kind.description}` : sides
}

/** The hover label of a row's kinds that are not named. */
export function moreStepKindsText(more: readonly StepKindTime[]): string {
  return more.map(time => `${time.kind.label} ${formatReviewDuration(time.seconds)}`).join(', ')
}

export function repositoryTimeRows(list: readonly RepositoryTime[], stepKinds: readonly StepKindDescription[] | null): RepositoryTimeRow[] {
  return list.map(repository => ({
    key: String(repository.repository_id),
    repositoryId: repository.repository_id,
    label: repositoryLabel(repository.repository_id, repository.repository_name),
    sessions: repository.sessions,
    foregroundSeconds: repository.foreground_seconds,
    backgroundSeconds: repository.background_seconds,
    stepKinds: stepKindsOfRow(repository.foreground, repository.background, stepKinds),
    rerunSeconds: repository.rerun_seconds,
    cutOffSeconds: repository.cut_off_seconds,
  }))
}

export function machineTimeRows(list: readonly MachineTime[], stepKinds: readonly StepKindDescription[] | null): MachineTimeRow[] {
  return list.map(machine => ({
    key: machine.machine_id,
    machineId: machine.machine_id,
    label: machineLabel(machine.machine_id, machine.machine_name),
    sessions: machine.sessions,
    states: stateTimeRows(machine.states),
    foregroundSeconds: totalSeconds(machine.foreground),
    foregroundStepKinds: stepKindsOfRow(machine.foreground, [], stepKinds),
    contentionSeconds: machine.contention_seconds,
  }))
}

export function longestStepRows(list: readonly TimeTableStep[], stepKinds: readonly StepKindDescription[] | null): LongestStepRow[] {
  return list.map(step => ({
    key: `${step.session_id} ${step.tool_id}`,
    sessionId: step.session_id,
    toolId: step.tool_id,
    toolName: step.tool_name,
    repositoryLabel: repositoryLabel(step.repository_id, step.repository_name),
    machineLabel: machineLabel(step.machine_id, step.machine_name),
    kind: describedKind(step.kind, stepKinds),
    label: step.label,
    seconds: step.seconds,
    startedAt: step.started_at,
    inBackground: step.in_background,
    endedAs: wordsOf(step.ended_as),
    repeatsToolId: step.repeats_tool_id ?? '',
  }))
}

/** Every row the "Where the time went" tab draws. */
export function timeTableView(table: TimeTable, vocabulary: Vocabulary | null): TimeTableView {
  const stepKinds = vocabulary?.step_kinds ?? null
  return {
    windowText: wholeUtcDaysText(table.window_start, table.window_end),
    coverage: coverageView(table.coverage, vocabulary?.profile_exclusions ?? null),
    states: stateTimeRows(table.states),
    foreground: kindTimeRows(table.foreground, stepKinds),
    background: kindTimeRows(table.background, stepKinds),
    repositories: repositoryTimeRows(table.repositories, stepKinds),
    machines: machineTimeRows(table.machines, stepKinds),
    longestSteps: longestStepRows(table.longest_steps, stepKinds),
  }
}

// ---- A run -----------------------------------------------------------------

export interface FailureGroupRow {
  readonly id: string
  readonly failureKind: DescribedValue
  readonly chats: number
  readonly findings: number
  readonly proposalId: string
}

export function failureGroupRows(groups: readonly FailureGroup[], vocabulary: Vocabulary | null): FailureGroupRow[] {
  return groups.map(group => ({
    id: group.id,
    failureKind: describedKind(group.failure_kind, vocabulary?.failure_kinds ?? null),
    chats: group.chat_count,
    findings: group.finding_count,
    proposalId: group.change_proposal_id ?? '',
  }))
}

export interface TimeWasteGroupRow {
  readonly id: string
  readonly wasteKind: DescribedValue
  readonly keyParts: readonly KeyPart[]
  readonly seconds: number
  readonly sessions: number
  readonly earnsProposal: boolean
  /** The bar a group passes to earn a proposal, from the vocabulary; '' when
   *  the vocabulary does not list the kind. */
  readonly bar: string
  readonly proposalId: string
}

export function timeWasteGroupRows(
  groups: readonly TimeWasteGroup[],
  vocabulary: Vocabulary | null,
  harnessLabel: (harness: string) => string,
): TimeWasteGroupRow[] {
  return groups.map(group => {
    const kind = vocabulary?.waste_kinds.find(candidate => candidate.kind === group.waste_kind)
    return {
      id: group.id,
      wasteKind: describedKind(group.waste_kind, vocabulary?.waste_kinds ?? null),
      keyParts: timeWasteKeyParts(group, vocabulary, harnessLabel),
      seconds: group.seconds,
      sessions: group.session_count,
      earnsProposal: group.earns_proposal,
      bar: !kind
        ? ''
        : !kind.proposable
        ? 'Counted only: a proposal is opened for one command of one repository, and this kind is not counted by command.'
        : `A group earns a proposal when it cost ${formatReviewDuration(kind.minimum_hours * 3600)} or more across ${kind.minimum_sessions} or more sessions that each lost ${formatReviewDuration(kind.session_minimum_minutes * 60)}.`,
      proposalId: group.change_proposal_id ?? '',
    }
  })
}

/** The run to draw: the newest the list holds, or the one this page started
 *  while the list has not caught up with it. */
export function runToShow(listed: ReviewRun | null, started: ReviewRun | null): ReviewRun | null {
  if (!started) return listed
  if (!listed) return started
  if (listed.id === started.id) return listed
  return instantMilliseconds(listed.created_at) > instantMilliseconds(started.created_at) ? listed : started
}
