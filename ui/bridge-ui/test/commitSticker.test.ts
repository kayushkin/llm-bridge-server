import { describe, expect, it } from 'vitest'
import type { CommitAnswer, CommitChange } from '@kayushkin/work-graph-store-types'
import {
  TOUCHED_ENTRIES_SHOWN,
  commitLiveBadge,
  commitLiveText,
  commitPushBadge,
  commitSizeText,
  deployAgeText,
  liveDeployOf,
  touchedFolders,
} from '../src/commitSticker'

const sha = 'a1b2c3d4e5f60718293a4b5c6d7e8f9012345678'
const deployedSha = '5d24440f0e1d2c3b4a5968778695a4b3c2d1e0f9'
const now = 1_800_000_000
const day = 86_400

function change(files: string[], overrides: Partial<CommitChange> = {}): CommitChange {
  return {
    compared_with: 'f'.repeat(40),
    insertions: 0,
    deletions: 0,
    binary_file_count: 0,
    changed_files: files,
    changed_file_count: files.length,
    changed_files_truncated: false,
    ...overrides,
  }
}

function answer(overrides: Partial<CommitAnswer> = {}): CommitAnswer {
  return {
    repo: { id: 52, name: 'llm-bridge-server', path: '/x/llm-bridge-server' },
    commit: { sha, parents: [], committed_at: now - day, author_name: 'agent', subject: 'Issues: SLA policies', made_by: undefined, on_origin_branch: true },
    default_branch: 'main',
    on_origin_default_branch: true,
    change: change([]),
    ...overrides,
  }
}

describe('where origin has the commit', () => {
  it('names the default branch, another branch, or no branch', () => {
    expect(commitPushBadge(answer())).toEqual({ text: 'Pushed to main', tone: 'done' })
    expect(commitPushBadge(answer({ on_origin_default_branch: false }))).toEqual({ text: 'Pushed to another branch', tone: 'open' })
    const unpushed = answer({ on_origin_default_branch: false })
    unpushed.commit = { ...unpushed.commit, on_origin_branch: false }
    expect(commitPushBadge(unpushed)).toEqual({ text: 'Unpushed', tone: 'held' })
  })

  it('says only "Pushed" when an older server does not say which branch', () => {
    const older = answer()
    delete (older as Partial<CommitAnswer>).on_origin_default_branch
    expect(commitPushBadge(older)).toEqual({ text: 'Pushed', tone: 'done' })
  })
})

describe('the commit against the live deploy', () => {
  const behind = { deployment_id: 41, commit_sha: deployedSha, deployed_at: now - 2 * day, contains_commit: false, commits_behind: 5 }

  it('tells a missing field from a repo with no deploy', () => {
    expect(liveDeployOf(answer())).toBeUndefined()
    expect(liveDeployOf({ ...answer(), live_deploy: null } as unknown as CommitAnswer)).toBeNull()
    expect(liveDeployOf(answer({ live_deploy: behind }))).toEqual(behind)
  })

  it('says how far behind the live deploy is, as sheet 4 writes it', () => {
    expect(commitLiveBadge(behind)).toEqual({ text: 'Not live', tone: 'held' })
    expect(commitLiveText(sha, behind, now)).toBe('live is 5d24440, 2 days old, 5 commits behind')
    expect(commitLiveText(sha, { ...behind, commits_behind: 1 }, now)).toBe('live is 5d24440, 2 days old, 1 commit behind')
  })

  it('says live for the deployed commit and for one the deploy holds', () => {
    const holds = { ...behind, contains_commit: true, commits_behind: 0 }
    expect(commitLiveBadge(holds)).toEqual({ text: 'Live', tone: 'done' })
    expect(commitLiveText(sha, holds, now)).toBe('live is 5d24440, 2 days old, which has this commit')
    expect(commitLiveText(deployedSha, { ...holds, deployed_at: now - 60 }, now)).toBe('this commit is live, deployed today')
  })

  it('says nothing it could not measure', () => {
    const unmeasured = { deployment_id: 41, commit_sha: deployedSha, deployed_at: now, error: 'the clone has no such commit' }
    expect(commitLiveBadge(unmeasured)).toBeNull()
    expect(commitLiveText(sha, unmeasured, now)).toBeNull()
    expect(commitLiveBadge(undefined)).toBeNull()
    expect(commitLiveText(sha, undefined, now)).toBeNull()
    expect(commitLiveBadge(null)).toBeNull()
    expect(commitLiveText(sha, null, now)).toBe('no deploy on record')
  })

  it('counts a deploy’s age in whole days', () => {
    expect(deployAgeText(now - day + 1, now)).toBe('deployed today')
    expect(deployAgeText(now - day, now)).toBe('1 day old')
    expect(deployAgeText(now + 30, now)).toBe('deployed today')
  })
})

describe('the size row', () => {
  it('writes insertions, deletions and files as sheet 4 does', () => {
    expect(commitSizeText(change(new Array(27).fill('a'), { insertions: 6474, deletions: 26 }))).toBe('+6,474 −26 in 27 files')
    expect(commitSizeText(change(['a'], { insertions: 1 }))).toBe('+1 −0 in 1 file')
    expect(commitSizeText(change(['a', 'b.png'], { insertions: 3, binary_file_count: 1 }))).toBe('+3 −0 in 2 files (1 binary)')
  })

  it('counts every changed file, not only the ones listed', () => {
    expect(commitSizeText(change(['a'], { changed_file_count: 300, changed_files_truncated: true }))).toBe('+0 −0 in 300 files')
  })

  it('is left out when an older server sends no change', () => {
    expect(commitSizeText(undefined)).toBeNull()
  })
})

describe('the folders a commit touches', () => {
  it('names the shared folder and the folders under it, as sheet 4 does', () => {
    const touched = touchedFolders(change([
      'internal/tasktracking/issues/api/routes.go',
      'internal/tasktracking/issues/db/migrations/0042.sql',
      'internal/tasktracking/issues/api/routes_test.go',
      'internal/tasktracking/issues/slatiming/clock.go',
    ]))
    expect(touched).toEqual({ commonFolder: 'internal/tasktracking/issues/', entries: ['api/', 'db/', 'slatiming/'], moreEntries: 0, listedOf: null })
  })

  it('names files that sit in the shared folder itself', () => {
    expect(touchedFolders(change(['internal/server/a.go', 'internal/server/b.go']))?.entries).toEqual(['a.go', 'b.go'])
    expect(touchedFolders(change(['internal/server/a.go']))).toMatchObject({ commonFolder: 'internal/server/', entries: ['a.go'] })
  })

  it('has no shared folder when the paths start apart', () => {
    expect(touchedFolders(change(['README.md', 'ui/bridge-ui/src/x.ts', 'internal/y.go']))).toMatchObject({
      commonFolder: '',
      entries: ['README.md', 'ui/', 'internal/'],
    })
  })

  it('does not take a folder for shared when only its name starts the same', () => {
    expect(touchedFolders(change(['ui/chat-core/a.ts', 'ui/chat-core-extra/b.ts']))).toMatchObject({
      commonFolder: 'ui/',
      entries: ['chat-core/', 'chat-core-extra/'],
    })
  })

  it('names the first few entries and counts the rest', () => {
    const files = Array.from({ length: TOUCHED_ENTRIES_SHOWN + 3 }, (_, index) => `top/folder${index}/file.go`)
    const touched = touchedFolders(change(files))
    expect(touched?.entries).toHaveLength(TOUCHED_ENTRIES_SHOWN)
    expect(touched?.moreEntries).toBe(3)
  })

  it('says when it read only the listed part of a large commit', () => {
    expect(touchedFolders(change(['a/b.go'], { changed_file_count: 450, changed_files_truncated: true }))?.listedOf).toEqual({ listed: 1, changed: 450 })
  })

  it('is left out for a commit that changed no file, or an answer with no change', () => {
    expect(touchedFolders(change([]))).toBeNull()
    expect(touchedFolders(undefined)).toBeNull()
  })
})
