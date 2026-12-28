import { useEffect, useId, useState, type JSX } from 'react'
import type { DeepSearch, FilterState, SearchHit, SearchReach } from '@kayushkin/chat-core'
import { listRepos } from '../../bundleStoreClient'
import { useBridgeConfig } from '../../context'
import type { ProjectTreeRow } from '../../projects'
import { tooltip } from '../../tooltip'
import styles from './Chat.module.css'

// The parts of the sidebar's search: the filters only the server can answer, the
// line under a result, and what the search did and did not look through.

/** The filters pop-up's project, repo and date fields. Setting any of them turns
 *  the list into results, with words in the search box or without. */
export function SearchFilterFields({ filter, set, projectTreeRows }: {
  filter: FilterState
  set: (patch: Partial<FilterState>) => void
  projectTreeRows: readonly ProjectTreeRow[]
}): JSX.Element {
  const repositoryNames = useRepositoryNames()
  const listId = useId()
  return (
    <div className={styles.searchFields}>
      {projectTreeRows.length > 0 && (
        <label className={styles.searchField}>
          <span className="bc-class-filter-label">project</span>
          <select value={filter.project} onChange={(e) => set({ project: e.target.value })}>
            <option value="">any</option>
            {projectTreeRows.map(({ project, depth }) => (
              <option key={project.id} value={project.id}>
                {'  '.repeat(depth)}
                {project.name}
              </option>
            ))}
          </select>
        </label>
      )}
      {repositoryNames.length > 0 && (
        <label className={styles.searchField} {...tooltip('Chats whose agent moved a branch of this repository')}>
          <span className="bc-class-filter-label">repo changed</span>
          {/* A field to type in, since there are dozens; it takes effect once it holds a
              name the list knows, so half a name asks the server for nothing. */}
          <input
            key={filter.repository}
            type="search"
            list={listId}
            defaultValue={filter.repository}
            placeholder="any"
            onChange={(e) => {
              if (e.target.value === '' || repositoryNames.includes(e.target.value)) set({ repository: e.target.value })
            }}
          />
          <datalist id={listId}>
            {repositoryNames.map((name) => <option key={name} value={name} />)}
          </datalist>
        </label>
      )}
      <div className={styles.searchField} {...tooltip('Chats a person wrote in, or started, between these days')}>
        <span className="bc-class-filter-label">written in</span>
        <input type="date" aria-label="From this day" value={filter.since} max={filter.until || undefined} onChange={(e) => set({ since: e.target.value })} />
        <span>–</span>
        <input type="date" aria-label="Up to this day" value={filter.until} min={filter.since || undefined} onChange={(e) => set({ until: e.target.value })} />
      </div>
    </div>
  )
}

/** The names of the repositories repo-store holds, read once each time the pop-up
 *  opens; empty on a host that serves none, which draws no field. */
function useRepositoryNames(): string[] {
  const { fetch: fetchFn, reposBasePath } = useBridgeConfig()
  const [names, setNames] = useState<string[]>([])
  useEffect(() => {
    if (!reposBasePath) return
    let canceled = false
    void listRepos(fetchFn, reposBasePath).then((answer) => {
      if (!canceled && answer.ok) setNames((answer.value ?? []).map((repo) => repo.name).sort((a, b) => a.localeCompare(b)))
    })
    return () => { canceled = true }
  }, [fetchFn, reposBasePath])
  return names
}

/** Whether a result has a line to draw under its row. */
export function searchHitHasLine(hit: SearchHit, projectName: string | undefined): boolean {
  return Boolean(hit.excerpt || projectName)
}

/** Under a result's row: the project it is filed under and the message of the
 *  person's that matched. A row carries only a title, and the title is often not
 *  what someone remembers. */
export function SearchHitLine({ hit, projectName }: { hit: SearchHit; projectName: string | undefined }): JSX.Element | null {
  if (!searchHitHasLine(hit, projectName)) return null
  return (
    <div className="bc-session-search-hit">
      <div className={styles.searchHitLine} {...(hit.excerpt ? tooltip(hit.excerpt.text) : {})}>
        {projectName && <span className={styles.searchHitProject}>{projectName}</span>}
        {hit.excerpt && (
          <>
            <span className={styles.searchHitDate}>
              {new Date(hit.excerpt.sentAt).toLocaleDateString(undefined, { month: 'short', day: 'numeric' })}
            </span>
            {hit.excerpt.text}
          </>
        )}
      </div>
    </div>
  )
}

/** What the search missed or could still look through, above the results. */
export function SearchNotes({ filter, searching, searchError, reach, deepSearch, searchTranscripts, thisServerName }: {
  filter: FilterState
  searching: boolean
  searchError: string | null
  reach: SearchReach | null
  deepSearch: DeepSearch | null
  searchTranscripts: () => void
  /** Named when the list also shows other servers, whose hits are not counted. */
  thisServerName: string | null
}): JSX.Element {
  const on = thisServerName ? ` on ${thisServerName}` : ''
  return (
    <>
      {searchError && (
        <div className={styles.searchReach} role="status">
          Search failed ({searchError}), so only names on this page's list are matched.
        </div>
      )}
      {reach && reach.hiddenHitCount > 0 && (
        <div className={styles.searchReach} role="status">
          {reach.shownHitCount} of {reach.truncated ? 'at least ' : ''}
          {reach.hitCount} matches shown{on}. The filters leave the rest out, or their session is gone.
        </div>
      )}
      {filter.search.trim() !== '' && !searching && (
        <div className={styles.searchReach} role="status">
          {deepSearch === null || deepSearch.state === 'failed' ? (
            <>
              {deepSearch?.error ? `Reading the transcripts failed (${deepSearch.error}). ` : 'Names, goals and what people wrote were searched. '}
              <button type="button" className={styles.searchTranscripts} onClick={searchTranscripts}>
                Search inside every transcript{on}
              </button>
            </>
          ) : deepSearch.state === 'running' ? (
            'Reading transcripts, newest first. This takes up to 45 seconds…'
          ) : (
            transcriptsReadText(deepSearch)
          )}
        </div>
      )}
    </>
  )
}

/** How much of the log a finished transcript search read. */
export function transcriptsReadText(deepSearch: Pick<DeepSearch, 'complete' | 'readBackTo'>): string {
  if (deepSearch.complete) return 'Every transcript was read.'
  if (!deepSearch.readBackTo) return 'The time ran out before any transcript was read.'
  const day = new Date(deepSearch.readBackTo).toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: 'numeric' })
  return `Transcripts were read back to ${day}. Older ones were not.`
}
