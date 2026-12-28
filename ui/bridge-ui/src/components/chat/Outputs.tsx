import { useEffect, useMemo, useState, type CSSProperties } from 'react'
import { toolIdOf, useChatContext, useFullEntry, useTurns, type Entry, type SessionFile } from '@kayushkin/chat-core'
import type { Decision } from '@kayushkin/project-store-types'
import type { Repo } from '@kayushkin/repo-store-types'
import type { WorkGraphRefUpdatesAnswer } from '../../workGraph'
import { useBridgeConfig } from '../../context'
import { toToolEvent } from './toolEvents'
import { SessionComparison } from './SessionComparison'
import { SharedFileCard } from './SharedFiles'
import type { GalleryImage } from './ImageGallery'
import { tooltip } from '../../tooltip'

interface TestRun {
  command: string
  result: Entry
}

// A page can return the command and result separately. Live entries
// can carry both. Only label a command a test run when it has a result.
export function testRuns(entries: Record<string, Entry>): TestRun[] {
  const calls = new Map<string, string>()
  const results: TestRun[] = []
  const ordered = Object.values(entries).sort((a, b) => a.eventId - b.eventId)
  for (const entry of ordered) {
    if (entry.kind !== 'tool_call' && entry.kind !== 'tool_result') continue
    const id = toolIdOf(entry)
    const input = toToolEvent(entry).input
    const command = input?.command ?? input?.cmd
    if (typeof command === 'string' && id) calls.set(id, command)
    const line = typeof command === 'string' ? command : id && calls.get(id)
    if (!line || entry.toolResult === undefined) continue
    if (/(?:^|[\s;&|])(?:go test|(?:npm|pnpm|yarn|cargo|bun) (?:run )?test|vitest|jest|pytest|playwright test|node --test|unittest)\b/.test(line)) {
      results.push({ command: line, result: entry })
    }
  }
  return results.reverse()
}

function TestReport({ id, run, insert }: { id: string; run: TestRun; insert: (text: string) => void }) {
  const full = useFullEntry(id, run.result)
  const event = toToolEvent(full.entry)
  return <article>
    <details>
      <summary>Test command · {run.command.split('\n')[0]}</summary>
      <pre>{run.command}</pre>
      <pre>{event.output}</pre>
      {full.shortened && <button type="button" disabled={full.loading} onClick={full.loadFull}>Load full output</button>}
      {full.error && <p role="alert">{full.error}</p>}
    </details>
    <button className="bc-output-action" type="button" onClick={() => insert('Test run (event ' + run.result.eventId + ') · ' + run.command)}>Reference in reply</button>
  </article>
}

interface Commit {
  mention: string
  branch: string
  sha: string
  href?: string
}

const NO_IMAGES: readonly GalleryImage[] = []

const filters = ['All', 'Files', 'Code', 'Decisions'] as const

export function Outputs({ id, style, insert, running }: {
  id: string
  style: CSSProperties
  insert: (reference: string) => void
  running: boolean
}) {
  const { api } = useChatContext()
  const { projectsBasePath, gitActivityBasePath, reposBasePath, fetch: fetchBridge } = useBridgeConfig()
  const { entries, more, loadOlder, loading } = useTurns(id, 'turns')
  const tests = useMemo(() => testRuns(entries), [entries])
  const [filter, setFilter] = useState<typeof filters[number]>('All')
  const [files, setFiles] = useState<SessionFile[]>([])
  const [decisions, setDecisions] = useState<Decision[]>([])
  const [commits, setCommits] = useState<Commit[]>([])
  const [errors, setErrors] = useState<string[]>([])
  const [revision, refresh] = useState(0)
  const [reading, setReading] = useState(true)
  const [comparing, setComparing] = useState(false)

  useEffect(() => {
    let active = true
    setReading(true)
    setErrors([])
    async function get<T,>(path: string): Promise<T> {
      const response = await fetchBridge(path)
      if (!response.ok) throw new Error(response.status + ' ' + response.statusText)
      return response.json()
    }
    const query = '?session_id=' + encodeURIComponent(id)
    async function readCommits() {
      const updates = await get<WorkGraphRefUpdatesAnswer>(gitActivityBasePath + '/ref-updates' + query + '&limit=5000')
      const unique = new Map<string, Commit>()
      const repos = new Map<number, Repo>()
      for (const update of updates.ref_updates) {
        if (update.git_subcommand !== 'commit' || !update.ref.startsWith('refs/heads/')) continue
        const key = update.repo_store_id + '/' + update.new_sha
        if (unique.has(key)) continue
        const repoId = update.repo_store_id
        if (repoId && !repos.has(repoId)) repos.set(repoId, await get<Repo>(reposBasePath + '/repos/' + repoId))
        const repo = repos.get(repoId)
        unique.set(key, {
          mention: repo ? repo.name + '@' + update.new_sha.slice(0, 9) : update.new_sha,
          branch: update.ref.slice('refs/heads/'.length), sha: update.new_sha,
          href: repo?.github_url && repo.github_url + '/commit/' + update.new_sha,
        })
      }
      return [...unique.values()]
    }
    function report(label: string) {
      return (error: unknown) => {
        if (active) setErrors(previous => [...previous, label + ' · ' + String(error)])
      }
    }
    const reads = [
      api.sessionFiles(id).then(rows => { if (active) setFiles([...rows].reverse()) }).catch(report('Files')),
      readCommits().then(rows => { if (active) setCommits(rows) }).catch(report('Commits')),
      get<{ decisions: Decision[] }>(projectsBasePath + '/decisions' + query)
        .then(data => { if (active) setDecisions(data.decisions) }).catch(report('Decisions')),
    ]
    void Promise.all(reads).then(() => { if (active) setReading(false) })
    return () => { active = false }
  }, [id, api, projectsBasePath, gitActivityBasePath, reposBasePath, fetchBridge, running, revision])

  return (
    <div data-pane="outputs" style={style} className="bc-split-pane bc-outputs">
      <div className="bc-split-pane-header">
        <span className="bc-split-pane-title">Outputs</span>
        <span className="bc-spacer" />
        <button type="button" className="bc-output-action" disabled={reading} onClick={() => refresh(previous => previous + 1)}>
          {reading ? 'Loading…' : 'Refresh'}
        </button>
      </div>
      <div className="bc-output-filters" role="group" aria-label="Filter outputs">
        {filters.map(name => <button key={name} type="button" aria-pressed={filter === name} onClick={() => setFilter(name)}>{name}</button>)}
      </div>
      <div className="bc-output-list">
        {errors.map(error => <p role="alert" key={error}>{error}</p>)}
        {(filter === 'All' || filter === 'Files') && <>
          <h3>
            Files · {files.length}
            {files.length > 1 && (
              <button className="bc-output-action" type="button" onClick={() => setComparing(true)}
                {...tooltip('Put any two of them side by side')}>Compare</button>
            )}
          </h3>
          {files.map(file => <article key={file.file_id}>
            <SharedFileCard file={file}/>
            <button className="bc-output-action" type="button" onClick={() => insert(file.file_id)}>Reference in reply</button>
          </article>)}
        </>}
        {(filter === 'All' || filter === 'Code') && <>
          <h3>Commits · {commits.length}</h3>
          {commits.map(commit => <article key={commit.mention}>
            <details>
              <summary>{commit.mention}</summary>
              <small>{commit.branch}</small>
              <code>{commit.sha}</code>
              {commit.href && <p><a target="_blank" rel="noreferrer" href={commit.href}>Open on GitHub</a></p>}
            </details>
            <button className="bc-output-action" type="button" onClick={() => insert(commit.mention)}>Reference in reply</button>
          </article>)}
          <h3>Test runs · {tests.length}</h3>
          {tests.map(run => <TestReport key={run.result.id} id={id} run={run} insert={insert}/>)}
          {more && <button type="button" disabled={loading} onClick={() => void loadOlder()}>Load earlier turns for test runs</button>}
        </>}
        {(filter === 'All' || filter === 'Decisions') && <>
          <h3>Decisions · {decisions.length}</h3>
          {decisions.map(decision => <article key={decision.id}>
            <details><summary>{decision.question}</summary><p>{decision.answer}</p><small>{decision.state} · {decision.why}</small></details>
            <button className="bc-output-action" type="button" onClick={() => insert(decision.id)}>Reference in reply</button>
          </article>)}
        </>}
        {!reading && !errors.length && !files.length && !commits.length && !tests.length && !decisions.length &&
          <p>Files, commits, test runs and decisions from this chat will appear here.</p>}
      </div>
      {comparing && <SessionComparison sessionId={id} startKey={null} transcriptImages={NO_IMAGES}
        onDone={() => setComparing(false)} onAttached={() => setComparing(false)} />}
    </div>
  )
}
