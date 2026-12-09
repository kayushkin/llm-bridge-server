// The pure rules for a repo's reference-chip sticker: which commits belong to
// its default branch, and the short account of unmerged branches the panel
// shows. The component that reads and draws them is RepoReferenceChip.tsx.

import type { BranchOverlapReport, Commit, Graph } from '@kayushkin/work-graph-store-types'

/** The panel shows the newest few commits without turning a chip into a log. */
export const REPO_STICKER_COMMITS_SHOWN = 3

/**
 * The newest commits on the default branch, following its first-parent line
 * from the branch head. A graph contains commits from every local and remote
 * branch, so its newest array alone is not a default-branch history.
 */
export function newestDefaultBranchCommits(graph: Pick<Graph, 'default_branch' | 'branches' | 'commits'>, limit = REPO_STICKER_COMMITS_SHOWN): Commit[] {
  const defaultBranch = graph.branches.find((branch) => !branch.is_remote && branch.name === graph.default_branch)
    ?? graph.branches.find((branch) => branch.is_remote && branch.name === `origin/${graph.default_branch}`)
  if (!defaultBranch || limit <= 0) return []

  const commitsBySHA = new Map(graph.commits.map((commit) => [commit.sha, commit]))
  const commits: Commit[] = []
  const visited = new Set<string>()
  let sha = defaultBranch.head_sha
  while (sha && commits.length < limit && !visited.has(sha)) {
    visited.add(sha)
    const commit = commitsBySHA.get(sha)
    if (!commit) break
    commits.push(commit)
    sha = commit.parents[0] ?? ''
  }
  return commits
}

/** A concise account of the unmerged branches, including conflicts with main. */
export function unmergedBranchesText(report: Pick<BranchOverlapReport, 'unmerged_branch_count' | 'branches' | 'default_branch' | 'truncated'>): string {
  const count = report.unmerged_branch_count
  if (count === 0) return 'no unmerged branches'
  const conflicts = report.branches.filter((branch) => branch.conflicts_with_default_branch).length
  const countText = `${count} unmerged ${count === 1 ? 'branch' : 'branches'}`
  const conflictText = conflicts === 0
    ? ''
    : `; ${conflicts} ${conflicts === 1 ? 'conflict' : 'conflicts'} with ${report.default_branch}`
  return `${countText}${conflictText}${report.truncated ? '; some are not shown' : ''}`
}
