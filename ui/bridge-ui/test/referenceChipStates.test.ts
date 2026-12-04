import { describe, expect, it } from 'vitest'
import type { ResolvedRefMatch } from '@kayushkin/chat-core'
import {
  NOT_LIVE_AFTER_SECONDS,
  commitChipState,
  commitDeployText,
  noteOrTodoChipState,
  recordIsDeleted,
  referenceChipState,
  sessionChipState,
} from '../src/referenceChipStates'

// A chip says one word about its record only when something is wrong. A
// record that is fine says nothing, so a word in a reply means "look here".

describe('a session chip', () => {
  it('says nothing while the session works, idles, is paused or is finished', () => {
    for (const state of ['starting', 'model_generating', 'tool_running', 'idle', 'paused', 'completed', 'aborted', 'disconnected', 'rate_limited']) {
      expect(sessionChipState({ state, hasOpenQuestion: false, awaitingOperator: false })).toBeNull()
    }
  })

  it('says failed when its last activity ended in error', () => {
    expect(sessionChipState({ state: 'error', hasOpenQuestion: false, awaitingOperator: false })).toEqual({ word: 'failed', tone: 'error' })
  })

  it('says waiting on you for an open question or a state that waits on the reader, ahead of failed', () => {
    const waiting = { word: 'waiting on you', tone: 'needs-you' }
    expect(sessionChipState({ state: 'idle', hasOpenQuestion: true, awaitingOperator: false })).toEqual(waiting)
    expect(sessionChipState({ state: 'awaiting_user', hasOpenQuestion: false, awaitingOperator: true })).toEqual(waiting)
    expect(sessionChipState({ state: 'error', hasOpenQuestion: true, awaitingOperator: false })).toEqual(waiting)
  })
})

describe('a note or todo chip', () => {
  const now = Date.parse('2026-03-10T12:00:00Z')

  it('says overdue for an open todo past its due time', () => {
    expect(noteOrTodoChipState({ type: 'todo', status: 'open', due_at: '2026-03-09T12:00:00Z' }, now)).toEqual({ word: 'overdue', tone: 'warning' })
  })

  it('says nothing for a todo due later, one with no due time, or one whose due time does not parse', () => {
    expect(noteOrTodoChipState({ status: 'open', due_at: '2026-03-11T12:00:00Z' }, now)).toBeNull()
    expect(noteOrTodoChipState({ status: 'open', due_at: null }, now)).toBeNull()
    expect(noteOrTodoChipState({ status: 'open' }, now)).toBeNull()
    expect(noteOrTodoChipState({ status: 'open', due_at: 'soon' }, now)).toBeNull()
  })

  it('says nothing for a late todo that is done, archived or held', () => {
    const late = '2026-03-01T00:00:00Z'
    expect(noteOrTodoChipState({ status: 'done', due_at: late }, now)).toBeNull()
    expect(noteOrTodoChipState({ status: 'archived', due_at: late }, now)).toBeNull()
    expect(noteOrTodoChipState({ status: 'open', due_at: late, held_at: '2026-03-02T00:00:00Z' }, now)).toBeNull()
  })

  it('says deleted ahead of anything else', () => {
    expect(noteOrTodoChipState({ status: 'open', due_at: '2026-03-01T00:00:00Z', deleted_at: '2026-03-05T00:00:00Z' }, now)).toEqual({ word: 'deleted', tone: 'error' })
  })
})

describe('a commit chip', () => {
  const sha = 'a1b2c3d4e5f60718293a4b5c6d7e8f9012345678'
  const olderDeploy = { commit_sha: 'ffff000011112222333344445555666677778888', created_at: 1_000 }
  const committedAfterDeploy = { sha, committed_at: 2_000, on_origin_branch: true }

  it('says unpushed when no branch on origin has it, whatever the deploy', () => {
    const unpushed = { ...committedAfterDeploy, on_origin_branch: false }
    expect(commitChipState(unpushed, olderDeploy, 9_999_999)).toEqual({ word: 'unpushed', tone: 'warning' })
    expect(commitChipState(unpushed, undefined, 9_999_999)).toEqual({ word: 'unpushed', tone: 'warning' })
  })

  it('says not live once an hour has passed since a commit the newest deploy does not hold', () => {
    const justUnderAnHour = committedAfterDeploy.committed_at + NOT_LIVE_AFTER_SECONDS - 1
    expect(commitChipState(committedAfterDeploy, olderDeploy, justUnderAnHour)).toBeNull()
    expect(commitChipState(committedAfterDeploy, olderDeploy, justUnderAnHour + 1)).toEqual({ word: 'not live', tone: 'warning' })
  })

  it('says nothing for the deployed commit, by whole sha or by the ledger’s short one', () => {
    expect(commitChipState(committedAfterDeploy, { commit_sha: sha, created_at: 1_000 }, 9_999_999)).toBeNull()
    expect(commitChipState(committedAfterDeploy, { commit_sha: sha.slice(0, 7), created_at: 1_000 }, 9_999_999)).toBeNull()
  })

  it('says nothing for a commit made before the newest deploy', () => {
    expect(commitChipState({ sha, committed_at: 500, on_origin_branch: true }, olderDeploy, 9_999_999)).toBeNull()
  })

  it('says nothing for a repo that was never deployed, or while the ledger is unread', () => {
    expect(commitChipState(committedAfterDeploy, null, 9_999_999)).toBeNull()
    expect(commitChipState(committedAfterDeploy, undefined, 9_999_999)).toBeNull()
  })

  it('words the panel’s deploy row, and leaves it out while the ledger is unread', () => {
    expect(commitDeployText(committedAfterDeploy, undefined)).toBeNull()
    expect(commitDeployText(committedAfterDeploy, null)).toBe('this repo has no deploy on record')
    expect(commitDeployText(committedAfterDeploy, { commit_sha: sha, created_at: 3_000 })).toBe('this commit is what is deployed')
    expect(commitDeployText({ sha, committed_at: 500 }, olderDeploy)).toBe('committed before the newest deploy (ffff000)')
    expect(commitDeployText(committedAfterDeploy, olderDeploy)).toBe('not in the newest deploy (ffff000)')
  })
})

describe('a record drawn by the generic chip', () => {
  const now = Date.parse('2026-03-10T12:00:00Z')
  const nowSeconds = now / 1000
  const match = (type: string, data: unknown): ResolvedRefMatch => ({ type, service: 'a-store', data })

  it('is deleted when its store stamped it so, in unix seconds or as a time', () => {
    expect(recordIsDeleted({ deleted_at: 0 })).toBe(false)
    expect(recordIsDeleted({ deleted_at: '' })).toBe(false)
    expect(recordIsDeleted({ deleted_at: null })).toBe(false)
    expect(recordIsDeleted({})).toBe(false)
    expect(recordIsDeleted(undefined)).toBe(false)
    expect(recordIsDeleted({ deleted_at: 1_700_000_000 })).toBe(true)
    expect(recordIsDeleted({ deleted_at: '2026-03-01T00:00:00Z' })).toBe(true)
    expect(referenceChipState(match('quote', { deleted_at: 1_700_000_000 }), now)).toEqual({ word: 'deleted', tone: 'error' })
  })

  it('says overdue for a prediction still open past its due time, and nothing once it is resolved', () => {
    expect(referenceChipState(match('prediction', { status: 'open', due_at: nowSeconds - 60 }), now)).toEqual({ word: 'overdue', tone: 'warning' })
    expect(referenceChipState(match('prediction', { status: 'open', due_at: nowSeconds + 60 }), now)).toBeNull()
    expect(referenceChipState(match('prediction', { status: 'open', due_at: 0 }), now)).toBeNull()
    expect(referenceChipState(match('prediction', { status: 'resolved', due_at: nowSeconds - 60 }), now)).toBeNull()
  })

  it('says failed for a scheduler job whose last run ended in error or timeout', () => {
    for (const status of ['error', 'timeout']) {
      expect(referenceChipState(match('scheduler_job', { enabled: true, last_run: { status } }), now)).toEqual({ word: 'failed', tone: 'error' })
    }
  })

  it('says nothing for a job that ran well, is running, was cut short by a restart, never ran or is switched off', () => {
    for (const status of ['success', 'running', 'interrupted']) {
      expect(referenceChipState(match('scheduler_job', { enabled: true, last_run: { status } }), now)).toBeNull()
    }
    expect(referenceChipState(match('scheduler_job', { enabled: true, last_run: null }), now)).toBeNull()
    expect(referenceChipState(match('scheduler_job', { enabled: false, last_run: { status: 'error' } }), now)).toBeNull()
  })

  it('says nothing for a type with no rule, and for a record too large to carry', () => {
    expect(referenceChipState(match('person', { name: 'Avery' }), now)).toBeNull()
    expect(referenceChipState({ type: 'note', service: 'notes', data_too_large_bytes: 2_000_000 }, now)).toBeNull()
  })
})
