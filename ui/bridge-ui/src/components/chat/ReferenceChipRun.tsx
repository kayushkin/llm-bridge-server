// A comma-separated run of ids of one type, folded into its first chip and a
// count (sheet 6, "A run of ids folds into one chip"). chat-core's
// `remarkRefChips` decides which runs fold and emits `reference-chip-run`,
// whose children are the run as written: each chip and the commas between.
//
// Folded, the first chip shows and the others stay mounted but hidden, so each
// still looks its record up and reports what it drew (`ReferenceChipReportContext`);
// the count says how many more and, from those reports, what is wrong with
// them (src/referenceChipRuns.ts). Unfolded, the run reads exactly as written,
// each id its own chip with its commas, and a button folds it again.

import { Children, isValidElement, useMemo, useState, type JSX, type ReactNode } from 'react'
import { ReferenceChipReportContext } from './ReferenceChip'
import {
  referenceChipRunMembers,
  referenceChipRunSummary,
  type ReferenceChipReport,
} from '../../referenceChipRuns'

/** What react-markdown passes for a `reference-chip-run` element: chat-core's
 *  properties and the run as written. */
export interface ReferenceChipRunProps {
  /** chat-core's kind of the run's chips (`session`, `todo`, `registered`…). */
  kind?: string
  /** The run's members as JSON, `[{ refId, serverId? }]`, in order. */
  references?: string
  children?: ReactNode
  [key: string]: unknown
}

function sameReport(left: ReferenceChipReport | undefined, right: ReferenceChipReport | undefined): boolean {
  if (left === undefined || right === undefined) return left === right
  return (
    left.refId === right.refId &&
    left.appearance === right.appearance &&
    left.note === right.note &&
    left.state?.word === right.state?.word &&
    left.state?.tone === right.state?.tone
  )
}

export function ReferenceChipRun({ kind, references, children }: ReferenceChipRunProps): JSX.Element {
  const parts = Children.toArray(children)
  const chips = parts.filter(isValidElement)
  const members = useMemo(() => referenceChipRunMembers(references), [references])
  const [unfolded, setUnfolded] = useState(false)
  const [reports, setReports] = useState<ReadonlyArray<ReferenceChipReport | undefined>>([])

  // One reporter per member, which takes a report only for that member's id:
  // a chip drawn beside a member's chip (a session's open question) carries
  // another id and is ignored.
  const reporters = useMemo(
    () =>
      (members ?? []).map((member, index) => (report: ReferenceChipReport | undefined) => {
        if (report !== undefined && report.refId !== member.refId) return
        setReports((previous) => {
          if (sameReport(previous[index], report)) return previous
          const next = previous.slice()
          next[index] = report
          return next
        })
      }),
    [members],
  )

  // A run chat-core would not have made, or one whose chips do not match its
  // members: draw it as written rather than guess which chip is which.
  if (!members || members.length < 2 || chips.length !== members.length || !isValidElement(parts[0])) {
    return <>{children}</>
  }

  let chipIndex = 0
  const reportingParts = parts.map((part) => {
    if (!isValidElement(part)) return part
    const reporter = reporters[chipIndex]
    chipIndex += 1
    return (
      <ReferenceChipReportContext.Provider key={part.key ?? `chip-${chipIndex}`} value={reporter ?? null}>
        {part}
      </ReferenceChipReportContext.Provider>
    )
  })
  const [first, ...rest] = reportingParts
  const hiddenCount = members.length - 1
  const summary = referenceChipRunSummary(members.slice(1).map((_member, index) => reports[index + 1]))
  const typeWords = kind === 'registered' ? 'ids' : kind === 'session' ? 'sessions' : `${kind ?? 'record'}s`

  return (
    <span className="ref-chip-run" data-ref-run-kind={kind} data-unfolded={unfolded ? 'true' : undefined}>
      {first}
      <span className="ref-chip-run-rest" hidden={!unfolded}>
        {rest}
      </span>
      {unfolded ? (
        <button
          type="button"
          className="ref-chip-run-toggle ref-chip-run-fold"
          aria-expanded
          aria-label={`Fold the ${hiddenCount + 1} ${typeWords} back into one chip`}
          onClick={() => setUnfolded(false)}
        >
          fold
        </button>
      ) : (
        <button
          type="button"
          className="ref-chip-run-toggle ref-chip-run-more"
          aria-expanded={false}
          aria-label={`Show ${hiddenCount} more ${typeWords}${summary ? `: ${summary.text}` : ''}`}
          onClick={() => setUnfolded(true)}
        >
          +{hiddenCount} more
          {summary && (
            <>
              {' · '}
              <span className={`ref-chip-run-summary ref-chip-state-${summary.tone}`}>{summary.text}</span>
            </>
          )}
        </button>
      )}
    </span>
  )
}

/** A list whose every item is one todo chip (`todo-reference-list`), drawn as
 *  the list it was written as until sheet 6's rows are built (todo
 *  936fb462-8428-480d-975d-d70a1bb4f46b). Without this, react-markdown would
 *  put an unknown `todo-reference-list` element around the list. */
export function TodoReferenceListAsWritten({ children }: { children?: ReactNode }): JSX.Element {
  return <>{children}</>
}

/** The structures chat-core's `remarkRefChips` emits besides single chips, for
 *  every ReactMarkdown component map that draws chips. */
export const referenceStructureComponents = {
  'reference-chip-run': ReferenceChipRun,
  'todo-reference-list': TodoReferenceListAsWritten,
} as const
