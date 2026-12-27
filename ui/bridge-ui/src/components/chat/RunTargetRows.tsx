import { useMemo, useState, type KeyboardEvent } from 'react'
import type { HarnessInfo } from '@kayushkin/llm-bridge-types'
import { useBridgeConfig } from '../../context'
import { machineKind, type MachineKind } from '../../machineStats'
import { nextRunTargetRowIndex } from '../../newSessionMenu'
import {
  subscriptionUseDescription,
  subscriptionUseLevel,
  subscriptionUseShortText,
  type HarnessSubscriptionUse,
} from '../../subscriptionLimits'
import { useMachineStatsOverview } from '../../useMachineStats'

// What a chat runs on is picked in two panes, machines on the left and
// harnesses on the right: in the New session menu for a new chat, and in the
// handoff picker for one that exists. These are the parts both draw their
// rows from, on the `.bc-run-target-*` rules in styles.css and zine.css.

export const MACHINE_PANE = 'machines'
export const HARNESS_PANE = 'harnesses'

/** The rows the arrow keys stop at. A dimmed row is `aria-disabled`, not
 *  `disabled`: the keys pass it and a press does nothing, but resting the
 *  pointer on it still says why (`dimmed`). */
const RUN_TARGET_ROW_SELECTOR = 'button.bc-run-target-row:not(:disabled):not([aria-disabled="true"])'

/** The props of a row nothing can be picked from now. */
export function dimmed(isDimmed: boolean) {
  return isDimmed ? { 'aria-disabled': true, 'data-dimmed': '' } : {}
}

/** Moves the focus between the rows inside `container`: Up and Down to the
 *  next or previous one, Home and End to the first and last, Right from a
 *  machine to the harnesses and Left back. Any other key is left alone. */
export function moveFocusBetweenRunTargetRows(event: KeyboardEvent, container: HTMLElement | null) {
  if (!container) return
  const focused = document.activeElement as HTMLElement | null
  if (event.key === 'ArrowRight' || event.key === 'ArrowLeft') {
    const from = event.key === 'ArrowRight' ? MACHINE_PANE : HARNESS_PANE
    const to = event.key === 'ArrowRight' ? HARNESS_PANE : MACHINE_PANE
    if (!focused?.closest(`[data-pane="${from}"]`)) return
    const pane = container.querySelector(`[data-pane="${to}"]`)
    const next = pane?.querySelector<HTMLButtonElement>('button[aria-checked="true"]')
      ?? pane?.querySelector<HTMLButtonElement>(RUN_TARGET_ROW_SELECTOR)
    if (!next) return
    event.preventDefault()
    next.focus()
    return
  }
  if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key)) return
  const rows = Array.from(container.querySelectorAll<HTMLButtonElement>(RUN_TARGET_ROW_SELECTOR))
  const next = nextRunTargetRowIndex(rows.findIndex(row => row === focused), rows.length, event.key)
  if (next < 0) return
  event.preventDefault()
  rows[next].focus()
}

/** Laptop, desktop or server, by machine id, from each machine's newest
 *  reading. A machine that has never sent one is not in it. */
export function useKindOfMachine(): ReadonlyMap<string, MachineKind> {
  const stats = useMachineStatsOverview(useBridgeConfig())
  return useMemo(() => {
    const kinds = new Map<string, MachineKind>()
    if (stats.data?.state !== 'reported') return kinds
    for (const overview of stats.data.value) {
      const kind = machineKind(overview.latest)
      if (kind) kinds.set(overview.machine.id, kind)
    }
    return kinds
  }, [stats.data])
}

/** A harness's logo: its image from the server's registry, or, when it has
 *  none or the image will not load, the first letter of its name on its own
 *  tint. */
export function HarnessLogo({ harness, info, basePath }: { harness: string; info: HarnessInfo | undefined; basePath: string }) {
  const [imageFailed, setImageFailed] = useState(false)
  if (info?.image && !imageFailed) {
    return <img className="bc-run-target-logo" src={`${basePath}${info.image}`} alt="" onError={() => setImageFailed(true)} />
  }
  const label = info?.label || harness
  return (
    <span className="bc-run-target-logo bc-run-target-logo-initial" style={info?.tint ? { background: info.tint } : undefined} aria-hidden>
      {label.slice(0, 1).toUpperCase()}
    </span>
  )
}

/** A machine's picture. The zine skin paints its kind (`data-picture`, as on
 *  the Machines page); the other themes show the machine's own emoji, and a
 *  machine with neither keeps the empty slot so the names line up. */
export function MachinePicture({ kind, emoji }: { kind: MachineKind | null; emoji: string | null }) {
  return <span className="bc-run-target-machine-picture" data-picture={kind ?? undefined} aria-hidden>{emoji}</span>
}

/** The share of the harness's subscription used, in its fullest window, at
 *  the row's end: `60%`, colored by how full it is (`data-level`), and `60%?`
 *  when the snapshot is stale. Nothing for a harness that bills none. */
export function SubscriptionUseTail({ use }: { use: HarnessSubscriptionUse | null }) {
  if (!use) return null
  const text = subscriptionUseShortText(use)
  if (text === null) return null
  return (
    <span className="bc-run-target-row-tail bc-run-target-row-usage" data-level={subscriptionUseLevel(use) ?? undefined}>
      {text}
    </span>
  )
}

/** A row's hover label, with every window of its subscription after it. */
export function withSubscriptionUse(label: string, use: HarnessSubscriptionUse | null, nowSeconds: number): string {
  return use ? `${label}. ${subscriptionUseDescription(use, nowSeconds)}` : label
}
