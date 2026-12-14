import type { CommitAgainstLiveDeploy, CommitAnswer, CommitChange } from '@kayushkin/work-graph-store-types'
import type { StickerState } from './noteAndTodoStickers'

// The commit sticker's rules (sheet 4): where the commit stands on origin, how
// it stands against the live deploy, its size and the folders it touches, all
// from git activity's commit answer. The component (`CommitRefChip` in
// `components/chat/RefChip.tsx`) only draws them; `test/commitSticker.test.ts`
// covers them.
//
// A connected server that has not taken the change yet answers without
// `on_origin_default_branch`, `change` and `live_deploy`, so each rule says
// nothing for a field that is absent rather than guess.

/** Where origin has the commit: its default branch, another branch, or none. */
export function commitPushBadge(answer: Pick<CommitAnswer, 'commit' | 'default_branch' | 'on_origin_default_branch'>): StickerState {
  if (!answer.commit.on_origin_branch) return { text: 'Unpushed', tone: 'held' }
  if (typeof answer.on_origin_default_branch !== 'boolean') return { text: 'Pushed', tone: 'done' }
  if (answer.on_origin_default_branch) return { text: `Pushed to ${answer.default_branch}`, tone: 'done' }
  return { text: 'Pushed to another branch', tone: 'open' }
}

/** The live deploy as the answer carries it: absent from a server too old to
 *  send it, null for a repo with no deploy on record. */
export type LiveDeployField = CommitAgainstLiveDeploy | null | undefined

/** The answer's live deploy, told apart from a field the server did not send:
 *  the generated type marks it optional, while the server sends null for a
 *  repo with no deploy. */
export function liveDeployOf(answer: CommitAnswer): LiveDeployField {
  if (!('live_deploy' in answer)) return undefined
  return answer.live_deploy ?? null
}

/** "Live" or "Not live" beside the push badge, or nothing when the answer
 *  cannot say: no deploy on record, an older server, or a comparison git
 *  could not make (the panel shows that error itself). */
export function commitLiveBadge(live: LiveDeployField): StickerState | null {
  if (!live || typeof live.contains_commit !== 'boolean') return null
  return live.contains_commit ? { text: 'Live', tone: 'done' } : { text: 'Not live', tone: 'held' }
}

const SECONDS_PER_DAY = 86_400

/** "today", "1 day old", "12 days old": the age of a deploy. */
export function deployAgeText(deployedAt: number, nowSeconds: number): string {
  const days = Math.floor(Math.max(0, nowSeconds - deployedAt) / SECONDS_PER_DAY)
  if (days === 0) return 'deployed today'
  return `${days} ${days === 1 ? 'day' : 'days'} old`
}

/** The words after the live badge: which commit is live, how old the deploy
 *  is and how many of this commit's commits it lacks. Null when the answer
 *  says nothing about the live deploy. */
export function commitLiveText(sha: string, live: LiveDeployField, nowSeconds: number): string | null {
  if (live === undefined) return null
  if (live === null) return 'no deploy on record'
  if (typeof live.contains_commit !== 'boolean' || typeof live.commits_behind !== 'number') return null
  const deployed = live.commit_sha.slice(0, 7)
  const age = deployAgeText(live.deployed_at, nowSeconds)
  if (live.commit_sha === sha) return `this commit is live, ${age}`
  if (live.contains_commit) return `live is ${deployed}, ${age}, which has this commit`
  const behind = live.commits_behind
  return `live is ${deployed}, ${age}, ${behind} ${behind === 1 ? 'commit' : 'commits'} behind`
}

/** The size row: "+6,474 −26 in 27 files", with binary files named apart. */
export function commitSizeText(change: CommitChange | undefined): string | null {
  if (!change) return null
  const files = change.changed_file_count
  const binary = change.binary_file_count > 0 ? ` (${change.binary_file_count} binary)` : ''
  return `+${change.insertions.toLocaleString('en-US')} −${change.deletions.toLocaleString('en-US')} in ${files.toLocaleString('en-US')} ${files === 1 ? 'file' : 'files'}${binary}`
}

/** How many entries the touches row names before it says how many more. */
export const TOUCHED_ENTRIES_SHOWN = 6

/** The folders a commit touches: the deepest folder every changed path sits
 *  under, and the entries just below it, a folder written with a trailing
 *  slash. */
export interface TouchedFolders {
  /** The shared folder with a trailing slash, or "" when the paths share none. */
  commonFolder: string
  /** The distinct next entries below `commonFolder`, in the order git listed them. */
  entries: string[]
  /** Entries left out after `TOUCHED_ENTRIES_SHOWN`. */
  moreEntries: number
  /** Set when the answer listed only some of the changed paths. */
  listedOf: { listed: number; changed: number } | null
}

export function touchedFolders(change: CommitChange | undefined): TouchedFolders | null {
  if (!change || change.changed_files.length === 0) return null
  const folders = change.changed_files.map((path) => path.split('/').slice(0, -1))
  let shared = folders[0]
  for (const folder of folders.slice(1)) {
    let length = 0
    while (length < shared.length && length < folder.length && shared[length] === folder[length]) length++
    shared = shared.slice(0, length)
  }
  const entries: string[] = []
  for (const path of change.changed_files) {
    const rest = path.split('/').slice(shared.length)
    const entry = rest.length > 1 ? `${rest[0]}/` : rest[0]
    if (!entries.includes(entry)) entries.push(entry)
  }
  return {
    commonFolder: shared.length > 0 ? `${shared.join('/')}/` : '',
    entries: entries.slice(0, TOUCHED_ENTRIES_SHOWN),
    moreEntries: Math.max(0, entries.length - TOUCHED_ENTRIES_SHOWN),
    listedOf: change.changed_files_truncated
      ? { listed: change.changed_files.length, changed: change.changed_file_count }
      : null,
  }
}
