import { useMemo } from 'react'
import type { ProposalList, ReviewRunList, TimeTable, Vocabulary } from '@kayushkin/session-review-types'
import { useBridgeConfig } from './context'
import { SharedPoll, sharedPoll, useSharedPoll, type PollSnapshot } from './sharedPoll'
import {
  LATEST_RUN_REFRESH_MILLISECONDS,
  PROPOSALS_REFRESH_MILLISECONDS,
  TIME_TABLE_REFRESH_MILLISECONDS,
  VOCABULARY_REFRESH_MILLISECONDS,
  loadSessionReviewRead,
  sessionReviewLatestRunPath,
  sessionReviewProposalsPath,
  sessionReviewTimeTablePath,
  sessionReviewVocabularyPath,
  type SessionReviewRead,
} from './sessionReview'
import type { FetchFn } from './types'

// The Session review page's reads, each one shared poll per (fetch, URL), so
// a page that mounts twice still asks once. Each holds null until the first
// answer; a read that failed keeps its last answer and sets the error.
//
// Exported for the render test, which seeds them before it renders, as the
// New session menu's test seeds the instances.

export type SessionReviewPoll<T> = SharedPoll<SessionReviewRead<T> | null>

export function sessionReviewVocabularyPoll(fetchFn: FetchFn, basePath: string): SessionReviewPoll<Vocabulary> {
  return sharedPoll(fetchFn, `session-review-vocabulary ${basePath}`, () =>
    new SharedPoll<SessionReviewRead<Vocabulary> | null>(
      () => loadSessionReviewRead<Vocabulary>(fetchFn, sessionReviewVocabularyPath(basePath), 'Couldn’t read the vocabulary'),
      null,
      VOCABULARY_REFRESH_MILLISECONDS,
    ))
}

export function sessionReviewProposalsPoll(fetchFn: FetchFn, basePath: string): SessionReviewPoll<ProposalList> {
  return sharedPoll(fetchFn, `session-review-proposals ${basePath}`, () =>
    new SharedPoll<SessionReviewRead<ProposalList> | null>(
      () => loadSessionReviewRead<ProposalList>(fetchFn, sessionReviewProposalsPath(basePath), 'Couldn’t read the proposals'),
      null,
      PROPOSALS_REFRESH_MILLISECONDS,
    ))
}

export function sessionReviewLatestRunPoll(fetchFn: FetchFn, basePath: string): SessionReviewPoll<ReviewRunList> {
  return sharedPoll(fetchFn, `session-review-latest-run ${basePath}`, () =>
    new SharedPoll<SessionReviewRead<ReviewRunList> | null>(
      () => loadSessionReviewRead<ReviewRunList>(fetchFn, sessionReviewLatestRunPath(basePath), 'Couldn’t read the latest run'),
      null,
      LATEST_RUN_REFRESH_MILLISECONDS,
    ))
}

export function sessionReviewTimeTablePoll(fetchFn: FetchFn, basePath: string, windowDays: number): SessionReviewPoll<TimeTable> {
  return sharedPoll(fetchFn, `session-review-time-table ${basePath} ${windowDays}`, () =>
    new SharedPoll<SessionReviewRead<TimeTable> | null>(
      () => loadSessionReviewRead<TimeTable>(fetchFn, sessionReviewTimeTablePath(basePath, windowDays), 'Couldn’t read the time table'),
      null,
      TIME_TABLE_REFRESH_MILLISECONDS,
    ))
}

export interface SessionReviewReads {
  readonly vocabulary: PollSnapshot<SessionReviewRead<Vocabulary> | null>
  readonly proposals: PollSnapshot<SessionReviewRead<ProposalList> | null>
  readonly latestRun: PollSnapshot<SessionReviewRead<ReviewRunList> | null>
  readonly timeTable: PollSnapshot<SessionReviewRead<TimeTable> | null>
  readonly refreshProposals: () => Promise<void>
  readonly refreshLatestRun: () => Promise<void>
  readonly refreshAll: () => void
}

/** Every read the page draws, the time table for `windowDays`. */
export function useSessionReviewReads(windowDays: number): SessionReviewReads {
  const { fetch: fetchFn, basePath } = useBridgeConfig()
  const vocabularyPoll = useMemo(() => sessionReviewVocabularyPoll(fetchFn, basePath), [fetchFn, basePath])
  const proposalsPoll = useMemo(() => sessionReviewProposalsPoll(fetchFn, basePath), [fetchFn, basePath])
  const latestRunPoll = useMemo(() => sessionReviewLatestRunPoll(fetchFn, basePath), [fetchFn, basePath])
  const timeTablePoll = useMemo(() => sessionReviewTimeTablePoll(fetchFn, basePath, windowDays), [fetchFn, basePath, windowDays])
  const vocabulary = useSharedPoll(vocabularyPoll)
  const proposals = useSharedPoll(proposalsPoll)
  const latestRun = useSharedPoll(latestRunPoll)
  const timeTable = useSharedPoll(timeTablePoll)
  const refreshAll = useMemo(
    () => () => {
      void vocabularyPoll.refresh()
      void proposalsPoll.refresh()
      void latestRunPoll.refresh()
      void timeTablePoll.refresh()
    },
    [vocabularyPoll, proposalsPoll, latestRunPoll, timeTablePoll],
  )
  return {
    vocabulary,
    proposals,
    latestRun,
    timeTable,
    refreshProposals: proposalsPoll.refresh,
    refreshLatestRun: latestRunPoll.refresh,
    refreshAll,
  }
}
