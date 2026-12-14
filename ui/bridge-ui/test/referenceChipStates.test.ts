import { describe, expect, it } from 'vitest'
import type { ResolvedRefMatch } from '@kayushkin/chat-core'
import {
  NOT_LIVE_AFTER_SECONDS,
  commitChipState,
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
  const committedAt = 2_000
  const notInTheDeploy = { contains_commit: false }
  const onMain = {
    commit: { committed_at: committedAt, on_origin_branch: true },
    on_origin_default_branch: true,
    live_deploy: notInTheDeploy,
  }

  it('says unpushed when no branch on origin has it, whatever the deploy', () => {
    const unpushed = { ...onMain, commit: { ...onMain.commit, on_origin_branch: false }, on_origin_default_branch: false }
    expect(commitChipState(unpushed, 9_999_999)).toEqual({ word: 'unpushed', tone: 'warning' })
    expect(commitChipState({ commit: unpushed.commit }, 9_999_999)).toEqual({ word: 'unpushed', tone: 'warning' })
  })

  it('says not live once an hour has passed since a commit on the default branch the newest deploy does not hold', () => {
    const justUnderAnHour = committedAt + NOT_LIVE_AFTER_SECONDS - 1
    expect(commitChipState(onMain, justUnderAnHour)).toBeNull()
    expect(commitChipState(onMain, justUnderAnHour + 1)).toEqual({ word: 'not live', tone: 'warning' })
  })

  it('says nothing for a commit the newest deploy holds, however long ago it was committed', () => {
    expect(commitChipState({ ...onMain, live_deploy: { contains_commit: true } }, 9_999_999)).toBeNull()
  })

  it('says nothing for a commit pushed only to another branch, which is not meant to be live yet', () => {
    expect(commitChipState({ ...onMain, on_origin_default_branch: false }, 9_999_999)).toBeNull()
  })

  it('says nothing for a repo never deployed, a comparison git could not make, or a server that sends none', () => {
    expect(commitChipState({ ...onMain, live_deploy: null }, 9_999_999)).toBeNull()
    expect(commitChipState({ ...onMain, live_deploy: { contains_commit: null } }, 9_999_999)).toBeNull()
    expect(commitChipState({ ...onMain, live_deploy: {} }, 9_999_999)).toBeNull()
    expect(commitChipState({ commit: onMain.commit }, 9_999_999)).toBeNull()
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
