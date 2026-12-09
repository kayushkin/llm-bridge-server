// A repo's reference-chip sticker (sheet 4): its newest deploy, unmerged
// branches, default-branch commits and the projects that own it. The repo
// record comes from reference-store; the other facts are read only once the
// sticker is pinned.

import type { JSX } from 'react'
import type { Repo as RepoStoreRepo } from '@kayushkin/repo-store-types'
import type { Link } from '@kayushkin/project-store-types'
import type { BranchOverlapReport, Graph } from '@kayushkin/work-graph-store-types'
import { useBridgeConfig } from '../../context'
import { commitMention, type LinkListAnswer } from '../../projects'
import { newestDefaultBranchCommits, unmergedBranchesText } from '../../repoSticker'
import { useLatestDeployOfRepo } from '../../useLatestDeployments'
import { useStickerRead } from '../../useStickerRead'
import { WORK_GRAPH_COMMIT_PAGE, workGraphBranchOverlapsPath, workGraphRepoGraphPath, type WorkGraph } from '../../workGraph'
import { RefChip, RefRow, timeAgo } from './RefChip'
import { ReferenceChip } from './ReferenceChip'
import { ReferenceChipIcon } from './ReferenceChipIcons'
import { useRefChipServer } from './refChipServer'

/** A `repo:<name>` mention and the live facts that belong in its sheet-4 sticker. */
export function RepoReferenceChip({
  refId,
  repo,
  className,
}: {
  refId: string
  repo: RepoStoreRepo
  className?: string
}): JSX.Element {
  const { routes } = useBridgeConfig()
  const server = useRefChipServer()
  const workGraphHref = routes.chat ? `${routes.chat}?view=work-graph&repo=${encodeURIComponent(String(repo.id))}` : ''
  return (
    <ReferenceChip
      refId={refId}
      kind="repo"
      typeName="Repo"
      glyph={<ReferenceChipIcon name="repo" />}
      label={repo.name}
      open={workGraphHref ? { href: workGraphHref, label: 'Work graph' } : null}
      className={className}
      peek={{ status: repo.path || undefined, content: repo.description || undefined }}
    >
      <RepoSticker repo={repo} readsThisServer={!server} />
    </ReferenceChip>
  )
}

function RepoSticker({ repo, readsThisServer }: { repo: RepoStoreRepo; readsThisServer: boolean }): JSX.Element {
  const { projectsBasePath, reposBasePath, gitActivityBasePath } = useBridgeConfig()
  const latestDeploy = useLatestDeployOfRepo(repo.id, readsThisServer)
  const branchesPath = readsThisServer && gitActivityBasePath ? workGraphBranchOverlapsPath(gitActivityBasePath, repo.id) : ''
  // The graph spans every branch. Its normal 300-commit page gives the
  // default branch room even when recent feature work is busy.
  const graphPath = readsThisServer && gitActivityBasePath ? workGraphRepoGraphPath(gitActivityBasePath, repo.id, WORK_GRAPH_COMMIT_PAGE) : ''
  const projectsPath = readsThisServer && projectsBasePath
    ? `${projectsBasePath}/links?entity_type=repo&entity_ref=${encodeURIComponent(String(repo.id))}`
    : ''
  const branches = useStickerRead<BranchOverlapReport>(branchesPath)
  const graph = useStickerRead<WorkGraph>(graphPath)
  const projects = useStickerRead<LinkListAnswer>(projectsPath)
  const commits = graph.answer ? newestDefaultBranchCommits(graph.answer) : []

  return (
    <div className="ref-chip-sticker ref-chip-sticker-repo">
      <div className="ref-chip-sticker-name">{repo.name}</div>
      {repo.description && <div className="ref-chip-sticker-prose ref-chip-sticker-body">{repo.description}</div>}
      {repo.path && <RefRow label="Path" value={repo.path} />}
      {repo.git_remote && <RefRow label="Remote" value={repo.git_remote} />}
      {readsThisServer && reposBasePath && <LiveDeployment repo={repo} read={latestDeploy} />}
      {readsThisServer && latestDeploy.error && <div className="ref-chip-panel-error">Couldn’t read the deploy ledger: {latestDeploy.error}</div>}
      {branchesPath && <Branches read={branches} />}
      {graphPath && <DefaultBranchCommits repo={repo} graph={graph} commits={commits} />}
      {projectsPath && <Projects read={projects} />}
      {repo.github_url && (
        <div className="ref-chip-panel-actions">
          <a className="ref-chip-panel-btn" href={repo.github_url} target="_blank" rel="noreferrer">
            GitHub ↗
          </a>
        </div>
      )}
    </div>
  )
}

function LiveDeployment({
  repo,
  read,
}: {
  repo: RepoStoreRepo
  read: ReturnType<typeof useLatestDeployOfRepo>
}): JSX.Element {
  if (read.deploy === undefined) {
    return <RefRow label="Live" value="reading deploy ledger…" />
  }
  if (read.deploy === null) {
    return <RefRow label="Live" value="no deploy on record" />
  }
  const deploy = read.deploy
  return (
    <div className="ref-chip-panel-row">
      <span className="ref-chip-panel-label">Live</span>
      <span className="ref-chip-panel-value ref-chip-sticker-chips">
        <RefChip kind="registered" refId={commitMention(repo.name, deploy.commit_sha)} />
        <span title={new Date(deploy.created_at * 1000).toLocaleString()}>{timeAgo(new Date(deploy.created_at * 1000).toISOString())}</span>
        {deploy.deployed_by && <span>by {deploy.deployed_by}</span>}
      </span>
    </div>
  )
}

function Branches({ read }: { read: ReturnType<typeof useStickerRead<BranchOverlapReport>> }): JSX.Element | null {
  if (read.error) return <div className="ref-chip-panel-error">Couldn’t read unmerged branches: {read.error}</div>
  if (!read.answer) return <RefRow label="Branches" value="reading…" />
  return (
    <>
      <RefRow label="Branches" value={unmergedBranchesText(read.answer)} />
      {read.answer.branches.map((branch) => (
        <RefRow
          key={branch.ref}
          label="Branch"
          value={branch.name}
          badge={branch.conflicts_with_default_branch ? `conflicts with ${read.answer?.default_branch}` : undefined}
        />
      ))}
    </>
  )
}

function DefaultBranchCommits({
  repo,
  graph,
  commits,
}: {
  repo: RepoStoreRepo
  graph: ReturnType<typeof useStickerRead<Graph>>
  commits: readonly Graph['commits'][number][]
}): JSX.Element | null {
  if (graph.error) return <div className="ref-chip-panel-error">Couldn’t read default-branch commits: {graph.error}</div>
  if (!graph.answer) return <RefRow label="Newest commits" value="reading…" />
  if (commits.length === 0) return <RefRow label="Newest commits" value={`none found on ${graph.answer.default_branch || 'the default branch'}`} />
  return (
    <div className="ref-chip-panel-row">
      <span className="ref-chip-panel-label">Newest on {graph.answer.default_branch}</span>
      <span className="ref-chip-panel-value ref-chip-sticker-chips">
        {commits.map((commit) => (
          <RefChip key={commit.sha} kind="registered" refId={commitMention(repo.name, commit.sha)} />
        ))}
      </span>
    </div>
  )
}

function Projects({ read }: { read: ReturnType<typeof useStickerRead<LinkListAnswer>> }): JSX.Element | null {
  if (read.error) return <div className="ref-chip-panel-error">Couldn’t read owning projects: {read.error}</div>
  if (!read.answer) return <RefRow label="Projects" value="reading…" />
  const projects = read.answer.links.filter((link): link is Link => Boolean(link.project_id))
  if (projects.length === 0) return <RefRow label="Projects" value="none" />
  return (
    <div className="ref-chip-panel-row">
      <span className="ref-chip-panel-label">Projects</span>
      <span className="ref-chip-panel-value ref-chip-sticker-chips">
        {projects.map((project) => <RefChip key={project.project_id} kind="registered" refId={project.project_id} />)}
      </span>
    </div>
  )
}
