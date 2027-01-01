import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { MemoryRouter } from 'react-router-dom'
import { describe, expect, it } from 'vitest'
import { ApiError, ChatContext } from '@kayushkin/chat-core'
import type { ChangeProposal } from '@kayushkin/session-review-types'
import {
  DecisionAccept,
  DecisionDismiss,
  DecisionRecordApplied,
  DefaultTimeTableDays,
  FailureNoChangeFound,
  ProposalApplied,
  ProposalDismissed,
  ProposalDrafting,
  SampleUnitSeconds,
  SampleUnitShare,
  StepOtherTool,
  StepUnsorted,
  WasteKeyHarness,
  WasteMachineContention,
  WasteSlowStep,
} from '@kayushkin/session-review-types'
import { BridgeSessionReview } from '../src/components/BridgeSessionReview'
import { BridgeContext, DEFAULT_BRIDGE_ROUTES, type BridgeConfig } from '../src/context'
import { BRIDGE_PAGES } from '../src/pages'
import {
  acceptProposalBody,
  decisionControlDrawn,
  decisionControlName,
  decisionsMade,
  dismissProposalBody,
  draftingText,
  evidenceRunsText,
  failureGroupRows,
  failureShareText,
  formatPValue,
  formatReviewDuration,
  formatShare,
  laterCheckWindowsCompared,
  loadSessionReviewRead,
  measurementText,
  postSessionReviewWrite,
  proposalControls,
  proposalFailureText,
  proposalSections,
  proposalShown,
  proposalsInPageOrder,
  proposalsShown,
  proposedCount,
  readReviewRun,
  recordAppliedBody,
  runToShow,
  sessionReviewProposalDecisionPath,
  sessionReviewTimeTablePath,
  sessionReviewUnavailable,
  startRunBody,
  stepKindsOfRow,
  timeLaterCheckMedianText,
  timeTableView,
  timeWasteGroupRows,
  timeWasteKeyParts,
  wholeUtcDaysText,
  writeFailureText,
} from '../src/sessionReview'
import type { FetchFn } from '../src/types'
import { harnessesPoll } from '../src/useBridgeHarnesses'
import {
  sessionReviewLatestRunPoll,
  sessionReviewProposalsPoll,
  sessionReviewTimeTablePoll,
  sessionReviewVocabularyPoll,
} from '../src/useSessionReview'
import {
  DECISION_THE_PAGE_HAS_NO_FORM_FOR,
  EXAMPLE_MACHINE_ID,
  EXAMPLE_REPOSITORY_NAME,
  KIND_NOT_IN_THE_VOCABULARY,
  LATEST_RUN_ID,
  REASON_NOT_IN_THE_VOCABULARY,
  SESSION_IN_THE_BACKGROUND,
  SESSION_WITH_THE_LONGEST_STEP,
  proposalAccepted,
  proposalAppliedForFailure,
  proposalAppliedForLostTime,
  proposalDismissed,
  proposalDraftFailed,
  proposalDrafting,
  proposalInAStateThePageDoesNotKnow,
  proposalProposedForFailure,
  proposalProposedForLostTime,
  sessionReviewFixtureFetch,
  sessionReviewFixtureProposals,
  sessionReviewFixtureRun,
  sessionReviewFixtureRunWithEvidence,
  sessionReviewFixtureTimeTable,
  sessionReviewFixtureVocabulary,
} from './fixtures/sessionReviewFixture'

const vocabulary = sessionReviewFixtureVocabulary
const proposals = sessionReviewFixtureProposals.proposals
const harnessLabel = (harness: string) => (harness === 'claude_code' ? 'Claude Code' : harness)

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
const page = (status: number, html: string) => new Response(html, { status, headers: { 'Content-Type': 'text/html' } })
const plain = (status: number, text: string) => new Response(text, { status, headers: { 'Content-Type': 'text/plain; charset=utf-8' } })
const refusal = (status: number, code: string, message: string, extra: object = {}) => json(status, { error: { code, message }, ...extra })

/** A fetch that answers every call with `answer`, or throws it, and keeps what it was asked. */
function fetchAnswering(answer: () => Response | Error) {
  const calls: { url: string; init?: RequestInit }[] = []
  const fetchFn: FetchFn = async (url, init) => {
    calls.push({ url, init })
    const next = answer()
    if (next instanceof Error) throw next
    return next
  }
  return { fetchFn, calls }
}

const ids = (list: readonly ChangeProposal[]) => list.map(proposal => proposal.id)

describe('the order proposals are drawn in', () => {
  it('puts proposed first, then accepted, then applied, then every other state, keeping the server’s order inside each', () => {
    expect(ids(proposalsInPageOrder(proposals))).toEqual([
      'change_proposal_000009',
      'change_proposal_000007',
      'change_proposal_000006',
      'change_proposal_000005',
      'change_proposal_000004',
      'change_proposal_000008',
      'change_proposal_000003',
      'change_proposal_000002',
      'change_proposal_000001',
    ])
  })

  it('makes one section for each of the three states and one for the rest, leaving out an empty one', () => {
    expect(proposalSections(proposals).map(section => [section.title, ids(section.proposals)])).toEqual([
      ['Proposed', ['change_proposal_000009', 'change_proposal_000007']],
      ['Accepted', ['change_proposal_000006']],
      ['Applied', ['change_proposal_000005', 'change_proposal_000004']],
      ['Other states', ['change_proposal_000008', 'change_proposal_000003', 'change_proposal_000002', 'change_proposal_000001']],
    ])
    expect(proposalSections([proposalDismissed, proposalProposedForFailure]).map(section => section.title)).toEqual(['Proposed', 'Other states'])
    expect(proposalSections([])).toEqual([])
  })

  it('counts only the proposals waiting on a decision', () => {
    expect(proposedCount(proposals)).toBe(2)
  })
})

describe('durations', () => {
  it.each([
    [0, '0 s'],
    [0.4, 'under 1 s'],
    [35, '35 s'],
    [59.4, '59 s'],
    [59.6, '1 min'],
    [240, '4 min'],
    [3_599, '1 h'],
    [3_600, '1 h'],
    [4_800, '1 h 20 min'],
    [4_442_700, '1,234 h 5 min'],
  ])('%s seconds read “%s”', (seconds, text) => {
    expect(formatReviewDuration(seconds)).toBe(text)
  })

  it('shows a number it cannot read as a length as it came', () => {
    expect(formatReviewDuration(-5)).toBe('-5 s')
    expect(formatReviewDuration(Number.NaN)).toBe('NaN s')
  })

  it('writes a share as a whole percent, and nothing when the whole is nothing', () => {
    expect(formatShare(1, 3)).toBe('33%')
    expect(formatShare(1, 1_000)).toBe('under 1%')
    expect(formatShare(0, 10)).toBe('0%')
    expect(formatShare(5, 0)).toBe('')
  })
})

describe('the rows the time table draws', () => {
  const view = timeTableView(sessionReviewFixtureTimeTable, vocabulary)

  it('lists every step kind in the server’s order with its share, unsorted as unsorted, adding up to the timed steps', () => {
    expect(view.foreground.map(row => [row.kind.raw, row.seconds, row.share])).toEqual([
      ['test', 7_000, '39%'],
      ['build', 5_000, '28%'],
      ['file_tool', 1_500, '8%'],
      ['other_tool', 1_000, '6%'],
      [StepUnsorted, 3_000, '17%'],
      [KIND_NOT_IN_THE_VOCABULARY, 500, '3%'],
    ])
    expect(view.foreground.reduce((sum, row) => sum + row.seconds, 0)).toBe(view.coverage.foregroundStepSeconds)
    expect(view.foreground.find(row => row.kind.raw === StepUnsorted)?.kind).toEqual({
      raw: StepUnsorted,
      label: 'unsorted',
      description: 'A shell command no rule sorts.',
      standing: 'in_vocabulary',
    })
    expect(view.background.map(row => [row.kind.label, row.share])).toEqual([['test', '100%']])
  })

  it('shows a kind the vocabulary does not list as the server sent it, and keeps it', () => {
    expect(view.foreground.at(-1)?.kind).toEqual({
      raw: KIND_NOT_IN_THE_VOCABULARY,
      label: KIND_NOT_IN_THE_VOCABULARY,
      description: '',
      standing: 'not_in_vocabulary',
    })
  })

  it('still lists unsorted time, and every other kind, before the vocabulary is read', () => {
    const unread = timeTableView(sessionReviewFixtureTimeTable, null)
    expect(unread.foreground.map(row => row.kind.raw)).toEqual(view.foreground.map(row => row.kind.raw))
    expect(unread.foreground[4].kind).toMatchObject({ raw: StepUnsorted, label: StepUnsorted, standing: 'vocabulary_not_read' })
    expect(unread.coverage.sessionsLeftOut[0].reason.standing).toBe('vocabulary_not_read')
  })

  it('puts unsorted time beside the time in the tool-running state, and says why sessions were left out', () => {
    expect(view.coverage).toMatchObject({
      sessionsWithTime: 12,
      toolRunningSeconds: 20_000,
      foregroundStepSeconds: 18_000,
      unsortedSeconds: 3_000,
      unsortedShareOfToolRunning: '15%',
    })
    expect(view.coverage.sessionsLeftOut.map(row => [row.reason.raw, row.reason.standing, row.reason.description, row.sessions])).toEqual([
      ['harness_subagent', 'in_vocabulary', 'A harness subagent, whose time is its parent’s.', 5],
      [REASON_NOT_IN_THE_VOCABULARY, 'not_in_vocabulary', '', 1],
    ])
  })

  it('lists the time in each state in words, with its share', () => {
    expect(view.states.map(row => [row.label, row.share])).toEqual([
      ['tool running', '63%'],
      ['model generating', '28%'],
      ['awaiting user', '9%'],
    ])
    expect(view.windowText).toBe('7 whole UTC days, 2026-12-21 through 2026-12-27')
  })

  it('names each repository, and the time in none, with its largest step kinds and unsorted time wherever it falls', () => {
    const [named, none] = view.repositories
    expect(named).toMatchObject({ label: EXAMPLE_REPOSITORY_NAME, sessions: 6, foregroundSeconds: 14_500, backgroundSeconds: 2_400, rerunSeconds: 1_200, cutOffSeconds: 600 })
    expect(named.stepKinds.shown.map(time => [time.kind.raw, time.seconds, time.foregroundSeconds, time.backgroundSeconds])).toEqual([
      ['test', 9_400, 7_000, 2_400],
      ['build', 5_000, 5_000, 0],
      ['file_tool', 1_500, 1_500, 0],
      [StepUnsorted, 100, 100, 0],
    ])
    expect(named.stepKinds.more.map(time => time.kind.raw)).toEqual([StepOtherTool])
    expect(none.label).toBe('no repository')
    expect(none.stepKinds.shown.map(time => time.kind.raw)).toEqual([StepUnsorted, KIND_NOT_IN_THE_VOCABULARY, StepOtherTool])
    expect(none.stepKinds.more).toEqual([])
  })

  it('keeps the first kind seen first when two kinds took the same time', () => {
    const tied = stepKindsOfRow([{ kind: 'build', seconds: 60 }], [{ kind: 'test', seconds: 60 }], vocabulary.step_kinds, 1)
    expect(tied.shown.map(time => time.kind.raw)).toEqual(['build'])
    expect(tied.more.map(time => time.kind.raw)).toEqual(['test'])
  })

  it('names each machine, and the sessions on no known machine', () => {
    expect(view.machines.map(row => [row.key, row.label, row.sessions, row.foregroundSeconds, row.contentionSeconds])).toEqual([
      [EXAMPLE_MACHINE_ID, 'build-box', 8, 13_000, 1_800],
      ['', 'no known machine', 1, 600, 0],
    ])
    expect(view.machines[0].states.map(state => state.label)).toEqual(['tool running', 'model generating'])
    expect(view.machines[0].foregroundStepKinds.shown.map(time => time.kind.raw)).toEqual(['test', 'build', StepUnsorted])
  })

  it('lists the longest steps with their session, repository, machine and how they ended', () => {
    expect(view.longestSteps).toEqual([
      expect.objectContaining({
        key: `${SESSION_WITH_THE_LONGEST_STEP} toolu_0000000000000000000002`,
        sessionId: SESSION_WITH_THE_LONGEST_STEP,
        repositoryLabel: EXAMPLE_REPOSITORY_NAME,
        machineLabel: 'build-box',
        label: 'go test ./...',
        seconds: 1_500,
        endedAs: 'time limit',
        inBackground: false,
        repeatsToolId: 'toolu_0000000000000000000001',
      }),
      expect.objectContaining({
        sessionId: SESSION_IN_THE_BACKGROUND,
        repositoryLabel: 'no repository',
        machineLabel: 'no known machine',
        endedAs: 'completed',
        inBackground: true,
        repeatsToolId: '',
      }),
    ])
  })

  it('names the window in whole UTC days', () => {
    expect(wholeUtcDaysText('2026-12-27T00:00:00Z', '2026-12-28T00:00:00Z')).toBe('1 whole UTC day, 2026-12-27')
    expect(wholeUtcDaysText('2026-11-30T00:00:00Z', '2026-12-28T00:00:00Z')).toBe('28 whole UTC days, 2026-11-30 through 2026-12-27')
    expect(wholeUtcDaysText('soon', 'later')).toBe('soon to later')
  })
})

describe('the controls a proposal offers', () => {
  it('offers a form for each decision the server allows, in the server’s order, and nothing it does not', () => {
    expect(proposalControls(proposalProposedForFailure)).toEqual({
      decisions: [DecisionAccept, DecisionDismiss],
      decisionsWithoutAForm: [],
      allowedDecisionsMissing: false,
    })
    expect(proposalControls(proposalAccepted).decisions).toEqual([DecisionDismiss, DecisionRecordApplied])
    expect(proposalControls(proposalDraftFailed).decisions).toEqual([DecisionDismiss])
    expect(proposalControls({ ...proposalAccepted, allowed_decisions: [DecisionRecordApplied, DecisionDismiss] }).decisions).toEqual([
      DecisionRecordApplied,
      DecisionDismiss,
    ])
    // The state decides nothing here: a proposed proposal the server allows nothing on gets nothing.
    expect(proposalControls({ ...proposalProposedForFailure, allowed_decisions: [] }).decisions).toEqual([])
    for (const proposal of [proposalDrafting, proposalDismissed, proposalAppliedForFailure]) expect(proposalControls(proposal).decisions).toEqual([])
  })

  it('names a decision the page has no form for, and says when the server named none at all', () => {
    expect(proposalControls(proposalInAStateThePageDoesNotKnow)).toEqual({
      decisions: [],
      decisionsWithoutAForm: [DECISION_THE_PAGE_HAS_NO_FORM_FOR],
      allowedDecisionsMissing: false,
    })
    const fromAnOlderServer: Partial<ChangeProposal> = { ...proposalProposedForFailure }
    delete fromAnOlderServer.allowed_decisions
    expect(proposalControls(fromAnOlderServer as ChangeProposal)).toEqual({ decisions: [], decisionsWithoutAForm: [], allowedDecisionsMissing: true })
  })

  it('says when the control a refused decision came from is gone after the redraw', () => {
    expect(decisionControlDrawn(DecisionRecordApplied, proposalControls(proposalAccepted))).toBe(true)
    expect(decisionControlDrawn(DecisionRecordApplied, proposalControls(proposalAppliedForFailure))).toBe(false)
    expect(decisionControlDrawn(DecisionAccept, proposalControls(proposalDismissed))).toBe(false)
    expect(decisionControlName(DecisionRecordApplied)).toBe('Record applied')
    expect(decisionControlName(DECISION_THE_PAGE_HAS_NO_FORM_FOR)).toBe(DECISION_THE_PAGE_HAS_NO_FORM_FOR)
  })

  it('states an acceptance and a dismissal, each with its own note, the earliest first', () => {
    expect(decisionsMade(proposalDismissed)).toEqual([
      { made: 'Accepted', by: 'principal_000001', at: '2026-11-29T19:00:00Z', noteLabel: 'Note', note: 'Worth a try.' },
      { made: 'Dismissed', by: 'principal_000001', at: '2026-11-30T19:00:00Z', noteLabel: 'Reason', note: 'The prompt already says this.' },
    ])
    expect(decisionsMade(proposalAppliedForFailure).map(decision => [decision.made, decision.note])).toEqual([['Accepted', '']])
    const dismissedWhileProposed = { ...proposalDismissed, acceptance: undefined }
    expect(decisionsMade(dismissedWhileProposed).map(decision => decision.made)).toEqual(['Dismissed'])
    expect(decisionsMade(proposalProposedForFailure)).toEqual([])
  })

  it('sends a trimmed note, and nothing until a dismissal has a reason and an applied change has a name', () => {
    expect(acceptProposalBody('  worth a try  ')).toEqual({ note: 'worth a try' })
    expect(acceptProposalBody('')).toEqual({ note: '' })
    expect(dismissProposalBody('   ')).toBeNull()
    expect(dismissProposalBody(' the prompt says this already ')).toEqual({ reason: 'the prompt says this already' })
    expect(recordAppliedBody('')).toBeNull()
    expect(recordAppliedBody(' example-repo@0123abc ')).toEqual({ change_ref: 'example-repo@0123abc' })
    expect(startRunBody()).toEqual({})
  })

  it('addresses each decision and window by the route that takes it', () => {
    expect(sessionReviewProposalDecisionPath('/api/bridge', 'change_proposal_000007', 'dismiss')).toBe(
      '/api/bridge/session-review/proposals/change_proposal_000007/dismiss',
    )
    expect(sessionReviewProposalDecisionPath('/api/bridge', 'change_proposal_000006', DecisionRecordApplied)).toBe(
      '/api/bridge/session-review/proposals/change_proposal_000006/applied',
    )
    expect(sessionReviewTimeTablePath('/api/bridge', 14)).toBe('/api/bridge/session-review/time?window_days=14')
  })
})

describe('reading a route', () => {
  const url = '/api/bridge/session-review/proposals?limit=100'

  it('hands over the answer', async () => {
    const { fetchFn } = fetchAnswering(() => json(200, sessionReviewFixtureProposals))
    expect(await loadSessionReviewRead(fetchFn, url, 'Couldn’t read the proposals')).toEqual({
      ok: true,
      value: { state: 'answered', value: sessionReviewFixtureProposals },
    })
  })

  it('says session review is off, with the server’s message, when the server answers 503 session_review_off', async () => {
    const { fetchFn } = fetchAnswering(() => refusal(503, 'session_review_off', 'set session_review.turn_model_role to switch it on'))
    expect(await loadSessionReviewRead(fetchFn, url, 'Couldn’t read the proposals')).toEqual({
      ok: true,
      value: { state: 'off', message: 'set session_review.turn_model_role to switch it on' },
    })
  })

  it('says the server has no such routes when the router answers its plain-text 404', async () => {
    const { fetchFn } = fetchAnswering(() => plain(404, '404 page not found\n'))
    expect(await loadSessionReviewRead(fetchFn, url, 'Couldn’t read the proposals')).toEqual({ ok: true, value: { state: 'no_routes' } })
  })

  it('shows any other refusal with its code and message, at once', async () => {
    const { fetchFn } = fetchAnswering(() => refusal(403, 'operator_route', 'only an administrator may call this route'))
    expect(await loadSessionReviewRead(fetchFn, url, 'Couldn’t read the proposals')).toEqual({
      ok: false,
      error: 'Couldn’t read the proposals: operator_route: only an administrator may call this route (HTTP 403)',
      failure: 'refused',
    })
    const jsonNotFound = fetchAnswering(() => refusal(404, 'run_not_found', 'no run session_review_run_000009'))
    expect(await loadSessionReviewRead(jsonNotFound.fetchFn, url, 'Couldn’t read the run')).toMatchObject({ ok: false, failure: 'refused' })
  })

  it('leaves a read that got no answer to the poll’s retries', async () => {
    const gateway = fetchAnswering(() => page(503, '<html><head><title>503 Service Temporarily Unavailable</title></head><body></body></html>'))
    expect(await loadSessionReviewRead(gateway.fetchFn, url, 'Couldn’t read the proposals')).toEqual({
      ok: false,
      error: 'Couldn’t read the proposals: Service Temporarily Unavailable (HTTP 503)',
      failure: 'unreachable',
    })
    const offline = fetchAnswering(() => new TypeError('Failed to fetch'))
    expect(await loadSessionReviewRead(offline.fetchFn, url, 'Couldn’t read the proposals')).toEqual({
      ok: false,
      error: 'Couldn’t read the proposals: Failed to fetch',
      failure: 'unreachable',
    })
  })

  it('refuses an answer that is not JSON', async () => {
    const { fetchFn } = fetchAnswering(() => plain(200, 'hello'))
    expect(await loadSessionReviewRead(fetchFn, url, 'Couldn’t read the proposals')).toMatchObject({ ok: false, failure: 'refused' })
  })

  it('takes the page off when any read says off, and says so before saying the routes are missing', () => {
    const answered = { state: 'answered', value: {} } as const
    expect(sessionReviewUnavailable([answered, null])).toBeNull()
    expect(sessionReviewUnavailable([answered, { state: 'no_routes' }])).toEqual({ kind: 'no_routes' })
    expect(sessionReviewUnavailable([{ state: 'no_routes' }, { state: 'off', message: 'off for now' }])).toEqual({ kind: 'off', message: 'off for now' })
  })

  it('throws a run it cannot read as chat-core’s ApiError, naming the run', async () => {
    const missing = fetchAnswering(() => refusal(404, 'run_not_found', 'no such run'))
    const error = await readReviewRun(missing.fetchFn, '/api/bridge', 'session_review_run_000009').catch((err: unknown) => err)
    expect(error).toBeInstanceOf(ApiError)
    expect(error).toMatchObject({ status: 404, message: 'Couldn’t read session_review_run_000009: run_not_found: no such run (HTTP 404)' })
    const found = fetchAnswering(() => json(200, sessionReviewFixtureRunWithEvidence))
    expect(await readReviewRun(found.fetchFn, '/api/bridge', LATEST_RUN_ID)).toEqual(sessionReviewFixtureRunWithEvidence)
    expect(found.calls[0].url).toBe(`/api/bridge/session-review/runs/${LATEST_RUN_ID}`)
  })
})

describe('a decision', () => {
  const url = sessionReviewProposalDecisionPath('/api/bridge', proposalAccepted.id, 'applied')

  it('posts its body as JSON and hands over the proposal the server answers', async () => {
    const answered = { ...proposalAccepted, state: ProposalApplied }
    const { fetchFn, calls } = fetchAnswering(() => json(200, answered))
    expect(await postSessionReviewWrite(fetchFn, url, { change_ref: 'example-repo@0123abc' })).toEqual({ outcome: 'answered', value: answered })
    expect(calls).toEqual([
      { url, init: { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{"change_ref":"example-repo@0123abc"}' } },
    ])
  })

  it('shows the server’s words when it wants a person to decide', async () => {
    const { fetchFn } = fetchAnswering(() => refusal(403, 'person_required', 'a person accepts a proposal, not a session’s agent'))
    const outcome = await postSessionReviewWrite(fetchFn, url, {})
    expect(outcome).toEqual({ outcome: 'person_required', message: 'a person accepts a proposal, not a session’s agent' })
    if (outcome.outcome === 'answered') throw new Error('expected a refusal')
    expect(writeFailureText(outcome)).toBe('a person accepts a proposal, not a session’s agent')
  })

  it('hands over the proposal a 409 carries, so the card is drawn as the server has it', async () => {
    const asTheServerHasIt = { ...proposalAccepted, state: ProposalApplied, updated_at: '2026-12-27T19:00:00Z' }
    const { fetchFn } = fetchAnswering(() =>
      refusal(409, 'proposal_state_conflict', `${proposalAccepted.id} is applied; a proposal is recorded applied only while accepted`, {
        proposal: asTheServerHasIt,
      }),
    )
    const outcome = await postSessionReviewWrite(fetchFn, url, { change_ref: 'example-repo@0123abc' })
    expect(outcome).toEqual({
      outcome: 'state_conflict',
      message: `${proposalAccepted.id} is applied; a proposal is recorded applied only while accepted`,
      proposal: asTheServerHasIt,
    })
    if (outcome.outcome === 'answered') throw new Error('expected a refusal')
    expect(writeFailureText(outcome)).toBe(
      `${proposalAccepted.id} is applied; a proposal is recorded applied only while accepted. The proposal is shown as the server has it now.`,
    )
  })

  it('says session review is off, and shows any other refusal with its code', async () => {
    const off = fetchAnswering(() => refusal(503, 'session_review_off', 'not configured'))
    expect(await postSessionReviewWrite(off.fetchFn, url, {})).toEqual({ outcome: 'off', message: 'not configured' })
    const refused = fetchAnswering(() => refusal(400, 'invalid_body', 'reason is required'))
    const outcome = await postSessionReviewWrite(refused.fetchFn, url, {})
    expect(outcome).toEqual({ outcome: 'refused', refusal: { status: 400, code: 'invalid_body', message: 'reason is required' } })
    if (outcome.outcome === 'answered') throw new Error('expected a refusal')
    expect(writeFailureText(outcome)).toBe('invalid_body: reason is required (HTTP 400)')
    const conflictWithoutProposal = fetchAnswering(() => refusal(409, 'proposal_state_conflict', 'stale'))
    expect(await postSessionReviewWrite(conflictWithoutProposal.fetchFn, url, {})).toMatchObject({ outcome: 'refused' })
  })

  it('never claims a write that got no answer was refused, and never sends it again', async () => {
    const gateway = fetchAnswering(() => page(502, '<html><head><title>502 Bad Gateway</title></head></html>'))
    const outcome = await postSessionReviewWrite(gateway.fetchFn, url, {})
    expect(outcome).toEqual({ outcome: 'unanswered', message: 'HTTP 502: Bad Gateway' })
    if (outcome.outcome === 'answered') throw new Error('expected no answer')
    expect(writeFailureText(outcome)).toBe(
      'The server did not answer (HTTP 502: Bad Gateway), so this may or may not have been recorded. The page reads the server again.',
    )
    expect(gateway.calls).toHaveLength(1)
    const offline = fetchAnswering(() => new TypeError('Failed to fetch'))
    expect(await postSessionReviewWrite(offline.fetchFn, url, {})).toEqual({ outcome: 'unanswered', message: 'Failed to fetch' })
  })

  it('draws a decision’s answer until the list holds a newer copy', () => {
    const answered = { ...proposalAccepted, state: ProposalApplied, updated_at: '2026-12-27T19:00:00Z' }
    expect(proposalShown(proposalAccepted, answered)).toBe(answered)
    expect(proposalShown(proposalAccepted, undefined)).toBe(proposalAccepted)
    const listedLater = { ...answered, state: ProposalDismissed, updated_at: '2026-12-27T19:05:00Z' }
    expect(proposalShown(listedLater, answered)).toBe(listedLater)
    expect(proposalShown(proposalDismissed, answered)).toBe(proposalDismissed)
    expect(ids(proposalsShown(proposals, new Map([[answered.id, answered]])))).toEqual(ids(proposals))
  })
})

describe('later checks', () => {
  it('compares the two windows only when it worked out a p-value', () => {
    expect(laterCheckWindowsCompared(proposalAppliedForLostTime.time_later_check!)).toBe(true)
    expect(laterCheckWindowsCompared(proposalAppliedForFailure.later_check!)).toBe(false)
    expect(formatPValue(0.0004)).toBe('under 0.001')
    expect(formatPValue(0.01234)).toBe('0.012')
  })

  it('writes each window’s share of chats with the failure', () => {
    expect(failureShareText(proposalAppliedForFailure.later_check!.before)).toBe('6 of 40 chats (15%)')
    expect(failureShareText({ start: '', end: '', chats_in_window: 0, chats_with_failure: 0 })).toBe('no chats')
  })

  it('reads each middle sample in the unit the check names, and a unit it does not know as sent', () => {
    expect(timeLaterCheckMedianText(SampleUnitSeconds, 900)).toBe('15 min')
    expect(timeLaterCheckMedianText(SampleUnitShare, 0.18)).toBe('18%')
    expect(timeLaterCheckMedianText(SampleUnitShare, undefined)).toBe('no samples')
    expect(timeLaterCheckMedianText('bytes', 2_048)).toBe('2048 bytes')
    expect(timeLaterCheckMedianText('', 0.5)).toBe('0.5 (the server named no unit)')
  })
})

describe('the latest run', () => {
  it('lists its failure groups with their counts and the proposal each led to', () => {
    expect(failureGroupRows(sessionReviewFixtureRun.groups, vocabulary)).toEqual([
      {
        id: 'failure_group_000003',
        failureKind: expect.objectContaining({ label: 'claimed without checking', standing: 'in_vocabulary' }),
        chats: 4,
        findings: 6,
        proposalId: 'change_proposal_000007',
      },
      {
        id: 'failure_group_000004',
        failureKind: expect.objectContaining({ raw: KIND_NOT_IN_THE_VOCABULARY, standing: 'not_in_vocabulary' }),
        chats: 1,
        findings: 1,
        proposalId: '',
      },
    ])
  })

  it('lists its time waste groups by what each counts, with the bar a group passes to earn a proposal', () => {
    const [slow, contention] = timeWasteGroupRows(sessionReviewFixtureRun.time_waste_groups, vocabulary, harnessLabel)
    expect(slow).toMatchObject({ id: 'time_waste_group_000002', seconds: 9_000, sessions: 4, earnsProposal: true, proposalId: 'change_proposal_000009' })
    expect(slow.keyParts.map(part => [part.name, part.value])).toEqual([
      ['Repository', EXAMPLE_REPOSITORY_NAME],
      ['Command', 'go test ./server'],
      ['Step kind', 'test'],
    ])
    expect(slow.bar).toBe('A group earns a proposal when it cost 2 h or more across 3 or more sessions that each lost 10 min.')
    expect(contention).toMatchObject({ earnsProposal: false, proposalId: '' })
    expect(contention.bar).toBe('Counted only: a proposal is opened for one command of one repository, and this kind is not counted by command.')
    expect(contention.keyParts.map(part => [part.name, part.value])).toEqual([['Machine', 'build-box']])
  })

  it('states the times an investigated proposal stands on', () => {
    expect(measurementText({ seconds_now: 480, seconds_expected: 150, runs_measured: 2, method: 'Timed it.' })).toBe(
      '8 min now, over 2 runs; about 2 min 30 s after the change',
    )
    expect(measurementText({ seconds_now: 60, seconds_expected: 0, runs_measured: 1, method: 'Timed it.' })).toContain('over 1 run;')
    expect(evidenceRunsText({ runs: 7, median_step_seconds: 480, sessions: [], steps: [], silences: [] })).toBe('7 runs, the middle one 8 min long.')
    // A group recorded before runs were counted names none.
    expect(evidenceRunsText({ sessions: [], steps: [], silences: [] })).toBe('')
  })

  it('says who a proposal without a draft waits for, and that no change found is no fault', () => {
    expect(draftingText(proposalDrafting)).toBe('A model is drafting this proposal.')
    expect(draftingText({ ...proposalProposedForLostTime, state: ProposalDrafting, draft: undefined })).toContain('Waiting for an agent')
    expect(proposalFailureText({ code: FailureNoChangeFound, message: 'One test takes all the time.' })).toEqual({
      text: 'No change is worth proposing: One test takes all the time.',
      isFault: false,
    })
    expect(proposalFailureText({ code: 'not_investigated', message: 'nobody came' })).toEqual({ text: 'The draft failed: not_investigated: nobody came', isFault: true })
  })

  it('says what a key leaves out, and names a harness by its label', () => {
    expect(timeWasteKeyParts({ waste_kind: WasteMachineContention }, vocabulary, harnessLabel).map(part => part.value)).toEqual(['no known machine'])
    expect(timeWasteKeyParts({ waste_kind: WasteSlowStep, repository_id: 0, step_kind: StepOtherTool }, vocabulary, harnessLabel).map(part => part.value)).toEqual([
      'no repository',
      'other tool',
    ])
    const harnessKeyed = { ...vocabulary, waste_kinds: [{ ...vocabulary.waste_kinds[0], kind: 'silent_turn', key: WasteKeyHarness }] }
    expect(timeWasteKeyParts({ waste_kind: 'silent_turn', harness: 'claude_code' }, harnessKeyed, harnessLabel)).toEqual([
      { name: 'Harness', value: 'Claude Code', description: '', standing: null },
    ])
    expect(timeWasteKeyParts({ waste_kind: 'silent_turn' }, harnessKeyed, harnessLabel).map(part => part.value)).toEqual(['no harness'])
  })

  it('shows the run this page started until the list holds it or a newer one', () => {
    const started = { ...sessionReviewFixtureRun, id: 'session_review_run_000003', created_at: '2026-12-27T19:00:00Z' }
    expect(runToShow(null, started)).toBe(started)
    expect(runToShow(sessionReviewFixtureRun, started)).toBe(started)
    expect(runToShow(sessionReviewFixtureRun, null)).toBe(sessionReviewFixtureRun)
    const listedCopy = { ...started }
    expect(runToShow(listedCopy, started)).toBe(listedCopy)
  })
})

describe('the page registry', () => {
  it('routes the session review in Work, without listing it, at /session-review', () => {
    expect(BRIDGE_PAGES.filter(page => page.route === 'sessionReview')).toEqual([
      expect.objectContaining({ label: 'Session review', group: 'work', listed: false, component: BridgeSessionReview }),
    ])
    expect(DEFAULT_BRIDGE_ROUTES.sessionReview).toBe('/session-review')
  })
})

describe('the page', () => {
  /** Reads every poll the page draws, then renders it, as the New session
   *  menu's test does. Each call gets its own fetch, so its polls are its own. */
  async function renderPage(fetchFn: FetchFn, basePath: string): Promise<string> {
    await Promise.all([
      sessionReviewVocabularyPoll(fetchFn, basePath).refresh(),
      sessionReviewProposalsPoll(fetchFn, basePath).refresh(),
      sessionReviewLatestRunPoll(fetchFn, basePath).refresh(),
      sessionReviewTimeTablePoll(fetchFn, basePath, DefaultTimeTableDays).refresh(),
      harnessesPoll(fetchFn, basePath).refresh(),
    ])
    const config = { fetch: fetchFn, basePath, routes: DEFAULT_BRIDGE_ROUTES } as unknown as BridgeConfig
    return renderToStaticMarkup(
      createElement(MemoryRouter, null,
        createElement(BridgeContext.Provider, { value: config },
          createElement(ChatContext.Provider, { value: { resolve: null, references: null } as never }, createElement(BridgeSessionReview)))),
    )
  }

  const cardOf = (html: string, proposalId: string) => {
    const start = html.indexOf(`id="session-review-${proposalId}"`)
    if (start === -1) throw new Error(`no card for ${proposalId}`)
    return html.slice(start, html.indexOf('</article>', start))
  }

  it('draws the proposals, the latest run and the time table from the server’s answers', async () => {
    const html = await renderPage(sessionReviewFixtureFetch('/api/drawn'), '/api/drawn')

    // Every proposal and group by its whole id, the sections in the page's order.
    for (const proposal of proposals) expect(html).toContain(proposal.id)
    for (const groupId of ['failure_group_000003', 'failure_group_000004', 'time_waste_group_000002', 'time_waste_group_000003']) {
      expect(html).toContain(groupId)
    }
    expect(html).toContain(LATEST_RUN_ID)
    const sectionAt = (title: string) => html.indexOf(`>${title}<`)
    expect(sectionAt('Proposed · 2')).toBeGreaterThan(-1)
    expect(sectionAt('Proposed · 2')).toBeLessThan(sectionAt('Accepted · 1'))
    expect(sectionAt('Accepted · 1')).toBeLessThan(sectionAt('Applied · 2'))
    expect(sectionAt('Applied · 2')).toBeLessThan(sectionAt('Other states · 4'))

    // The controls the server allows each proposal, in its order, and no others.
    const proposed = cardOf(html, 'change_proposal_000007')
    expect(proposed).toContain('>Accept<')
    expect(proposed).toContain('>Dismiss<')
    expect(proposed).not.toContain('>Record applied<')
    const accepted = cardOf(html, proposalAccepted.id)
    expect(accepted.indexOf('>Dismiss<')).toBeGreaterThan(-1)
    expect(accepted.indexOf('>Dismiss<')).toBeLessThan(accepted.indexOf('>Record applied<'))
    expect(accepted).not.toContain('>Accept<')
    expect(accepted).toContain('Accepted by')
    const applied = cardOf(html, proposalAppliedForLostTime.id)
    expect(applied).not.toMatch(/>(Accept|Dismiss|Record applied)</)
    expect(applied).toContain('Later check: cut')
    expect(applied).toContain('18%')
    expect(cardOf(html, 'change_proposal_000008')).toContain('A model is drafting this proposal')

    // An acceptance kept after a dismissal, each with its own note.
    const dismissed = cardOf(html, proposalDismissed.id)
    expect(dismissed).toContain('Accepted by')
    expect(dismissed).toContain('Worth a try.')
    expect(dismissed.indexOf('Accepted by')).toBeLessThan(dismissed.indexOf('Dismissed by'))
    expect(dismissed).toContain('Reason: <span')
    expect(dismissed).toContain('The prompt already says this.')

    // A decision the page has no form for is named, not hidden.
    const unknown = cardOf(html, proposalInAStateThePageDoesNotKnow.id)
    expect(unknown).toContain('The server also allows')
    expect(unknown).toContain(DECISION_THE_PAGE_HAS_NO_FORM_FOR)
    expect(unknown).not.toMatch(/>(Accept|Dismiss|Record applied)</)

    // The run, its button saying a run may draft with a model.
    expect(html).toContain('Run a review (it may draft proposals with a model)')
    expect(html).toContain('led to <code')

    // The time table: unsorted time as a row of its own, a kind the vocabulary
    // does not list as sent, and a session that opens its chat.
    expect(html).toContain('7 whole UTC days, 2026-12-21 through 2026-12-27')
    expect(html).toContain('data-step-kind="unsorted"')
    expect(html).toContain(`data-step-kind="${KIND_NOT_IN_THE_VOCABULARY}"`)
    expect(html).toContain('not in the vocabulary')
    expect(html).toContain(`href="/?session=${SESSION_WITH_THE_LONGEST_STEP}"`)

    // Proposals is the part shown first; the other two are drawn, hidden.
    expect(html).toMatch(/aria-pressed="true"[^>]*>Proposals<span>2<\/span>/)
    expect(html.match(/hidden=""/g)).toHaveLength(2)
  })

  it('says session review is off, with the server’s message, in place of the page', async () => {
    const fetchFn: FetchFn = async url =>
      url.endsWith('/harnesses') ? json(200, []) : refusal(503, 'session_review_off', 'set session_review.turn_model_role to switch it on')
    const html = await renderPage(fetchFn, '/api/off')
    expect(html).toContain('Session review is off on this server. set session_review.turn_model_role to switch it on')
    expect(html).not.toContain('data-session-review-tabs')
    expect(html).not.toContain('Run a review')
  })

  it('says a server built before session review has no routes for it', async () => {
    const fetchFn: FetchFn = async url => (url.endsWith('/harnesses') ? json(200, []) : plain(404, '404 page not found\n'))
    const html = await renderPage(fetchFn, '/api/old')
    expect(html).toContain('This bridge server was built before session review, so it has no routes for it.')
    expect(html).not.toContain('data-session-review-tabs')
  })
})
