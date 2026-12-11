import { SIGNAL_KIND_NOTIFICATION, type LooseEnd, type Signal, type SignalRequest } from '@kayushkin/chat-core'
import type { OrchestratorRemark } from './chatBriefSections'

// The rules behind the bulk buttons: Close all on a chat's card on the signals page
// and in the chat's answer tray, and Acknowledge all on the signals page. What each
// one closes, in what order, when it is offered, and what a stop says.
// `components/chat/useCloseInOrder.ts` sends the requests; nothing here makes one,
// so `test/closeOpenItems.test.ts` covers each rule.

/** One thing a bulk close closes, with the verb that closes it. */
export type CloseStep =
  | { kind: 'acknowledge_notification'; signal: Signal }
  | { kind: 'close_remark'; remark: OrchestratorRemark }
  | { kind: 'dismiss_loose_end'; looseEnd: LooseEnd }
  | { kind: 'dismiss_question'; signal: Signal }

function isNotification(signal: Signal): boolean {
  return signal.kind === SIGNAL_KIND_NOTIFICATION
}

/** The steps that acknowledge every notification in `requests`, in their order. A
 *  question in a group is left alone: acknowledging never closes a question, and the
 *  server refuses to acknowledge one. */
export function stepsAcknowledgingNotifications(requests: readonly SignalRequest[]): CloseStep[] {
  return requests.flatMap((request) =>
    request.signals
      .filter(isNotification)
      .map((signal): CloseStep => ({ kind: 'acknowledge_notification', signal })),
  )
}

/** Everything one chat has open: its notifications, the orchestrator's remarks on it,
 *  its loose ends, and last its questions.
 *
 *  Questions go last because a question is the one item whose close reaches a running
 *  session: dismissing one whose tool call still waits denies that call. A run that
 *  stops before them leaves the session as it was. */
export function stepsClosingChat({
  signals,
  looseEnds,
  remarks,
}: {
  /** Every open signal of the chat, questions and notifications alike. */
  signals: readonly Signal[]
  looseEnds: readonly LooseEnd[]
  remarks: readonly OrchestratorRemark[]
}): CloseStep[] {
  return [
    ...signals.filter(isNotification).map((signal): CloseStep => ({ kind: 'acknowledge_notification', signal })),
    ...remarks.map((remark): CloseStep => ({ kind: 'close_remark', remark })),
    ...looseEnds.map((looseEnd): CloseStep => ({ kind: 'dismiss_loose_end', looseEnd })),
    ...signals
      .filter((signal) => !isNotification(signal))
      .map((signal): CloseStep => ({ kind: 'dismiss_question', signal })),
  ]
}

/** Whether a bulk button is offered: for two items or more. One item already has a
 *  close of its own beside it, and a second button doing the same thing reads as a
 *  different one. */
export function closeAllOffered(steps: readonly CloseStep[]): boolean {
  return steps.length >= 2
}

/** Whether the answer tray's head offers Close all. The tray already has a bulk close
 *  for two kinds: Skip all closes its questions and Clear all its notices. So when
 *  every step is of one of those kinds, Close all would be that same button again.
 *  It is offered when the steps span two kinds or more, or are loose ends or remarks,
 *  which have no bulk close of their own. */
export function trayOffersCloseAll(steps: readonly CloseStep[]): boolean {
  if (!closeAllOffered(steps)) return false
  const kinds = new Set(steps.map((step) => step.kind))
  return kinds.size >= 2 || kinds.has('dismiss_loose_end') || kinds.has('close_remark')
}

function counted(count: number, one: string, many: string): string {
  return `${count} ${count === 1 ? one : many}`
}

/** What a bulk button closes, in words for its hover label: "2 notices, 3 loose ends
 *  and 1 question". */
export function closeStepsSummary(steps: readonly CloseStep[]): string {
  const count = (kind: CloseStep['kind']): number => steps.filter((step) => step.kind === kind).length
  const parts = [
    count('acknowledge_notification') > 0 ? counted(count('acknowledge_notification'), 'notice', 'notices') : '',
    count('close_remark') > 0 ? counted(count('close_remark'), 'orchestrator remark', 'orchestrator remarks') : '',
    count('dismiss_loose_end') > 0 ? counted(count('dismiss_loose_end'), 'loose end', 'loose ends') : '',
    count('dismiss_question') > 0 ? counted(count('dismiss_question'), 'question', 'questions') : '',
  ].filter((part) => part !== '')
  if (parts.length <= 1) return parts[0] ?? 'nothing'
  return `${parts.slice(0, -1).join(', ')} and ${parts[parts.length - 1]}`
}

/** A Close all button's hover label: what it closes, and what closing a question
 *  does to the session that asked it. */
export function closeAllHoverLabel(steps: readonly CloseStep[]): string {
  const holdsQuestion = steps.some((step) => step.kind === 'dismiss_question')
  return [
    `Closes ${closeStepsSummary(steps)}${holdsQuestion ? ', the questions last' : ''}.`,
    holdsQuestion ? 'Dismissing a question denies its tool call if the call still waits.' : '',
    'Stops at the first that fails.',
  ]
    .filter((sentence) => sentence !== '')
    .join(' ')
}

/** One step in words, for the line that says where a run stopped. */
export function closeStepWords(step: CloseStep): string {
  switch (step.kind) {
    case 'acknowledge_notification':
      return `the notice “${step.signal.title}”`
    case 'close_remark':
      return `the orchestrator's remark “${step.remark.text}”`
    case 'dismiss_loose_end':
      return `the loose end “${step.looseEnd.text}”`
    case 'dismiss_question':
      return `the question “${step.signal.title}”`
  }
}

/**
 * Whether a refusal says the item was already closed, which is what the close asked
 * for: someone closed it, or the chat's next turn settled it, between the read and the
 * press. A run counts the item as closed rather than stopping on it.
 *
 * Two refusals say that: llm-bridge-server's 409 with code `loose_end_not_open`, and
 * the orchestrator's 409 for a remark, the one refusal it answers with that status. A
 * signal needs no rule: the server answers a second resolve as a success.
 */
export function refusalSaysAlreadyClosed(step: CloseStep, refusal: { status: number; body: string }): boolean {
  if (refusal.status !== 409) return false
  if (step.kind === 'close_remark') return true
  if (step.kind !== 'dismiss_loose_end') return false
  try {
    const parsed = JSON.parse(refusal.body) as { error?: { code?: unknown } } | null
    return parsed?.error?.code === 'loose_end_not_open'
  } catch {
    return false
  }
}

/** How a run of steps ended: how many closed, of how many, and the step it stopped at
 *  with the error that stopped it. */
export interface CloseRun {
  closed: number
  total: number
  stoppedAt: { step: CloseStep; message: string } | null
}

/** Closes the steps one at a time, in order, and stops at the first that fails, so
 *  the run stops where it failed and the items after it stay open for the person to
 *  see. */
export async function closeInOrder(
  steps: readonly CloseStep[],
  closeOne: (step: CloseStep) => Promise<void>,
  onClosed?: (closed: number) => void,
): Promise<CloseRun> {
  let closed = 0
  for (const step of steps) {
    try {
      await closeOne(step)
    } catch (error) {
      return {
        closed,
        total: steps.length,
        stoppedAt: { step, message: error instanceof Error ? error.message : String(error) },
      }
    }
    closed += 1
    onClosed?.(closed)
  }
  return { closed, total: steps.length, stoppedAt: null }
}

/** The line a stopped run leaves under its button, or null when every step closed. */
export function closeRunReport(run: CloseRun): string | null {
  if (run.stoppedAt === null) return null
  return `Closed ${run.closed} of ${run.total}, then stopped at ${closeStepWords(run.stoppedAt.step)}: ${run.stoppedAt.message}`
}

/** What a bulk button says while its run goes, naming the item being closed now:
 *  "Closing 3 of 7…". */
export function closeProgressWords(verb: string, progress: { closed: number; total: number }): string {
  return `${verb} ${Math.min(progress.closed + 1, progress.total)} of ${progress.total}…`
}
