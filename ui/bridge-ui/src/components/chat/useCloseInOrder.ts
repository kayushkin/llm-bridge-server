import { useCallback, useState } from 'react'
import {
  announceSessionBriefsChanged,
  announceSignalsChanged,
  ApiError,
  SIGNAL_STATE_ACKNOWLEDGED,
  SIGNAL_STATE_DISMISSED,
  useChatContext,
} from '@kayushkin/chat-core'
import { useBridgeConfig } from '../../context'
import { closeInOrder, closeRunReport, refusalSaysAlreadyClosed, type CloseStep } from '../../closeOpenItems'
import { closeOrchestratorRemark } from '../../orchestratorRemarks'

export interface CloseInOrderState {
  /** How far the run going now has got, or null when none is running. */
  progress: { closed: number; total: number } | null
  /** Where the last run stopped and why. Null while a run goes and after one that
   *  closed everything. */
  report: string | null
  run: (steps: readonly CloseStep[]) => Promise<void>
}

/**
 * Runs a bulk close: Close all and Acknowledge all. The steps and their order are
 * `closeOpenItems.ts`'s; this sends them one at a time and stops at the first
 * refusal, which `report` then names.
 *
 * Each step sends the request its single-item button sends: a signal's resolve, a
 * loose end's dismiss, a remark's close. It calls the client's request rather than
 * chat-core's `acknowledgeSignal` and `dismissSignal`, and the hook's own
 * `dismissLooseEnd`, because each of those tells every mounted surface to read
 * again, and a run of 300 would make each surface read 300 times. The run tells them
 * once, when it ends; while it goes, the server's own frames keep the page current.
 *
 * `where` goes into the reason a remark's close records: "closed with Close all
 * on the signals page".
 */
export function useCloseInOrder(where: string): CloseInOrderState {
  const { api } = useChatContext()
  const { fetch: apiFetch, orchestratorBasePath } = useBridgeConfig()
  const [progress, setProgress] = useState<{ closed: number; total: number } | null>(null)
  const [report, setReport] = useState<string | null>(null)

  const run = useCallback(
    async (steps: readonly CloseStep[]) => {
      if (steps.length === 0) return
      setReport(null)
      setProgress({ closed: 0, total: steps.length })
      const closeOne = async (step: CloseStep): Promise<void> => {
        switch (step.kind) {
          case 'acknowledge_notification':
            await api.resolveSignal(step.signal.id, SIGNAL_STATE_ACKNOWLEDGED)
            return
          case 'dismiss_question':
            await api.resolveSignal(step.signal.id, SIGNAL_STATE_DISMISSED)
            return
          case 'dismiss_loose_end':
            try {
              await api.dismissLooseEnd(step.looseEnd.sessionId, step.looseEnd.id)
            } catch (error) {
              if (error instanceof ApiError && refusalSaysAlreadyClosed(step, error)) return
              throw error
            }
            return
          case 'close_remark':
            await closeOrchestratorRemark(apiFetch, orchestratorBasePath, step.remark, `closed with Close all ${where}`)
            return
        }
      }
      const result = await closeInOrder(steps, closeOne, closed => setProgress({ closed, total: steps.length }))
      announceSignalsChanged()
      // Loose ends and remarks both re-read on this one: the remarks hook listens
      // for brief changes too.
      announceSessionBriefsChanged()
      setProgress(null)
      setReport(closeRunReport(result))
    },
    [api, apiFetch, orchestratorBasePath, where],
  )

  return { progress, report, run }
}
