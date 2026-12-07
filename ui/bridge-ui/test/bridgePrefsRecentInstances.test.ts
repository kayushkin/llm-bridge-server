import { describe, expect, it } from 'vitest'
import { MaximumRecentInstanceIDs } from '@kayushkin/llm-bridge-types'
import { mergePrefs, recentInstanceIdsAfterPick, reconcilePrefs } from '../src/bridgePrefsStore'

describe('the recent instances kept in the prefs record', () => {
  it('put the picked one first and keep the earlier ones behind it, once each', () => {
    expect(recentInstanceIdsAfterPick(['b', 'a'], 'b', 'c')).toEqual(['c', 'b', 'a'])
    expect(recentInstanceIdsAfterPick(['c', 'b', 'a'], 'c', 'a')).toEqual(['a', 'c', 'b'])
    expect(recentInstanceIdsAfterPick(['a'], 'a', 'a')).toEqual(['a'])
  })

  it('start from the last instance of a record written before the list was kept', () => {
    expect(recentInstanceIdsAfterPick(undefined, 'old', 'new')).toEqual(['new', 'old'])
    expect(recentInstanceIdsAfterPick([], undefined, 'new')).toEqual(['new'])
  })

  it('are cut to the number the server keeps', () => {
    const many = Array.from({ length: 20 }, (_, index) => `inst_${index}`)
    const after = recentInstanceIdsAfterPick(many, many[0], 'picked')
    expect(after).toHaveLength(MaximumRecentInstanceIDs)
    expect(after.slice(0, 2)).toEqual(['picked', 'inst_0'])
  })

  it('follow last_instance_id through a merge, and are never taken from the caller', () => {
    const first = mergePrefs({ last_instance_id: 'a' }, { last_instance_id: 'b' })
    expect(first.recent_instance_ids).toEqual(['b', 'a'])
    const second = mergePrefs(first, { last_harness: 'codex', recent_instance_ids: ['z'] })
    expect(second.recent_instance_ids).toEqual(['b', 'a'])
  })

  it('keep their identity across a refresh that changed nothing', () => {
    const before = { last_instance_id: 'b', recent_instance_ids: ['b', 'a'], last_harness: 'codex' }
    const after = reconcilePrefs(before, { last_instance_id: 'b', recent_instance_ids: ['b', 'a'], last_harness: 'claude_code' })
    expect(after.recent_instance_ids).toBe(before.recent_instance_ids)
  })
})

describe('where the New button starts a chat', () => {
  it('keeps first-message placement until an instance is picked, as the server does', () => {
    const chosen = mergePrefs({ last_instance_id: 'inst_a' }, { last_harness: 'codex', new_chat_placement: 'first_message' })
    expect(chosen.new_chat_placement).toBe('first_message')
    expect(chosen.last_instance_id).toBe('inst_a')

    const unrelated = mergePrefs(chosen, { last_session: { codex: 'br_1' } })
    expect(unrelated.new_chat_placement).toBe('first_message')

    const picked = mergePrefs(chosen, { last_instance_id: 'inst_b' })
    expect(picked.new_chat_placement).toBe('instance')
  })
})
