// Made-up session review answers, shaped as llm-bridge-server's
// /session-review/ routes answer them, for the Session review page's tests.
// Every id, name and number here is invented. It holds:
//   - a vocabulary with a few kinds in each list, unsorted among the step kinds;
//   - proposals in every state the page draws differently, each with the
//     decisions the server allows it, one accepted and then dismissed, and one
//     in a state the page does not know allowing a decision the page has no
//     form for, newest first as the server lists them;
//   - the latest run, with a failure group and a time waste group that led to
//     proposals and one of each that did not, and the same run with its
//     evidence, as GET /session-review/runs/{id} answers it;
//   - a week's time table with unsorted time, a step kind and a reason the
//     vocabulary does not list, time in no repository and on no known machine.
// `sessionReviewFixtureFetch` answers the page's reads from them.

import type { ChangeProposal, ProposalList, ReviewRun, ReviewRunList, TimeTable, Vocabulary } from '@kayushkin/session-review-types'
import {
  DecisionAccept,
  DecisionDismiss,
  DecisionRecordApplied,
  FailureClaimedWithoutChecking,
  FailureMisreadRequest,
  FixPromptEdit,
  FixSkill,
  LaterCheckCut,
  LaterCheckTooEarly,
  ProfileExcludedHarnessSubagent,
  ProfileExcludedNoStatusEvents,
  ProposalAccepted,
  ProposalApplied,
  ProposalDismissed,
  ProposalDraftFailed,
  ProposalDrafting,
  ProposalProposed,
  SampleUnitShare,
  StepBuild,
  StepCompleted,
  StepFileTool,
  StepOtherTool,
  StepTest,
  StepTimeLimit,
  StepUnsorted,
  StepWaiting,
  WasteKeyMachine,
  WasteKeyCommand,
  WasteMachineContention,
  WasteSlowStep,
} from '@kayushkin/session-review-types'
import {
  sessionReviewLatestRunPath,
  sessionReviewProposalsPath,
  sessionReviewRunPath,
  sessionReviewTimeTablePath,
  sessionReviewVocabularyPath,
} from '../../src/sessionReview'
import type { FetchFn, HarnessInfo } from '../../src/types'

/** Values a newer server could send that the vocabulary below does not hold. */
export const KIND_NOT_IN_THE_VOCABULARY = 'kind_from_a_newer_server'
export const REASON_NOT_IN_THE_VOCABULARY = 'reason_from_a_newer_server'
export const STATE_THE_PAGE_DOES_NOT_KNOW = 'state_from_a_newer_server'
export const DECISION_THE_PAGE_HAS_NO_FORM_FOR = 'decision_from_a_newer_server'

export const SESSION_WITH_THE_LONGEST_STEP = 'br_1000000000000000001'
export const SESSION_IN_THE_BACKGROUND = 'br_1000000000000000002'
export const EXAMPLE_MACHINE_ID = 'm_01JEXAMPLEMACHINE000000000'
export const EXAMPLE_REPOSITORY_ID = 15
export const EXAMPLE_REPOSITORY_NAME = 'example-repo'
export const LATEST_RUN_ID = 'session_review_run_000002'

export const sessionReviewFixtureVocabulary: Vocabulary = {
  failure_kinds: [
    { kind: FailureClaimedWithoutChecking, description: 'Said a change worked without running anything that showed it.', proposable: true },
    { kind: FailureMisreadRequest, description: 'Did something other than what the person asked for.', proposable: true },
  ],
  fix_kinds: [
    { kind: FixPromptEdit, description: 'Change a section of a prompt.' },
    { kind: FixSkill, description: 'Write or change a skill.' },
  ],
  step_kinds: [
    { kind: StepWaiting, description: 'Waiting on purpose, for a time or a condition.', heavy: false },
    { kind: StepTest, description: 'Running tests.', heavy: true },
    { kind: StepBuild, description: 'Building or type-checking.', heavy: true },
    { kind: StepFileTool, description: 'Reading, writing or searching files with a file tool.', heavy: false },
    { kind: StepOtherTool, description: 'Any other tool that is not a shell command.', heavy: false },
    { kind: StepUnsorted, description: 'A shell command no rule sorts.', heavy: false },
  ],
  step_rules: [],
  edit_rules: [],
  time_limit_rules: [],
  waste_kinds: [
    {
      kind: WasteSlowStep,
      key: WasteKeyCommand,
      description: 'Time spent in one command of one repository.',
      proposable: true,
      minimum_hours: 2,
      minimum_sessions: 3,
      session_minimum_minutes: 10,
    },
    {
      kind: WasteMachineContention,
      key: WasteKeyMachine,
      description: 'Heavy steps of two or more sessions running at once on one machine.',
      proposable: false,
      minimum_hours: 2,
      minimum_sessions: 3,
      session_minimum_minutes: 10,
    },
  ],
  profile_exclusions: [
    { reason: ProfileExcludedHarnessSubagent, description: 'A harness subagent, whose time is its parent’s.' },
    { reason: ProfileExcludedNoStatusEvents, description: 'The session wrote no status events.' },
  ],
  proposal_decisions: [
    { decision: DecisionAccept, from_states: [ProposalProposed], made: 'accepted' },
    { decision: DecisionDismiss, from_states: [ProposalProposed, ProposalAccepted, ProposalDraftFailed], made: 'dismissed' },
    { decision: DecisionRecordApplied, from_states: [ProposalAccepted], made: 'recorded as applied' },
  ],
}

// ---- Proposals, newest first -------------------------------------------------

export const proposalProposedForLostTime: ChangeProposal = {
  id: 'change_proposal_000009',
  time_waste: {
    waste_kind: WasteSlowStep,
    repository_id: EXAMPLE_REPOSITORY_ID,
    repository_name: EXAMPLE_REPOSITORY_NAME,
    step_kind: StepTest,
    command_name: 'go test ./server',
    group_id: 'time_waste_group_000002',
  },
  state: ProposalProposed,
  allowed_decisions: [DecisionAccept, DecisionDismiss],
  draft: {
    fix_kind: FixSkill,
    title: 'Split the server tests in four',
    target: 'scripts/test-server.sh',
    body: 'Run the compiled test binary four times side by side, a quarter of the tests each.',
  },
  measurement: { seconds_now: 480, seconds_expected: 150, runs_measured: 2, method: 'Ran the four parts side by side.' },
  drafted_by: 'principal_000001',
  created_at: '2026-12-27T17:00:00Z',
  updated_at: '2026-12-27T17:01:30Z',
}

export const proposalDrafting: ChangeProposal = {
  id: 'change_proposal_000008',
  failure_kind: FailureMisreadRequest,
  failure_group_id: 'failure_group_000001',
  state: ProposalDrafting,
  allowed_decisions: [],
  operation_id: 'operation_000030',
  created_at: '2026-12-27T16:59:00Z',
  updated_at: '2026-12-27T16:59:00Z',
}

export const proposalProposedForFailure: ChangeProposal = {
  id: 'change_proposal_000007',
  failure_kind: FailureClaimedWithoutChecking,
  failure_group_id: 'failure_group_000003',
  state: ProposalProposed,
  allowed_decisions: [DecisionAccept, DecisionDismiss],
  draft: {
    fix_kind: FixPromptEdit,
    title: 'Check before saying it works',
    target: 'prompt_section_000042',
    body: 'Before saying a change works, run the check that shows it, and quote what it printed.',
  },
  created_at: '2026-12-27T16:58:00Z',
  updated_at: '2026-12-27T16:58:40Z',
}

export const proposalAccepted: ChangeProposal = {
  id: 'change_proposal_000006',
  failure_kind: FailureMisreadRequest,
  failure_group_id: 'failure_group_000002',
  state: ProposalAccepted,
  allowed_decisions: [DecisionDismiss, DecisionRecordApplied],
  draft: {
    fix_kind: FixPromptEdit,
    title: 'Restate the request before a large change',
    target: 'prompt_section_000017',
    body: 'Before a change that touches more than one file, say in one sentence what you understood the request to be.',
  },
  acceptance: { by: 'principal_000001', at: '2026-12-22T19:00:00Z', note: 'Worth trying for two weeks.' },
  created_at: '2026-12-20T17:00:00Z',
  updated_at: '2026-12-22T19:00:00Z',
}

export const proposalAppliedForLostTime: ChangeProposal = {
  id: 'change_proposal_000005',
  time_waste: {
    waste_kind: WasteMachineContention,
    machine_id: EXAMPLE_MACHINE_ID,
    machine_name: 'build-box',
    group_id: 'time_waste_group_000001',
  },
  state: ProposalApplied,
  allowed_decisions: [],
  draft: {
    fix_kind: FixPromptEdit,
    title: 'Start one heavy build at a time on a shared machine',
    target: 'prompt_section_000023',
    body: 'Before a build or a test run, look for one already running on the machine.',
  },
  acceptance: { by: 'principal_000001', at: '2026-12-02T19:00:00Z' },
  applied: { change_ref: 'prompt_section_000023', at: '2026-12-03T18:00:00Z', recorded_by: 'principal_000001' },
  time_later_check: {
    window_days: 14,
    measure: 'a session’s share of its time lost to heavy steps running at once',
    sample_unit: SampleUnitShare,
    before: { start: '2026-11-19T18:00:00Z', end: '2026-12-03T18:00:00Z', samples: 12, median: 0.18, lost_seconds: 14_400 },
    after: { start: '2026-12-03T18:00:00Z', end: '2026-12-17T18:00:00Z', samples: 10, median: 0.05, lost_seconds: 3_600 },
    p_value_cut: 0.004,
    p_value_worse: 0.996,
    verdict: LaterCheckCut,
    succeeded: true,
    explanation: 'The middle session lost a smaller share of its time after the change.',
  },
  created_at: '2026-12-01T17:00:00Z',
  updated_at: '2026-12-03T18:00:00Z',
}

export const proposalAppliedForFailure: ChangeProposal = {
  id: 'change_proposal_000004',
  failure_kind: FailureClaimedWithoutChecking,
  failure_group_id: 'failure_group_000000',
  state: ProposalApplied,
  allowed_decisions: [],
  draft: {
    fix_kind: FixSkill,
    title: 'Show the test output in the final reply',
    target: 'skill_000004',
    body: 'Quote the last lines of the test run in the final reply.',
  },
  acceptance: { by: 'principal_000001', at: '2026-12-21T19:00:00Z' },
  applied: { change_ref: 'skill_000004', at: '2026-12-22T18:00:00Z', recorded_by: 'principal_000001' },
  later_check: {
    window_days: 14,
    before: { start: '2026-12-08T18:00:00Z', end: '2026-12-22T18:00:00Z', chats_in_window: 40, chats_with_failure: 6 },
    after: { start: '2026-12-22T18:00:00Z', end: '2027-01-05T18:00:00Z', chats_in_window: 12, chats_with_failure: 1 },
    verdict: LaterCheckTooEarly,
    succeeded: false,
    explanation: 'Only 5 of the 14 days after the change have passed.',
  },
  created_at: '2026-12-21T17:00:00Z',
  updated_at: '2026-12-22T18:00:00Z',
}

export const proposalDismissed: ChangeProposal = {
  id: 'change_proposal_000003',
  failure_kind: FailureMisreadRequest,
  failure_group_id: 'failure_group_000000',
  state: ProposalDismissed,
  allowed_decisions: [],
  draft: {
    fix_kind: FixPromptEdit,
    title: 'Ask before every change',
    target: 'prompt_section_000017',
    body: 'Ask the person before any change.',
  },
  acceptance: { by: 'principal_000001', at: '2026-11-29T19:00:00Z', note: 'Worth a try.' },
  dismissal: { by: 'principal_000001', at: '2026-11-30T19:00:00Z', note: 'The prompt already says this.' },
  created_at: '2026-11-29T17:00:00Z',
  updated_at: '2026-11-30T19:00:00Z',
}

export const proposalDraftFailed: ChangeProposal = {
  id: 'change_proposal_000002',
  failure_kind: FailureClaimedWithoutChecking,
  failure_group_id: 'failure_group_000000',
  state: ProposalDraftFailed,
  allowed_decisions: [DecisionDismiss],
  operation_id: 'operation_000012',
  failure: { code: 'all_models_failed', message: 'every model of the role failed' },
  created_at: '2026-11-28T17:00:00Z',
  updated_at: '2026-11-28T17:02:00Z',
}

export const proposalInAStateThePageDoesNotKnow: ChangeProposal = {
  id: 'change_proposal_000001',
  failure_kind: FailureMisreadRequest,
  state: STATE_THE_PAGE_DOES_NOT_KNOW,
  allowed_decisions: [DECISION_THE_PAGE_HAS_NO_FORM_FOR],
  created_at: '2026-11-27T17:00:00Z',
  updated_at: '2026-11-27T17:00:00Z',
}

export const sessionReviewFixtureProposals: ProposalList = {
  proposals: [
    proposalProposedForLostTime,
    proposalDrafting,
    proposalProposedForFailure,
    proposalAccepted,
    proposalAppliedForLostTime,
    proposalAppliedForFailure,
    proposalDismissed,
    proposalDraftFailed,
    proposalInAStateThePageDoesNotKnow,
  ],
}

// ---- The latest run ----------------------------------------------------------

/** As GET /session-review/runs lists it: no evidence. */
export const sessionReviewFixtureRun: ReviewRun = {
  id: LATEST_RUN_ID,
  window_start: '2026-11-29T20:00:00Z',
  window_end: '2026-12-27T20:00:00Z',
  chats_in_window: 140,
  reviews_reviewed: 300,
  reviews_reviewing: 2,
  reviews_failed: 1,
  started_by: 'principal_000001',
  created_at: '2026-12-27T16:58:00Z',
  groups: [
    {
      id: 'failure_group_000003',
      review_run_id: LATEST_RUN_ID,
      failure_kind: FailureClaimedWithoutChecking,
      chat_count: 4,
      finding_count: 6,
      change_proposal_id: proposalProposedForFailure.id,
    },
    { id: 'failure_group_000004', review_run_id: LATEST_RUN_ID, failure_kind: KIND_NOT_IN_THE_VOCABULARY, chat_count: 1, finding_count: 1 },
  ],
  time_window_start: '2026-11-30T00:00:00Z',
  time_window_end: '2026-12-28T00:00:00Z',
  time_waste_groups: [
    {
      id: 'time_waste_group_000002',
      review_run_id: LATEST_RUN_ID,
      waste_kind: WasteSlowStep,
      repository_id: EXAMPLE_REPOSITORY_ID,
      repository_name: EXAMPLE_REPOSITORY_NAME,
      step_kind: StepTest,
      command_name: 'go test ./server',
      seconds: 9_000,
      session_count: 4,
      earns_proposal: true,
      change_proposal_id: proposalProposedForLostTime.id,
    },
    {
      id: 'time_waste_group_000003',
      review_run_id: LATEST_RUN_ID,
      waste_kind: WasteMachineContention,
      machine_id: EXAMPLE_MACHINE_ID,
      machine_name: 'build-box',
      seconds: 1_800,
      session_count: 2,
      earns_proposal: false,
    },
  ],
}

export const sessionReviewFixtureRuns: ReviewRunList = { runs: [sessionReviewFixtureRun] }

/** As GET /session-review/runs/{id} answers it: every group with its evidence. */
export const sessionReviewFixtureRunWithEvidence: ReviewRun = {
  ...sessionReviewFixtureRun,
  groups: sessionReviewFixtureRun.groups.map(group => ({
    ...group,
    members: [
      {
        turn_review_id: 'turn_review_000101',
        session_id: SESSION_WITH_THE_LONGEST_STEP,
        evidence_kind: 'person_follow_up',
        evidence_ref: '4512',
        failure_kind: group.failure_kind,
        reason: 'The person wrote that the tests had not been run.',
        turn_ended_at: '2026-12-26T18:30:00Z',
      },
    ],
  })),
  time_waste_groups: sessionReviewFixtureRun.time_waste_groups.map(group => ({
    ...group,
    evidence: {
      runs: 7,
      median_step_seconds: 480,
      sessions: [{ session_id: SESSION_WITH_THE_LONGEST_STEP, seconds: group.seconds }],
      steps: [
        {
          session_id: SESSION_WITH_THE_LONGEST_STEP,
          tool_id: 'toolu_0000000000000000000002',
          tool_name: 'Bash',
          kind: StepTest,
          label: 'go test ./...',
          started_at: '2026-12-26T18:00:00Z',
          seconds: 1_500,
          ended_as: StepTimeLimit,
        },
      ],
      silences: [],
    },
  })),
}

// ---- A week's time table -------------------------------------------------------

export const sessionReviewFixtureTimeTable: TimeTable = {
  window_start: '2026-12-21T00:00:00Z',
  window_end: '2026-12-28T00:00:00Z',
  coverage: {
    sessions_with_time: 12,
    sessions_left_out: [
      { reason: ProfileExcludedHarnessSubagent, sessions: 5 },
      { reason: REASON_NOT_IN_THE_VOCABULARY, sessions: 1 },
    ],
    tool_running_seconds: 20_000,
    foreground_step_seconds: 18_000,
    unsorted_seconds: 3_000,
  },
  states: [
    { state: 'tool_running', seconds: 20_000 },
    { state: 'model_generating', seconds: 9_000 },
    { state: 'awaiting_user', seconds: 3_000 },
  ],
  foreground: [
    { kind: StepTest, seconds: 7_000 },
    { kind: StepBuild, seconds: 5_000 },
    { kind: StepFileTool, seconds: 1_500 },
    { kind: StepOtherTool, seconds: 1_000 },
    { kind: StepUnsorted, seconds: 3_000 },
    { kind: KIND_NOT_IN_THE_VOCABULARY, seconds: 500 },
  ],
  background: [{ kind: StepTest, seconds: 2_400 }],
  repositories: [
    {
      repository_id: EXAMPLE_REPOSITORY_ID,
      repository_name: EXAMPLE_REPOSITORY_NAME,
      sessions: 6,
      foreground_seconds: 14_500,
      background_seconds: 2_400,
      foreground: [
        { kind: StepTest, seconds: 7_000 },
        { kind: StepBuild, seconds: 5_000 },
        { kind: StepFileTool, seconds: 1_500 },
        { kind: StepOtherTool, seconds: 900 },
        { kind: StepUnsorted, seconds: 100 },
      ],
      background: [{ kind: StepTest, seconds: 2_400 }],
      rerun_seconds: 1_200,
      cut_off_seconds: 600,
    },
    {
      repository_id: 0,
      sessions: 3,
      foreground_seconds: 3_500,
      background_seconds: 0,
      foreground: [
        { kind: StepOtherTool, seconds: 100 },
        { kind: StepUnsorted, seconds: 2_900 },
        { kind: KIND_NOT_IN_THE_VOCABULARY, seconds: 500 },
      ],
      background: [],
      rerun_seconds: 0,
      cut_off_seconds: 0,
    },
  ],
  machines: [
    {
      machine_id: EXAMPLE_MACHINE_ID,
      machine_name: 'build-box',
      sessions: 8,
      states: [{ state: 'tool_running', seconds: 15_000 }, { state: 'model_generating', seconds: 7_000 }],
      foreground: [{ kind: StepTest, seconds: 6_000 }, { kind: StepBuild, seconds: 5_000 }, { kind: StepUnsorted, seconds: 2_000 }],
      contention_seconds: 1_800,
    },
    {
      machine_id: '',
      sessions: 1,
      states: [{ state: 'tool_running', seconds: 600 }],
      foreground: [{ kind: StepUnsorted, seconds: 600 }],
      contention_seconds: 0,
    },
  ],
  longest_steps: [
    {
      session_id: SESSION_WITH_THE_LONGEST_STEP,
      tool_id: 'toolu_0000000000000000000002',
      tool_name: 'Bash',
      kind: StepTest,
      in_background: false,
      repository_id: EXAMPLE_REPOSITORY_ID,
      repository_name: EXAMPLE_REPOSITORY_NAME,
      machine_id: EXAMPLE_MACHINE_ID,
      machine_name: 'build-box',
      label: 'go test ./...',
      started_at: '2026-12-26T18:00:00.123456789Z',
      seconds: 1_500,
      ended_as: StepTimeLimit,
      repeats_tool_id: 'toolu_0000000000000000000001',
    },
    {
      session_id: SESSION_IN_THE_BACKGROUND,
      tool_id: 'toolu_0000000000000000000003',
      tool_name: 'Bash',
      kind: StepUnsorted,
      in_background: true,
      repository_id: 0,
      machine_id: '',
      label: '',
      started_at: '2026-12-25T10:00:00Z',
      seconds: 600,
      ended_as: StepCompleted,
    },
  ],
}

const fixtureHarnesses: HarnessInfo[] = [
  { name: 'claude_code', label: 'Claude Code', emoji: '', available: true, capabilities: [] } as unknown as HarnessInfo,
]

/** A fetch that answers every read the page makes under `basePath` from the
 *  fixture, with the time table for a 7-day window, and the router's
 *  plain-text 404 for anything else. */
export function sessionReviewFixtureFetch(basePath: string): FetchFn {
  const answers = new Map<string, unknown>([
    [sessionReviewVocabularyPath(basePath), sessionReviewFixtureVocabulary],
    [sessionReviewProposalsPath(basePath), sessionReviewFixtureProposals],
    [sessionReviewLatestRunPath(basePath), sessionReviewFixtureRuns],
    [sessionReviewTimeTablePath(basePath, 7), sessionReviewFixtureTimeTable],
    [sessionReviewRunPath(basePath, LATEST_RUN_ID), sessionReviewFixtureRunWithEvidence],
    [`${basePath}/harnesses`, fixtureHarnesses],
  ])
  return async (url: string) => {
    if (!answers.has(url)) return new Response('404 page not found\n', { status: 404, headers: { 'Content-Type': 'text/plain; charset=utf-8' } })
    return new Response(JSON.stringify(answers.get(url)), { status: 200, headers: { 'Content-Type': 'application/json' } })
  }
}
