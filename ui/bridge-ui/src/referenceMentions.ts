// Picking a record by typing its name, as pure rules: where the typed query
// sits in a text box, what a record is in each store's search answer, the order
// the picks are offered in, and the text a pick puts in the box. Two boxes use
// them: the chat's message box (`#`, which puts in the bare id) and dash's
// journal editor (`@`, which puts in a `[name](ref:<id>)` link).
//
// Records come from reference-store's `GET /search?q=` (`referencesBasePath`),
// which asks every type on its list that can be mentioned and that the person
// may see whole, and passes each store's answer through unchanged beside the
// type row's rules for reading it: `search_results` (the key holding the
// records, '' when the answer is the array) and `label_field` (the field that
// names a record). Nothing here names a type or a store.

import { readErrorBody } from '@kayushkin/chat-core'

/** One type's answer from reference-store's search: the store's answer
 *  unchanged in `data`, and the row's rules for reading it. */
export interface ReferenceSearchAnswer {
  type: string
  service: string
  search_results: string
  label_field: string
  id_patterns: string[]
  data: unknown
}

/** A type reference-store could not search: its store was down or refused. */
export interface ReferenceSearchError {
  type: string
  error: string
}

/** `GET {referencesBasePath}/search?q=`. */
export interface ReferenceSearchResponse {
  results: ReferenceSearchAnswer[]
  errors: ReferenceSearchError[]
}

/** One record a search offers. */
export interface ReferenceMentionCandidate {
  type: string
  id: string
  /** The record's `label_field` as the store holds it; '' when it is empty. */
  label: string
}

/** What a search found, and every type it could not search, each as
 *  `<type>: <reason>`, so a store that is down is said rather than read as
 *  "nothing matched". */
export interface ReferenceMentionSearchOutcome {
  candidates: ReferenceMentionCandidate[]
  problems: string[]
}

/** The shortest query worth asking every store about. */
export const REFERENCE_MENTION_MINIMUM_QUERY_LENGTH = 2

/** How many records one type may offer, so one store's fifty notes do not push
 *  every other type off the list. */
export const REFERENCE_MENTION_CANDIDATES_PER_TYPE = 6

/** The candidates in one store's answer. A record whose `id` matches none of
 *  the type's id patterns is left out: writing it would write an id that can
 *  never become a chip. An answer not shaped as the registry says is an error,
 *  thrown, so a registry row that drifted from its store shows up. */
export function referenceMentionCandidatesOf(answer: ReferenceSearchAnswer): ReferenceMentionCandidate[] {
  const records = answer.search_results === ''
    ? answer.data
    : (answer.data as Record<string, unknown> | null)?.[answer.search_results]
  if (!Array.isArray(records)) {
    throw new Error(`${answer.type}: ${answer.service}'s search answer has no record list${answer.search_results ? ` at "${answer.search_results}"` : ''}`)
  }
  const patterns = answer.id_patterns.map(pattern => new RegExp(`^(?:${pattern})$`, 'i'))
  const candidates: ReferenceMentionCandidate[] = []
  for (const record of records) {
    if (record === null || typeof record !== 'object') continue
    const fields = record as Record<string, unknown>
    const id = fields.id
    if (typeof id !== 'string' || !patterns.some(pattern => pattern.test(id))) continue
    const label = fields[answer.label_field]
    candidates.push({ type: answer.type, id, label: typeof label === 'string' ? label.trim() : '' })
  }
  return candidates
}

/** The query the caret is in, if any: `trigger` (`@` or `#`) at the start of
 *  the text or after whitespace or an opening bracket, followed by up to 40
 *  characters on the same line. Spaces are allowed, since names have them; a
 *  leading space is not, so a markdown heading (`# Title`) is not a query. */
export function activeReferenceMentionQuery(text: string, caret: number, trigger: string): { start: number; query: string } | null {
  const before = text.slice(0, caret)
  const at = before.lastIndexOf(trigger)
  if (at < 0) return null
  if (at > 0 && !/[\s([]/.test(before[at - 1])) return null
  const query = before.slice(at + trigger.length)
  if (query.length > 40 || query.includes('\n') || query.startsWith(' ') || query.includes('  ')) return null
  return { start: at, query }
}

/** True when a query is long enough to search for. */
export function referenceMentionQueryIsSearchable(query: string): boolean {
  return query.trim().length >= REFERENCE_MENTION_MINIMUM_QUERY_LENGTH
}

/** The markdown link the journal puts in: `[label](ref:<id>)`. The label is
 *  only what was shown when it was written (journal-store's rule); the chip
 *  shows the store's current name. Brackets and backslashes in it are escaped
 *  so the link stays one link. An unnamed record is written with its id. */
export function referenceMentionLinkOf(candidate: ReferenceMentionCandidate): string {
  const text = (candidate.label || candidate.id).replace(/[\\[\]]/g, match => `\\${match}`)
  return `[${text}](ref:${candidate.id})`
}

/** Replace the query from `start` to `caret` with `inserted`, and say where the
 *  caret goes: just after it and the space that follows it. */
export function insertReferenceMention(text: string, start: number, caret: number, inserted: string): { text: string; caret: number } {
  const after = text.slice(caret)
  const spacer = after.startsWith(' ') ? '' : ' '
  const next = text.slice(0, start) + inserted + spacer + after
  return { text: next, caret: start + inserted.length + 1 }
}

/** Order candidates so the ones whose name starts with what was typed come
 *  first, then those with a word that starts with it, then the rest, each
 *  group in the order the stores answered. Without this the registry's row
 *  order decides, and a note that merely contains the words outranks the
 *  person whose name it is. */
export function rankReferenceMentionCandidates(candidates: ReferenceMentionCandidate[], query: string): ReferenceMentionCandidate[] {
  const typed = query.trim().toLowerCase()
  const rank = (candidate: ReferenceMentionCandidate): number => {
    const name = candidate.label.toLowerCase()
    if (name.startsWith(typed)) return 0
    if (name.split(/\s+/).some(word => word.startsWith(typed))) return 1
    return 2
  }
  return candidates
    .map((candidate, index) => ({ candidate, index, rank: rank(candidate) }))
    .sort((a, b) => a.rank - b.rank || a.index - b.index)
    .map(ranked => ranked.candidate)
}

/** Every record reference-store finds for `query`, at most
 *  `REFERENCE_MENTION_CANDIDATES_PER_TYPE` of each type, ranked. A type that
 *  could not be searched, or whose answer could not be read, is one line in
 *  `problems`; a refusal of the call itself throws, with the server's text. */
export async function searchReferenceMentions(
  fetchFunction: (url: string, init?: RequestInit) => Promise<Response>,
  referencesBasePath: string,
  query: string,
  signal?: AbortSignal,
): Promise<ReferenceMentionSearchOutcome> {
  const typed = query.trim()
  const response = await fetchFunction(
    `${referencesBasePath.replace(/\/$/, '')}/search?q=${encodeURIComponent(typed)}`,
    { signal },
  )
  if (!response.ok) throw new Error(`search: ${response.status} ${await readErrorBody(response)}`)
  const answer = (await response.json()) as ReferenceSearchResponse
  const found: ReferenceMentionCandidate[] = []
  const problems = (answer.errors ?? []).map(error => `${error.type}: ${error.error}`)
  for (const result of answer.results) {
    try {
      found.push(...referenceMentionCandidatesOf(result).slice(0, REFERENCE_MENTION_CANDIDATES_PER_TYPE))
    } catch (error) {
      problems.push(error instanceof Error ? error.message : String(error))
    }
  }
  return { candidates: rankReferenceMentionCandidates(found, typed), problems }
}

/** The ids the composer's chips should show: each picked id, once, in the
 *  order picked, while its text is still in the draft. Deleting the id from the
 *  text takes its chip away. */
export function referenceMentionsStillInDraft(picked: readonly ReferenceMentionCandidate[], draft: string): ReferenceMentionCandidate[] {
  const seen = new Set<string>()
  const shown: ReferenceMentionCandidate[] = []
  for (const candidate of picked) {
    if (seen.has(candidate.id) || !draft.includes(candidate.id)) continue
    seen.add(candidate.id)
    shown.push(candidate)
  }
  return shown
}
