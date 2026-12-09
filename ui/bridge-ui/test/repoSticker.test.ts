import { describe, expect, it } from 'vitest'
import type { BranchOverlapReport, Graph } from '@kayushkin/work-graph-store-types'
import { newestDefaultBranchCommits, unmergedBranchesText } from '../src/repoSticker'

const commit = (sha: string, parents: string[] = []): Graph['commits'][number] => ({
  sha,
  parents,
  committed_at: 0,
  author_name: 'test',
  subject: sha,
  on_origin_branch: true,
})

describe('newestDefaultBranchCommits', () => {
  it('follows first parents from the default branch rather than graph order', () => {
    const graph = {
      default_branch: 'main',
      branches: [
        { name: 'main', is_remote: false, head_sha: 'main-3' },
        { name: 'feature', is_remote: false, head_sha: 'feature-2' },
      ],
      commits: [commit('feature-2', ['feature-1']), commit('main-3', ['main-2']), commit('main-2', ['main-1']), commit('main-1')],
    } as Graph

    expect(newestDefaultBranchCommits(graph).map(({ sha }) => sha)).toEqual(['main-3', 'main-2', 'main-1'])
  })

  it('uses origin/default when the local default branch is absent', () => {
    const graph = {
      default_branch: 'main',
      branches: [{ name: 'origin/main', is_remote: true, head_sha: 'main-2' }],
      commits: [commit('main-2', ['main-1']), commit('main-1')],
    } as Graph

    expect(newestDefaultBranchCommits(graph).map(({ sha }) => sha)).toEqual(['main-2', 'main-1'])
  })
})

describe('unmergedBranchesText', () => {
  it('names a conflict with the default branch and a truncated answer', () => {
    const report = {
      default_branch: 'main',
      unmerged_branch_count: 3,
      branches: [
        { conflicts_with_default_branch: true },
        { conflicts_with_default_branch: false },
      ],
      truncated: true,
    } as BranchOverlapReport

    expect(unmergedBranchesText(report)).toBe('3 unmerged branches; 1 conflict with main; some are not shown')
  })

  it('calls an empty report unambiguous', () => {
    expect(unmergedBranchesText({ unmerged_branch_count: 0, branches: [], default_branch: 'main', truncated: false })).toBe('no unmerged branches')
  })
})
