import { useBridgeConfig } from '../../context'
import { SessionPreviewLinks } from './SessionPreviewLinks'
import { Link } from 'react-router-dom'
import { useEffect, useMemo, useRef, useState } from 'react'
import {
  useActiveSession,
  useSessionList,
  useSessionActions,
  useSessionCost,
  useTranscriptLoaded,
  useSpendCeiling,
  useContextUsage,
  useSessionInfo,
  useManagedSession,
  usePendingSession,
  useSessionStatus,
  useHarnessCapabilities,
  useSubagentSessions,
  isRunningState,
  type useSessionControls,
} from '@kayushkin/chat-core'
import type {
  HarnessConfigCustom,
  ManagedSessionDetail,
  SessionPermissionState,
  SessionSummary,
} from '@kayushkin/chat-core'
import { useBridgeHarnesses } from '../../useBridgeHarnesses'
import { useBridgeInstances } from '../../useBridgeInstances'
import { useBridgeMachines } from '../../useBridgeMachines'
import { usePrincipals } from '../../usePrincipals'
import { useInstanceReachable } from '../../useInstanceReachable'
import { formatCost } from '../../utils'
import { countRunningSessions, runningSubagentsText, statusDotStateWithSubagents } from './statusWithSubagents'
import { fetchServiceSettings } from '../../serviceSettings'
import { usageCostOf, usageCostText, usdPerAcuOf } from '../../usageCost'
import { EditableName } from './EditableName'
import { StatusDot } from './StatusDot'
import { statusActivityWord } from './sessionStatusWords'
import { SystemPromptModal } from './SystemPromptModal'
import { ToolsPanel } from './ToolsPanel'
import type { Machine } from '../../types'
import { isArchivedFolder, toBridgeSessionInfo } from './bridgeAdapters'
import { useSelectSession } from './useSelectSession'
import { isVoicePlaceholder } from './sidebarSessions'
import {
  ModelChip,
  SessionControlError,
  SessionSettingsPanel,
  type useSessionSettings,
} from './SessionSettings'
import { SessionUsage } from './SessionUsage'
import { useSessionWeeklyShare } from '../../sessionWeeklyShare'
import { useProjectStore } from '../../useProjectStore'
import { useShownOnceKnown } from '../../useShownOnceKnown'
import { LineIcon } from './LineIcon'
import { useCloseOnOutsideOrEscape, useHeightLeftInWindow, usePopupKeptInsideHeader } from './useHeaderPopup'
import { SessionHandoffPanel } from './SessionHandoff'
import { AddressedButton } from '../AddressedButton'
import { useSessionAddress } from './useSessionAddress'
import styles from './Chat.module.css'
import LensChip from './LensChip'
import VibeLegendSection from './VibeLegend'
import { SessionProjectControl } from './SessionProjectControl'
import { SessionTeamChips, SessionTeamLeadCrumb, SessionTeamMenuSection } from './SessionTeamControl'
import { useSessionTeams } from '../../useSessionTeams'
import { PANE_KEYS, type PaneDrawable, type PaneKey, type PanesHidden } from './panePersistence'
import type { CSSProperties, ReactNode } from 'react'
import { tooltip } from '../../tooltip'
import { HERALD_MARK, HERALD_MARK_LABEL, isHeraldSession } from '../../heraldSessions'
import type { SessionPlacement } from '@kayushkin/llm-bridge-types'
import { placementHomeAway, placementTooltipLines, useSessionPlacement, type SessionPlacementLookup } from '../../sessionPlacement'
import { RefChip } from './RefChip'
import { useSessionContinuations } from '../../sessionContinuations'
import { ContinuationsSection, ContinuesChip } from './SessionContinuations'

type SessionControls = ReturnType<typeof useSessionControls>
type Settings = ReturnType<typeof useSessionSettings>

interface SessionHeaderProps {
  panesHidden: PanesHidden
  /** Which conditionally-drawable panes this session can draw right now. Separate from
   *  `panesHidden` because it is a fact about the session rather than the user's choice —
   *  see `panePersistence.ts`'s `PaneDrawable`. */
  paneDrawable: PaneDrawable
  /** Flips one pane's visibility, leaving the others as they are: a view tab clicked with
   *  Shift (or Ctrl/⌘), which is how two panes end up side by side. */
  togglePane: (key: PaneKey) => void
  /** Shows one pane and hides the rest: a plain click on a view tab. */
  showOnlyPane: (key: PaneKey) => void
  /** How the Turns pane draws its text — the lens chip at the top of the ⋯ menu. Raw is
   *  a mode of that pane, not a pane (see `panePersistence.ts`'s note on `PaneKey`). */
  raw: boolean
  setRaw: (v: boolean) => void
  markdown: boolean
  setMarkdown: (v: boolean) => void
  /** Per-session settings, resolved ONCE by `Chat` and shared. See `useSessionSettings`. */
  settings: Settings
  /** The single `useSessionControls` instance. See the warning on `useSessionSettings`. */
  controls: SessionControls
  /** Opens the page of the team a chat leads; absent where there is none to open. */
  onOpenTeam?: (leadSessionId: string) => void
}

/** The top bar: everything the active session is, doing, and set to, on one row.
 *
 *  ## One row, at every width
 *
 *  Left to right: the status mark; the harness and the machine as one sticker; the
 *  project the session is filed under, as a folder and its name; the chat it works for;
 *  the session name, with its part in that team or the team it leads; a link per server the session runs; the context ring with spend beside it and Compact;
 *  the model with its effort level; the view tabs; Done; and the ⋯ menu.
 *
 *  The row never wraps and nothing on it is squeezed. The name is the one part that
 *  gives way as the header narrows, and when it is down to a few words the other parts
 *  fold, by the header's own width (container queries in `Chat.module.css`, which has
 *  the order and the reasons). Words go before controls: a part first loses its text
 *  and keeps its icon, and a control leaves the row only when the same control is in a
 *  menu one click away. So from a 520px pane up every control is on the row or behind
 *  one click, and none is clipped.
 *
 *  It used to be different. The right-hand controls wrapped inside their own box as a
 *  last resort, which in practice doubled or tripled the header's height from the
 *  moment the name first shortened (dash's `e2e/chat-header-overflow.spec.ts` has the
 *  history).
 *
 *  ## What is behind the ⋯
 *
 *  What is read once or set once: how the transcript's text is drawn (markdown or
 *  plain, and raw), the project again, the previous and next session, the machine by
 *  name and who the session runs as, permissions, effort, Fork, the terminal mode,
 *  Tools and Prompt, the legend for the marks beside a reply, and every field the
 *  server holds about the session. The menu scrolls inside the window; it does not
 *  run past its bottom edge.
 *
 *  ## What the sticker keeps
 *
 *  The machine keeps its emoji and its reachability dot without its name: the dot is
 *  the only thing on screen that says the host a session is pinned to has gone away.
 *  On a narrow header the emoji goes and the dot stays. The harness keeps its logo,
 *  which is how two otherwise identical sessions are told apart at a glance. The
 *  sticker is a button: it opens the picker that hands the chat off to another
 *  machine, harness or model.
 *
 *  ## The phone
 *
 *  None of this is drawn on a phone: `.bc-workspace-minimal` hides this header, and the
 *  chrome sheet in `BridgeChat` carries the controls there. */
export default function SessionHeader({
  panesHidden,
  paneDrawable,
  togglePane,
  showOnlyPane,
  raw,
  setRaw,
  markdown,
  setMarkdown,
  settings,
  controls,
  onOpenTeam,
}: SessionHeaderProps) {
  const { id, summary } = useActiveSession()
  // Not chat-core's bare `select`: opening a session from here also records it as its
  // instance's last session, the same as the sidebar. See `useSelectSession`.
  const select = useSelectSession()
  const sessionAddress = useSessionAddress()
  // A new chat that has not been sent yet has no session id, so it reaches this header
  // through the same `id === null` as "nothing selected". Without the pending record the
  // two draw identically and a freshly opened chat looks like an empty pane.
  const pending = usePendingSession()
  const { groups } = useSessionList()
  const {
    rename,
    archive,
    unarchive,
    error: actionError,
    errorSessionId: actionErrorSessionId,
  } = useSessionActions()
  const { instanceMap, loading: instancesLoading } = useBridgeInstances()
  const { machineMap } = useBridgeMachines()
  const { harnessMap, basePath, loading: harnessesLoading } = useBridgeHarnesses()
  const { enabled: projectsEnabled, loaded: projectsLoaded } = useProjectStore()
  const { enabled: teamsEnabled, loaded: teamsLoaded } = useSessionTeams()
  const { fetch: apiFetch } = useBridgeConfig()

  // Cost + context are PURE selectors (no network); info is lazily fetched once per
  // session and cached by the store.
  const { totalUsd, totalAcu, totalIncludedInSessionId, byModel, byQuerySource } = useSessionCost(id)
  const subscriptionProvider = summary ? harnessMap.get(summary.harness)?.usage_provider : undefined
  const { share: weeklyShare, known: weeklyShareKnown } = useSessionWeeklyShare(id, subscriptionProvider)
  const { tokens, limit, pct, autoCompactThresholdTokens } = useContextUsage(id)
  const { info, loading: infoLoading } = useSessionInfo(id)

  // Read usage.devin.usd_per_acu only when a session reports ACUs, once per server basePath.
  const needsAcuPrice = totalAcu > 0
  const [usdPerAcu, setUsdPerAcu] = useState(0)
  const loadedAcuPriceBasePathRef = useRef<string | null>(null)
  useEffect(() => {
    if (loadedAcuPriceBasePathRef.current !== null && loadedAcuPriceBasePathRef.current !== basePath) {
      loadedAcuPriceBasePathRef.current = null
      setUsdPerAcu(0)
    }
    if (!needsAcuPrice || loadedAcuPriceBasePathRef.current === basePath) return
    let cancelled = false
    void fetchServiceSettings(apiFetch, basePath).then((answer) => {
      if (cancelled) return
      loadedAcuPriceBasePathRef.current = basePath
      if (answer.phase === 'described') setUsdPerAcu(usdPerAcuOf(answer.described))
    })
    return () => { cancelled = true }
  }, [apiFetch, basePath, needsAcuPrice])
  // `setPermissionState` is optimistic and reverts on failure; harnessConfig carries all
  // three axes the controls read and write — the mode, the sandbox `disableNetwork` gate,
  // and the Custom mode's raw `permissionModeCustom` knobs.
  const { session: managed, setPermissionState } = useManagedSession(id)
  const { setCeiling } = useSpendCeiling(id)

  // The pair the cost chip measures spend against. Both fields ride on the detail read
  // above, NOT on the session summary — `spend_usd` / `max_budget_usd` are deliberately
  // absent from the chat summary wire, because a ceiling is one session's fact and the
  // sidebar query loads a hundred rows.
  //
  // ZERO MEANS NO CEILING (the convention `--max-budget-usd` and `ManagedSession` both
  // use), so an absent and a zero `maxBudgetUsd` collapse to the same answer here: no
  // ceiling, and the chip renders exactly as it did before this existed.
  const maxBudgetUsd = managed?.maxBudgetUsd ?? 0
  const spendCeiling = maxBudgetUsd > 0
    ? { spendUSD: managed?.spendUsd ?? 0, maxBudgetUSD: maxBudgetUsd }
    : undefined

  // The row is drawn once what decides its widths has answered. Each part came by itself
  // before, and pushed the ones beside it: on one cold load the session name moved 190px
  // when its project came, and the model 195px in two steps.
  //
  // First what the chat is: its row, its harness's logo, its machine, its project and its
  // team.
  // Then what it uses and runs on, which are asked for per session, so a switch keeps
  // the first part and shows the second a moment later, in its place.
  const identityAnswered = (id ? !!summary : !!pending) && !instancesLoading && !harnessesLoading && (!projectsEnabled || projectsLoaded) && (!teamsEnabled || teamsLoaded)
  const identityKnown = useShownOnceKnown(identityAnswered, id)
  const transcriptLoaded = useTranscriptLoaded(id)
  const usageAnswered = settings.modelChoicesKnown && (id === null || (managed !== null && transcriptLoaded && weeklyShareKnown))
  // The harness's record names the subscription whose weekly share is asked for, so before
  // it has come "no share" is no answer.
  const usageKnown = useShownOnceKnown(identityAnswered && usageAnswered, id)
  const headerRowClass = `bc-header-row ${styles.headerRow} ${styles.sessionHeaderRow}${identityKnown ? '' : ` ${styles.headerIdentityUnknown}`}${identityKnown && usageKnown ? '' : ` ${styles.headerUsageUnknown}`}`

  // What the session is doing right now, as the server decided it. The row carries
  // it for every session, so this is right in the same commit as a switch.
  const status = useSessionStatus(id)

  // Reachability for the machine dot. Resolved before the pending-pane early return
  // below, because a hook cannot be called conditionally — and because a pending chat
  // already names the instance its first message will land on, so it can say the machine
  // is gone before anything is typed.
  const chipInstanceId = summary?.instanceId ?? pending?.instanceId
  const machineReachable = useInstanceReachable(chipInstanceId)
  const continuations = useSessionContinuations(summary?.sessionId ?? null, summary ? isRunningState(summary.state) : false)
  // Where the server placed the session and why — its repository's home machine, the
  // open chats taken as related — read before the pending-pane return for the same reason.
  const placementLookup = useSessionPlacement(summary?.sessionId ?? null, summary?.instanceId ?? null, summary?.state ?? null)
  const placement = placementLookup.state === 'found' ? placementLookup.placement : null
  // The sessions this one spawned, for the dot: a session whose own turn ended while its
  // delegates still work is not idle (`statusWithSubagents.ts`). Read here, before the
  // pending-pane return, for the same reason as the two reads above. The sidebar asks
  // about the same parents, and the hook's cache is shared, so this rarely costs a read.
  const subagentParentIds = useMemo(() => (summary ? [summary.sessionId] : []), [summary?.sessionId])
  const subagentsOf = useSubagentSessions(subagentParentIds)

  const [toolsOpen, setToolsOpen] = useState(false)
  const [promptOpen, setPromptOpen] = useState(false)

  // One authoring per capability, read by BOTH the button that opens a panel and the
  // panel's own render site.
  //
  // `toolsOpen` / `promptOpen` are component state, and this header stays mounted when
  // the active session changes — while `capabilities` is recomputed from the NEW
  // session's harness. So the toggle outlives the capability that justified it. Gating
  // only the button would leave the panel mounted after a switch to a harness that does
  // not carry the capability: the button disappears and the panel keeps rendering. Both
  // are reporting capabilities — the panels draw `SessionInfo`, which codex, hermes and
  // the rest never emit — so without the gate the Tools drawer tells such a session
  // "the harness emits this after its first init", which it never will.
  const capabilities = useHarnessCapabilities(summary?.harness ?? null)
  const toolsCapabilityHeld = capabilities.has('tools')
  const systemPromptCapabilityHeld = capabilities.has('system_prompt')

  // The details dropdown behind the caret. Closes on an outside mousedown or Escape.
  //
  // The open state holds WHICH session it was opened for, not a bare boolean, so
  // switching sessions closes it by derivation. A boolean would need an effect to reset
  // it, and that effect would leave the previous session's panel painted over the new one
  // for a frame.
  //
  // ⚠️ A pending pane has no `id`, so its key is the literal below rather than null —
  // null is the closed state, and using it would make the dropdown impossible to open
  // before the first send. That matters more than it used to: the dropdown is now where
  // the pre-start effort picker lives.
  const PENDING_DETAILS_KEY = '__pending__'
  const detailsKey = id ?? PENDING_DETAILS_KEY
  const [detailsOpenFor, setDetailsOpenFor] = useState<string | null>(null)
  const detailsOpen = detailsOpenFor !== null && detailsOpenFor === detailsKey
  const detailsRef = useRef<HTMLDivElement | null>(null)
  const detailsPanelRef = useRef<HTMLDivElement | null>(null)
  useCloseOnOutsideOrEscape(detailsRef, detailsOpen, () => setDetailsOpenFor(null))
  // The menu holds more than a short window has room for under the header, so it is
  // as tall as the window leaves it and scrolls inside that.
  const detailsHeightLeft = useHeightLeftInWindow(detailsPanelRef, detailsOpen)
  const detailsPanelStyle: CSSProperties | undefined =
    detailsHeightLeft !== undefined ? { maxHeight: detailsHeightLeft } : undefined

  // Flatten the grouped list into display order for prev/next navigation. Cheap (session
  // count), never touches transcripts.
  const orderedIds = useMemo(() => {
    const out: string[] = []
    for (const group of groups) {
      for (const session of group.sessions) {
        if (!isVoicePlaceholder(session)) out.push(session.sessionId)
      }
    }
    return out
  }, [groups])

  const idx = id ? orderedIds.indexOf(id) : -1
  const hasPrev = idx > 0
  const hasNext = idx >= 0 && idx < orderedIds.length - 1

  const viewTabsProps = { panesHidden, paneDrawable, togglePane, showOnlyPane }
  // Both are drawn; the header's width decides which one shows (`Chat.module.css`).
  const viewControls = (
    <>
      <ViewTabs {...viewTabsProps} />
      <ViewTabsMenu {...viewTabsProps} />
    </>
  )
  // How the transcript's text is drawn, as the first section of the ⋯ menu. It was a
  // chip on the row; it is set rarely, and the row needed the room.
  const lensSection = (
    <div className={styles.detailsSection}>
      <span className={styles.detailsSectionLabel}>Show the text as</span>
      <LensChip
        raw={raw}
        setRaw={setRaw}
        rawDisabled={panesHidden.turns}
        markdown={markdown}
        setMarkdown={setMarkdown}
      />
    </div>
  )

  const detailsToggle = (
    <button
      type="button"
      className={styles.iconButton}
      onClick={() => setDetailsOpenFor(detailsOpen ? null : detailsKey)}
      aria-expanded={detailsOpen}
      aria-label="Session details and settings"
      {...tooltip("Session details and settings")}
    >
      <LineIcon name="more" />
    </button>
  )

  if (!id || !summary) {
    // A pending chat names the instance/harness its first message will create the session
    // on. That target is the store's, not a guess, so the header can say it before the
    // session exists — which is the whole difference between "new chat on Claude Code"
    // and a blank pane.
    const pendingInstance = pending?.instanceId ? instanceMap.get(pending.instanceId) : undefined
    const pendingMachine =
      pendingInstance?.machine ??
      (pendingInstance ? machineMap.get(pendingInstance.machine_id) : undefined)
    const pendingHarness = pending?.harness ?? pendingInstance?.harness_type
    const pendingHarnessInfo = pendingHarness ? harnessMap.get(pendingHarness) : undefined

    return (
      <div className="bc-header" data-harness={pendingHarness || undefined}>
        <div className={headerRowClass}>
          <StatusDot state="placeholder" title={pending ? 'New chat — not started' : 'No session'} />
          <HeaderIdentity
            harness={pendingHarness ? { name: pendingHarness, info: pendingHarnessInfo, basePath } : undefined}
            machine={pendingMachine ? { machine: pendingMachine, reachable: machineReachable } : undefined}
          />
          {pending ? (
            <span className={`bc-session-name ${styles.headerName}`}>
              New chat{pendingInstance
                ? ` — ${pendingInstance.name}`
                : pending.placeByFirstMessage ? ' — on the machine its first message needs' : ''}
            </span>
          ) : (
            <span className={`bc-session-name bc-session-name-empty ${styles.headerName}`}>—</span>
          )}
          <SessionControlError error={controls.error} />
          <div className={`bc-header-right ${styles.headerCluster}`}>
            {/* Model is a PRE-START setting — the whole point of resolving it before a
                session exists is that picking it after the first send is already too
                late. */}
            <ModelChip settings={settings} />
            {viewControls}
            <div className={styles.headerDivider} />
            <div className="bc-details-wrap" ref={detailsRef}>
              {detailsToggle}
              {detailsOpen && (
                <div
                  className={`bc-header-popup ${styles.detailsPanel}`}
                  role="dialog"
                  aria-label="Session details"
                  ref={detailsPanelRef}
                  style={detailsPanelStyle}
                >
                  {lensSection}
                  <SessionSettingsPanel settings={settings} controls={controls} />
                  {(pendingMachine || pending?.principalId) && (
                    <div className={styles.detailsSection}>
                      <span className={styles.detailsSectionLabel}>Target</span>
                      {pendingMachine && <MachineChip machine={pendingMachine} reachable={machineReachable} />}
                      {pending?.principalId && <StartedAsChip principalId={pending.principalId} pending />}
                    </div>
                  )}
                </div>
              )}
            </div>
          </div>
        </div>
      </div>
    )
  }

  const instance = summary.instanceId ? instanceMap.get(summary.instanceId) : undefined
  const machine = instance?.machine ?? (instance ? machineMap.get(instance.machine_id) : undefined)
  const runningSubagentCount = countRunningSessions(subagentsOf(summary.sessionId))
  const state = statusDotStateWithSubagents(summary.state, runningSubagentCount)
  // The status dot is the only thing on this header that says what the session is doing,
  // and on its own it cannot tell a turn that has been on one tool for four minutes from
  // one that has just started. What it is doing rides in the dot's own label.
  const activityLabel = statusActivityWord(status)
  // When the dot is drawn from the subagents, the label names the session's own state
  // first and then them, as the sidebar's does.
  const stateTitle =
    state !== summary.state
      ? `${summary.state} · ${runningSubagentsText(runningSubagentCount)}`
      : activityLabel && activityLabel !== state
        ? `${state} · ${activityLabel}`
        : state
  const isArchived = isArchivedFolder(summary.folderName)

  // Server-registered harness metadata drives the header's logo image and its warm
  // harness-keyed tint (the `--bc-harness` var + `data-harness` attr the bc-header
  // gradient reads). Falls through to the theme accent when the harness isn't registered
  // or has no tint — never a hardcoded color.
  const harnessInfo = harnessMap.get(summary.harness)
  const headerStyle: CSSProperties | undefined = harnessInfo?.tint
    ? ({ ['--bc-harness']: harnessInfo.tint } as CSSProperties)
    : undefined

  return (
    <div className="bc-header" style={headerStyle} data-harness={summary.harness || undefined}>
      <div className={headerRowClass}>
        <StatusDot state={state} title={stateTitle} />

        {/* Both this and the team chips start over for each chat, by their key. Two
            siblings must never share one: on a switch React then keeps the first of
            them in the page for good, and a pill piled up for every chat visited. */}
        <HandoffControl key={`handoff:${id}`} controls={controls} offered={settings.acceptsChanges}>
          <HeaderIdentity
            harness={summary.harness ? { name: summary.harness, info: harnessInfo, basePath } : undefined}
            machine={machine ? { machine, reachable: machineReachable, placement } : undefined}
          />
        </HandoffControl>

        <SessionProjectControl session={summary} placement="row" />

        {/* The sidebar row's mark, so the open session says what it is too. */}
        {isHeraldSession(summary) && (
          <span className="bc-session-herald" role="img" aria-label={HERALD_MARK_LABEL} {...tooltip(HERALD_MARK_LABEL)}>
            {HERALD_MARK}
          </span>
        )}

        <SessionTeamLeadCrumb sessionId={summary.sessionId} onSelectSession={select} />

        <EditableName
          value={summary.displayName || summary.sessionId}
          onSave={(next) => rename(id, next)}
          className={`bc-session-name ${styles.headerName}`}
        />
        <SessionTeamChips key={`team:${id}`} sessionId={summary.sessionId} chatName={summary.displayName || summary.sessionId} onOpenTeam={onOpenTeam} />
        <ContinuesChip lookup={continuations} />

        <SessionPreviewLinks sessionId={summary.sessionId} />

        {/* What the session has used, as one group: the context ring, spend, Compact.

            Spend shows on spend OR a ceiling OR a loaded session, not on spend alone: a
            capped session that has not been billed for anything yet is exactly the
            session whose ceiling is worth reading, and the pop-up is where a ceiling is
            set, which is worth doing before a session has spent anything.

            `autoCompactThresholdTokens` is the harness's own report of where it compacts
            by itself (Claude Code reports one; 0 means none, and draws no notch). Never
            make one up here: a notch from an invented number marks a point where nothing
            happens. */}
        <SessionUsage
          tokens={tokens}
          limit={limit}
          pct={pct}
          autoCompactThresholdTokens={autoCompactThresholdTokens}
          cost={{ totalUsd, totalAcu, includedInSessionId: totalIncludedInSessionId, byModel, bySource: byQuerySource }}
          subscriptionProvider={subscriptionProvider}
          weeklyShare={weeklyShare}
          usdPerAcu={usdPerAcu}
          showCost={totalUsd > 0 || totalAcu > 0 || spendCeiling !== undefined || managed !== null}
          ceiling={spendCeiling}
          ceilingEditor={managed && settings.acceptsChanges ? {
            spendUSD: managed.spendUsd ?? 0,
            maxBudgetUSD: maxBudgetUsd,
            setCeiling,
          } : undefined}
          compact={settings.acceptsChanges && settings.capabilities.has('compact')
            ? { run: () => void controls.compact().catch(() => {}), running: controls.compacting }
            : undefined}
        />

        <SessionControlError error={controls.error} />
        <SessionControlError error={actionErrorSessionId === id ? actionError : null} />

        <div className={`bc-header-right ${styles.headerCluster}`}>
          <ModelChip settings={settings} />
          {viewControls}
          <div className={styles.headerDivider} />
          <button
            className={`${styles.iconButton} ${styles.iconButtonDone}`}
            onClick={() => (isArchived ? unarchive(id) : archive(id))}
            aria-pressed={isArchived}
            aria-label={isArchived ? 'Reopen (unarchive)' : 'Mark done (archive)'}
            {...tooltip(isArchived ? 'Reopen (unarchive)' : 'Mark done (archive)')}
          >
            <LineIcon name={isArchived ? 'reopen' : 'check'} />
          </button>
          <div className="bc-details-wrap" ref={detailsRef}>
            {detailsToggle}
            {detailsOpen && (
              <div
                className={`bc-header-popup ${styles.detailsPanel}`}
                role="dialog"
                aria-label="Session details"
                ref={detailsPanelRef}
                style={detailsPanelStyle}
              >
                {lensSection}

                {/* The row's folder is the usual way to this; it folds away on a narrow
                    header, and this line is there at every width. */}
                <SessionProjectControl session={summary} placement="menu" />

                <SessionTeamMenuSection
                  sessionId={summary.sessionId}
                  chatName={summary.displayName || summary.sessionId}
                  onOpenTeam={onOpenTeam}
                  onDone={() => setDetailsOpenFor(null)}
                />

                {/* Navigation left the row because the sidebar is already a better way to
                    reach another session on a desktop — but it is kept rather than
                    deleted, because it is the only keyboard-reachable prev/next there is. */}
                <div className={styles.detailsSection}>
                  <span className={styles.detailsSectionLabel}>Navigate</span>
                  <div className="bc-nav-arrows">
                    <AddressedButton
                      role="button"
                      href={hasPrev ? sessionAddress(orderedIds[idx - 1]) : null}
                      className="bc-nav-arrow"
                      disabled={!hasPrev}
                      {...tooltip("Previous session")}
                      aria-label="Previous session"
                      onPress={() => hasPrev && select(orderedIds[idx - 1])}
                    >
                      ‹
                    </AddressedButton>
                    <AddressedButton
                      role="button"
                      href={hasNext ? sessionAddress(orderedIds[idx + 1]) : null}
                      className="bc-nav-arrow"
                      disabled={!hasNext}
                      {...tooltip("Next session")}
                      aria-label="Next session"
                      onPress={() => hasNext && select(orderedIds[idx + 1])}
                    >
                      ›
                    </AddressedButton>
                  </div>
                  {machine && <MachineChip machine={machine} reachable={machineReachable} />}
                  {summary.principalId && <StartedAsChip principalId={summary.principalId} />}
                </div>

                <ContinuationsSection lookup={continuations} />
                <PlacementSection lookup={placementLookup} />

                {managed?.harnessConfig?.permissionMode !== undefined && (
                  <div className={styles.detailsSection}>
                    <span className={styles.detailsSectionLabel}>Permissions</span>
                    <PermissionControls
                      harness={summary.harness}
                      mode={managed.harnessConfig.permissionMode}
                      disableNetwork={managed.harnessConfig.disableNetwork === true}
                      custom={managed.harnessConfig.permissionModeCustom}
                      supportedModes={harnessInfo?.supported_permission_modes}
                      supportsDisableNetwork={harnessInfo?.supports_disable_network === true}
                      onChange={(next) =>
                        // Optimistic in the hook; it reverts + rethrows on failure. Swallow
                        // the rejection here so a failed PUT doesn't become an unhandled
                        // rejection — the revert already makes the failure visible. The
                        // promise is RETURNED, not dropped: it is what holds the controls
                        // disabled for the duration of the write.
                        setPermissionState(next).catch(() => {})
                      }
                    />
                  </div>
                )}

                <SessionSettingsPanel settings={settings} controls={controls} />

                {(toolsCapabilityHeld || systemPromptCapabilityHeld) && (
                  <div className={styles.detailsSection}>
                    <span className={styles.detailsSectionLabel}>Inspect</span>
                    {toolsCapabilityHeld && (
                      <button
                        className={`bc-ctrl-btn ${toolsOpen ? 'bc-ctrl-btn-active' : ''}`}
                        onClick={() => setToolsOpen((v) => !v)}
                        aria-pressed={toolsOpen}
                        {...tooltip("Tools, slash commands, sub-agents, skills & MCP servers for this session")}
                      >
                        🧰 Tools
                      </button>
                    )}
                    {systemPromptCapabilityHeld && (
                      <button
                        className="bc-ctrl-btn"
                        onClick={() => setPromptOpen(true)}
                        disabled={!info}
                        {...tooltip(
                          info
                            ? "View this session's system prompt, model & working directory"
                            : 'No session info reported yet'
                        )}
                      >
                        📄 Prompt
                      </button>
                    )}
                  </div>
                )}

                {markdown && <VibeLegendSection />}

                <SessionDetailsPanel summary={summary} detail={managed} totalAcu={totalAcu} usdPerAcu={usdPerAcu} />
              </div>
            )}
          </div>
        </div>
      </div>

      {toolsCapabilityHeld && toolsOpen && (
        <div className={styles.toolsDrawer}>
          {infoLoading ? (
            <div className={`${styles.toolsLoading} bc-delayed-loading-message`}>Loading session tools…</div>
          ) : info ? (
            <ToolsPanel info={toBridgeSessionInfo(info)} />
          ) : (
            <div className={styles.toolsLoading}>
              No tool info reported yet. The harness emits this after its first init.
            </div>
          )}
        </div>
      )}

      {systemPromptCapabilityHeld && promptOpen && info && (
        <SystemPromptModal info={toBridgeSessionInfo(info)} onClose={() => setPromptOpen(false)} />
      )}
    </div>
  )
}

/** The harness and machine sticker as the button that hands the chat off: it says what the
 *  chat runs on, so it is where that is changed. The sticker alone where the session
 *  takes no changes. Keyed by session, so the pop-up never follows the reader into
 *  another chat. */
function HandoffControl({ controls, offered, children }: { controls: SessionControls; offered: boolean; children: ReactNode }) {
  const [open, setOpen] = useState(false)
  const wrapRef = useRef<HTMLSpanElement | null>(null)
  const panelRef = useRef<HTMLDivElement | null>(null)
  useCloseOnOutsideOrEscape(wrapRef, open, () => setOpen(false))
  const heightLeft = useHeightLeftInWindow(panelRef, open)
  const shiftLeft = usePopupKeptInsideHeader(panelRef, open)
  if (!offered) return <>{children}</>
  const label = 'Hand off to another machine, harness or model'
  return (
    <span className={`bc-details-wrap ${styles.handoffWrap}`} ref={wrapRef}>
      <button type="button" className={`bc-header-handoff ${styles.handoffButton}`} onClick={() => setOpen(shown => !shown)}
        aria-expanded={open} aria-haspopup="dialog" aria-label={label}>
        {children}
      </button>
      {open && (
        <div
          className={`bc-header-popup ${styles.detailsPanel} ${styles.handoffPopup}`}
          role="dialog"
          aria-label={label}
          ref={panelRef}
          style={{ maxHeight: heightLeft, transform: shiftLeft !== 0 ? `translateX(${shiftLeft}px)` : undefined }}
        >
          <SessionHandoffPanel controls={controls} takesFocus onDone={() => setOpen(false)} />
        </div>
      )}
    </span>
  )
}

/** The harness and the machine as one sticker: the harness's logo, a hairline, the
 *  machine's emoji and its reachability dot. They were two chips; as one they take
 *  one border and one padding, and the harness tint colors the whole. Either half may
 *  be missing (a harness not registered, an instance with no machine), and the hairline
 *  is drawn only between two halves. Draws nothing with neither. */
function HeaderIdentity({
  harness,
  machine,
}: {
  harness?: { name: string; info: { label?: string; image?: string; emoji?: string } | undefined; basePath: string }
  machine?: { machine: Machine; reachable: boolean | null; placement?: SessionPlacement | null }
}) {
  if (!harness && !machine) return null
  return (
    <span className={`bc-header-identity ${styles.headerIdentity}`}>
      {harness && <HarnessMark harness={harness.name} info={harness.info} basePath={harness.basePath} />}
      {harness && machine && <span className={styles.headerIdentityRule} aria-hidden />}
      {machine && <MachineMark machine={machine.machine} reachable={machine.reachable} placement={machine.placement ?? null} />}
    </span>
  )
}

/** The harness logo on the top bar — image, else emoji, else the short name.
 *
 *  bridge-ui's `bc-harness-chip` already renders image-only when the registry has an
 *  image, which is true for the harnesses in daily use. This keeps that class (and so the
 *  harness tint) but never renders the text label beside it: the label is what made the
 *  chip wide, and the logo alone already answers "which harness is this". The full label
 *  stays on the title. */
function HarnessMark({
  harness,
  info,
  basePath,
}: {
  harness: string
  info: { label?: string; image?: string; emoji?: string } | undefined
  basePath: string
}) {
  const label = info?.label || harness
  return (
    <span className="bc-harness-chip" {...tooltip(label)} aria-label={label}>
      {info?.image ? (
        <img className="bc-harness-chip-img" src={`${basePath}${info.image}`} alt="" />
      ) : info?.emoji ? (
        <span className="bc-harness-chip-emoji" aria-hidden>{info.emoji}</span>
      ) : (
        <span className="bc-harness-chip-label">{label}</span>
      )}
    </span>
  )
}

/** The machine on the top bar, reduced to its emoji and its reachability dot.
 *
 *  The NAME is what moved into the dropdown — it is the widest thing the old chip carried
 *  and the least often needed. The dot did not move, and that is the whole point of this
 *  component existing rather than the chip simply being deleted: it is the only thing on
 *  screen that says the host a session is pinned to has gone away, and a session on a dead
 *  machine that looks exactly like a healthy one is the failure this dot was added to
 *  prevent.
 *
 *  `reachable === null` means unknown — no answer yet, or the status read failed — and is
 *  drawn as its own state rather than folded into "unreachable", because "I could not ask"
 *  and "I asked and it is down" are different facts. */
function MachineMark({ machine, reachable, placement }: { machine: Machine; reachable: boolean | null; placement: SessionPlacement | null }) {
  const away = placement ? placementHomeAway(placement) : null
  const title = [machineTitle(machine, reachable), ...(placement ? placementTooltipLines(placement) : [])].join('\n')
  return (
    <span className={`bc-machine-chip${away ? ' bc-machine-chip-away' : ''}`} {...tooltip(title)}>
      <span className="bc-machine-chip-emoji" aria-hidden>{machine.emoji || '🖥'}</span>
      <span className={`bc-machine-chip-dot ${reachableClass(reachable)}`} aria-hidden />
      {away && <span className="bc-machine-chip-away-mark" aria-label={`away from ${away.repository}'s home, ${away.home}`}>away</span>}
    </span>
  )
}

/** Where the server placed the session and why, in the details menu: the reason, the
 *  repositories it works on with each one's home machine, a warning when it runs away
 *  from the main one's home, and the open chats the placing model took as related. A session the server
 *  recorded no placement for (a fork, a discovered session, one older than placements)
 *  shows nothing; one whose record could not be read says so. */
function PlacementSection({ lookup }: { lookup: SessionPlacementLookup }) {
  if (lookup.state === 'loading' || lookup.state === 'not_recorded') return null
  if (lookup.state === 'failed') {
    return (
      <div className={styles.detailsSection}>
        <span className={styles.detailsSectionLabel}>Placement</span>
        <span className="bc-placement-error">Could not read where it was placed: {lookup.error}</span>
      </div>
    )
  }
  const placement = lookup.placement
  const away = placementHomeAway(placement)
  return (
    <div className={styles.detailsSection}>
      <span className={styles.detailsSectionLabel}>Placement</span>
      <span className="bc-placement-reason">
        {placement.awaiting_first_message ? 'Waiting for the first message to decide. ' : ''}
        {placement.reason}
      </span>
      {away && (
        <span className="bc-placement-away">
          Away from home: {away.repository} lives on {away.home}, so this machine's copy may differ. The agent was told to fetch, work on a branch and push.
        </span>
      )}
      {(placement.repositories ?? []).map(repository => (
        <span key={repository.repo_id} className="bc-placement-repository">
          {repository.name} <span className="bc-placement-dim">home: {repository.home_machine_name}</span>
        </span>
      ))}
      {(placement.related_sessions ?? []).map(related => (
        <span key={related.session_id} className="bc-placement-related">
          <span className="bc-placement-dim">related to</span> <RefChip kind="session" refId={related.session_id} />{' '}
          <span className="bc-placement-dim">on {related.machine_name}</span>
        </span>
      ))}
    </div>
  )
}

/** The full machine chip — emoji, NAME, dot — as shown inside the details dropdown. */
/**
 * Who the session was (or, on a pending pane, will be) started as. The
 * session carries only the principal-store id; the name is resolved live from
 * the shared directory so a rename shows without a copy going stale. A host
 * that proxies no principal-store, or an id the directory does not know,
 * shows the id itself — the chip is a true record either way.
 */
function StartedAsChip({ principalId, pending = false }: { principalId: string; pending?: boolean }) {
  const principals = usePrincipals()
  const principal = principals.byId.get(principalId)
  const name = principal?.display_name ?? principalId
  const detail = principal
    ? `${principal.kind === 'group' ? 'group' : 'person'}${principal.disabled_at ? ', disabled' : ''}`
    : principals.enabled && !principals.loading ? 'not in the directory' : ''
  return (
    <span
      className="bc-started-as"
      data-principal-id={principalId}
      {...tooltip(`${pending ? 'Will be started as' : 'Started as'} ${name} (${principalId})${detail ? ` — ${detail}` : ''}. Its grants decide what the session is offered.`)}
    >
      <span className="bc-started-as-label">{pending ? 'starts as' : 'as'}</span> {name}
    </span>
  )
}

function MachineChip({ machine, reachable }: { machine: Machine; reachable: boolean | null }) {
  return (
    <span className="bc-machine-chip" {...tooltip(machineTitle(machine, reachable))}>
      <span className="bc-machine-chip-emoji" aria-hidden>{machine.emoji || '🖥'}</span>
      <span className="bc-machine-chip-label">{machine.name}</span>
      <span className={`bc-machine-chip-dot ${reachableClass(reachable)}`} aria-hidden />
    </span>
  )
}

function reachableClass(reachable: boolean | null): string {
  if (reachable === null) return 'bc-machine-chip-dot-unknown'
  return reachable ? 'bc-machine-chip-dot-ok' : 'bc-machine-chip-dot-fail'
}

function machineTitle(machine: Machine, reachable: boolean | null): string {
  return [
    `${machine.name}${machine.hostname ? ` (${machine.hostname})` : ''}`,
    `transport: ${machine.transport}`,
    reachable === null ? 'reachability unknown' : reachable ? 'reachable' : 'unreachable',
  ].join('\n')
}

/** Every field the gateway holds about this session, in bridge-ui's SessionDetailsPanel
 *  DOM (`bc-details-list` / `bc-details-row` / `bc-details-mono`) so it inherits the
 *  shared stylesheet.
 *
 *  It reads TWO records, and that split is the point of the whole feature. The sidebar row
 *  (`SessionSummary`) carries the twelve fields the list query returns; the other nine come
 *  from `GET /sessions/{id}`, which chat-core already fetched and cached before this panel
 *  existed. Nothing here widens the list query — a detail is one session at a time, a list
 *  is all of them.
 *
 *  `detail` is null until that lazy fetch lands, so its nine rows read "…" for a moment and
 *  then fill in. That is deliberately distinct from "—": one says the answer has not
 *  arrived, the other says the server holds no value. */
function SessionDetailsPanel({
  summary,
  detail,
  totalAcu,
  usdPerAcu,
}: {
  summary: SessionSummary
  detail: ManagedSessionDetail | null
  totalAcu: number
  usdPerAcu: number
}) {
  const text = (v: string | undefined) => (v && v.length ? v : '—')
  // A field the detail read has not returned yet is unknown, not empty.
  const pending = (v: string | undefined) => (detail ? text(v) : '…')
  const date = (v: string | undefined) => {
    if (!v) return '—'
    const d = new Date(v)
    return Number.isNaN(d.getTime()) ? v : d.toLocaleString()
  }

  const rows: Array<[label: string, value: string, mono?: boolean]> = [
    ['type', text(summary.type)],
    ['purpose', text(summary.purpose)],
    ['origin', pending(detail?.origin)],
    ['folder', text(summary.folderName)],
    ['state', text(summary.state)],
    ['mode', summary.mode || 'events'],
    ['harness', text(summary.harness)],
    ['agent', text(summary.agentId)],
    ['instance', text(summary.instanceId), true],
    ['working dir', pending(detail?.workingDir), true],
    ['session id', text(summary.sessionId), true],
    ['harness session', pending(detail?.harnessSessionId), true],
    // Named for the id it actually holds. The server's own field is `parent_id` and its
    // doc comment says it is neither a session id nor a general parent — it is the fork
    // parent's HARNESS id, fed to `--fork`. Labeling it "parent" beside a row called
    // "session id" invites reading one as the other.
    ['fork parent (harness id)', pending(detail?.forkParentHarnessSessionId), true],
    ['forked from', pending(detail?.forkedFromSessionId), true],
    ['spawned by', pending(detail?.managerSessionId), true],
    ['pid', detail ? (detail.pid ? String(detail.pid) : '—') : '…'],
    // Both money rows read "—" when the field is absent, never "$0.00". A server that
    // predates the spend gate reports no spend at all, and a ceiling of ZERO MEANS NO
    // CEILING — printing a dollar figure for either would invent a measurement.
    [
      'spend',
      detail
        ? detail.spendUsd !== undefined
          ? formatCost(detail.spendUsd)
          : totalAcu > 0
            ? usageCostText(usageCostOf(0, totalAcu, usdPerAcu), true)
            : '—'
        : '…',
    ],
    [
      'ceiling',
      detail ? ((detail.maxBudgetUsd ?? 0) > 0 ? formatCost(detail.maxBudgetUsd!) : '—') : '…',
    ],
    ['created', date(summary.createdAt)],
    ['updated', date(summary.updatedAt)],
  ]

  const { routes } = useBridgeConfig()
  return (
    <dl className="bc-details-list">
      {routes.effectiveConfig && (
        <div className="bc-details-row" key="effective-config">
          <dt>settings</dt>
          <dd><Link to={`${routes.effectiveConfig}?session=${encodeURIComponent(summary.sessionId)}`} {...tooltip("What this session was given, setting by setting, and which layer decided each")}>effective config →</Link></dd>
        </div>
      )}
      {rows.map(([label, value, mono]) => (
        <div className="bc-details-row" key={label}>
          <dt>{label}</dt>
          <dd className={mono ? 'bc-details-mono' : undefined} {...tooltip(value)}>{value}</dd>
        </div>
      ))}
    </dl>
  )
}

/** Canonical permission-mode ordering, mirroring bridge-ui's SessionPermissionMode
 *  (MODE_ORDER) — restrictive → permissive, with the Custom escape hatch last. It orders
 *  the dropdown; it does not decide what goes in it. Which modes a session may actually
 *  take comes from the harness (`supported_permission_modes`), and a mode the harness adds
 *  but this list has not heard of is appended rather than dropped, so a server-side
 *  addition renders without a UI change. */
const PERM_MODE_ORDER: string[] = [
  'block_all',
  'plan',
  'read',
  'ask_all',
  'ask',
  'auto',
  'bypass',
  'custom',
]

const PERM_MODE_LABELS: Record<string, string> = {
  block_all: 'Block All',
  plan: 'Plan',
  read: 'Read',
  ask_all: 'Ask All',
  ask: 'Rules',
  auto: 'Auto Rules',
  bypass: 'Allow All',
  custom: 'Custom…',
}

/** One sentence per mode, from bridge-ui's MODE_TITLES. A permission mode is the one
 *  control here that decides what an agent is allowed to do to the machine, and its label
 *  alone does not say — "Auto Rules" and "Rules" are indistinguishable from four words of
 *  UI. */
const PERM_MODE_TITLES: Record<string, string> = {
  block_all: 'Deny every tool call. Agent sees the deny and can keep reasoning or ask you.',
  plan: 'Only planning tools (Read / Glob / Grep / TodoWrite). No writes, no shell.',
  read: 'Read-only inspection (Read / Glob / Grep / LS / NotebookRead). No writes, no shell.',
  ask_all: 'Skip rules and prompt on every single tool call.',
  ask: 'Default. Use permission rules; prompt only when a rule says ask or no rule matches.',
  auto: 'Auto-allow safe tools (reads + edits + planning); rules for shell / fetch / agent spawns.',
  bypass: 'Allow every tool call. AskUserQuestion still pauses for your answer.',
  custom: 'Raw harness-specific approval / sandbox knobs (advanced).',
}

/** Draw a separator before Custom so the power-user escape hatch reads as apart from the
 *  everyday modes. `<select>` has no real separator element, so it is a disabled option —
 *  every browser honors the disabled state. */
const PERM_MODE_DIVIDER_BEFORE = new Set<string>(['custom'])

/** When a harness advertises no modes at all, offer only the two every harness in the
 *  registry implements. Offering all eight instead would be inventing a capability claim
 *  the harness never made. Same fallback as bridge-ui's SessionPermissionMode. */
const PERM_MODE_UNADVERTISED_FALLBACK: string[] = ['ask', 'bypass']

/** The modes this harness will actually honor, in canonical order.
 *
 *  Offering a mode the harness does not implement is not harmless — the select shows the
 *  user a setting that silently does nothing on the next spawn, and for a permission
 *  control the failure direction is "I chose Block All and it did not block". Only `codex`
 *  advertises `custom`, and only `claude_code` and `codex` advertise `auto`. */
function supportedPermissionModes(supported: string[] | undefined, current: string): string[] {
  const advertised = supported && supported.length > 0 ? supported : PERM_MODE_UNADVERTISED_FALLBACK
  const known = PERM_MODE_ORDER.filter((m) => advertised.includes(m))
  const extras = advertised.filter((m) => !PERM_MODE_ORDER.includes(m))
  const ordered = [...known, ...extras]
  // The session's own mode always stays selectable, even when the harness no longer
  // advertises it — a `<select>` whose value is absent from its options renders blank,
  // which would report the wrong permission mode rather than an unexpected one.
  return ordered.includes(current) ? ordered : [current, ...ordered]
}

/** Which harnesses' Custom mode exposes which raw knobs, keyed by harness name and
 *  mirroring bridge-ui's CUSTOM_PANEL_SCHEMAS. `custom` means "the harness has its own
 *  approval/sandbox vocabulary", and that vocabulary is per-harness — there is no generic
 *  set of values to fall back on, so a harness absent from this map gets no panel even when
 *  it advertises `custom`. Offering it empty selects, or codex's values under another
 *  harness's name, would be inventing a capability claim.
 *
 *  Only `codex` advertises `custom` in the live registry today. */
const PERM_CUSTOM_PANEL_SCHEMAS: Record<
  string,
  { approvalOptions: { value: string; label: string }[]; sandboxOptions: { value: string; label: string }[] }
> = {
  codex: {
    approvalOptions: [
      { value: 'untrusted', label: 'untrusted (escalate on mutation)' },
      { value: 'on-request', label: 'on-request (model decides)' },
      { value: 'never', label: 'never (no codex prompts)' },
    ],
    sandboxOptions: [
      { value: 'read-only', label: 'read-only' },
      { value: 'workspace-write', label: 'workspace-write' },
      { value: 'danger-full-access', label: 'danger-full-access' },
    ],
  },
}

/** Permission controls: the mode select, the sandbox "No network" checkbox, and — in
 *  Custom mode — the harness's raw approval/sandbox knobs. Three affordances, but ONE
 *  persisted state: every change sends all three axes in a single PUT, so a pair of edits
 *  in the same React batch cannot land as two writes where the first is lost.
 *
 *  There is no local mirror of the values. `onChange` patches the store optimistically and
 *  reverts the whole detail on a failed PUT, so the props ARE the optimistic state; a
 *  `useState` copy would be a second source of truth that a revert could not reach. `busy`
 *  only serializes the writes — a second change while one is in flight would snapshot the
 *  first's optimistic value as the thing to revert to. */
function PermissionControls({
  harness,
  mode,
  disableNetwork,
  custom,
  supportedModes,
  supportsDisableNetwork,
  onChange,
}: {
  harness: string
  mode: string
  disableNetwork: boolean
  custom: HarnessConfigCustom | undefined
  supportedModes: string[] | undefined
  supportsDisableNetwork: boolean
  onChange: (state: SessionPermissionState) => Promise<void>
}) {
  const options = useMemo(
    () => supportedPermissionModes(supportedModes, mode),
    [supportedModes, mode],
  )
  const [busy, setBusy] = useState(false)
  const approval = custom?.approval ?? ''
  const sandbox = custom?.sandbox ?? ''
  const customSchema = PERM_CUSTOM_PANEL_SCHEMAS[harness]

  // Send every axis, always — including the ones this change did not touch — so the server
  // never has to merge two half-states. The network gate goes only when the harness
  // supports it: for the other eighteen harnesses the key is not ours to write, and an
  // explicit false would DELETE a value some other path may have set.
  const write = async (next: Partial<SessionPermissionState>) => {
    if (busy) return
    const state: SessionPermissionState = {
      mode: next.mode ?? mode,
      ...(supportsDisableNetwork ? { disableNetwork: next.disableNetwork ?? disableNetwork } : {}),
    }
    // The custom knobs ride along only in Custom mode. Leaving them out on the way to
    // another mode means the server keeps them, so switching to Auto and back does not
    // silently reset a user's approval policy to the default.
    if (state.mode === 'custom') {
      state.permissionModeCustom = {
        approval: next.permissionModeCustom?.approval ?? approval,
        sandbox: next.permissionModeCustom?.sandbox ?? sandbox,
      }
    }
    setBusy(true)
    try {
      await onChange(state)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className={styles.permissionControls}>
      <select
        className="bc-ctrl-select"
        value={mode}
        disabled={busy}
        onChange={(e) => void write({ mode: e.target.value })}
        aria-label="Permission mode"
        {...tooltip([
          `Permission mode: ${mode}${disableNetwork ? ' · network disabled' : ''}`,
          PERM_MODE_TITLES[mode],
        ]
          .filter(Boolean)
          .join('\n')
        )}
      >
        {options.flatMap((m, i) => {
          const option = (
            <option key={m} value={m} title={PERM_MODE_TITLES[m] ?? ''}>
              🔒 {PERM_MODE_LABELS[m] ?? m}
              {disableNetwork ? ' ⛔' : ''}
            </option>
          )
          return PERM_MODE_DIVIDER_BEFORE.has(m) && i > 0
            ? [
                <option key={`__sep_${m}`} disabled value="">
                  ────────
                </option>,
                option,
              ]
            : [option]
        })}
      </select>
      {supportsDisableNetwork && (
        <label
          className={styles.permissionNetwork}
          {...tooltip("Block outbound network access at the sandbox layer. Takes effect on the next session spawn.")}
        >
          <input
            type="checkbox"
            checked={disableNetwork}
            disabled={busy}
            onChange={(e) => void write({ disableNetwork: e.target.checked })}
            aria-label="Disable network access"
          />
          <span>No network</span>
        </label>
      )}
      {mode === 'custom' && customSchema && (
        <div
          className={styles.permissionCustom}
          {...tooltip("Raw harness-specific approval and sandbox knobs.")}
        >
          <select
            className="bc-ctrl-select"
            value={approval}
            disabled={busy}
            onChange={(e) => void write({ permissionModeCustom: { approval: e.target.value } })}
            aria-label="Custom approval policy"
          >
            <option value="">(default)</option>
            {customSchema.approvalOptions.map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </select>
          <select
            className="bc-ctrl-select"
            value={sandbox}
            disabled={busy}
            onChange={(e) => void write({ permissionModeCustom: { sandbox: e.target.value } })}
            aria-label="Custom sandbox mode"
          >
            <option value="">(default)</option>
            {customSchema.sandboxOptions.map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </select>
        </div>
      )}
    </div>
  )
}

/** What each pane's tab says and what it is for. A table rather than branches inside the
 *  map, because the set is closed (`PANE_KEYS`) and TypeScript then refuses a pane added
 *  without an entry for it. The pane's key is also its icon's name (`LineIcon`). */
const PANE_TABS: Record<PaneKey, { label: string; title: string }> = {
  outputs: { label: 'Outputs', title: 'Files, commits, test runs and decisions' },
  turns: { label: 'Turns', title: 'The conversation — one row per message' },
  timeline: { label: 'Timeline', title: 'Timeline — event-granular, turn → task grouped' },
  kanban: { label: 'Cards', title: 'The kanban cards linked to this session' },
  git: { label: 'Git', title: 'The working tree — branch, status, staged and unstaged diffs' },
  attach: { label: 'Terminal', title: 'The session terminal — pty mode only' },
}

type ViewTabsProps = Pick<SessionHeaderProps, 'panesHidden' | 'togglePane' | 'showOnlyPane' | 'paneDrawable'>

/** The panes this session can draw, in tab order. A tab for a pane it cannot draw is a
 *  control that does nothing; it is absent rather than disabled, because "your session
 *  is not in pty mode" is not something a greyed-out tab can say. */
function drawablePanes(paneDrawable: PaneDrawable): PaneKey[] {
  return PANE_KEYS.filter((key) => key !== 'attach' || paneDrawable.attach === true)
}

/** A click shows that pane alone; with Shift, Ctrl or ⌘ it adds the pane beside the
 *  others or takes it away, which is how two panes end up side by side. */
function paneClick(
  event: { shiftKey: boolean; ctrlKey: boolean; metaKey: boolean },
  key: PaneKey,
  { togglePane, showOnlyPane }: Pick<ViewTabsProps, 'togglePane' | 'showOnlyPane'>,
): void {
  if (event.shiftKey || event.ctrlKey || event.metaKey) togglePane(key)
  else showOnlyPane(key)
}

/** The view tabs: one tab per pane this session can draw, each an icon, and the open
 *  ones also their word. The number keys 1–6 do the same as a click (BridgeChat).
 *
 *  A closed tab is an icon alone because five words were the widest thing on the row;
 *  the word of the open view stays so the strip still says where you are, until the
 *  header is too narrow for it too. Every tab keeps its word in its title and its name.
 *
 *  ⚠️ The group keeps the accessible name "Pane visibility" and each tab keeps its pane's
 *  label as its name and `aria-pressed` as its state: the e2e specs and screen readers
 *  both find them that way. */
function ViewTabs({ panesHidden, togglePane, showOnlyPane, paneDrawable }: ViewTabsProps) {
  return (
    <div className={`bc-pane-toggles ${styles.paneTabs}`} role="group" aria-label="Pane visibility">
      {drawablePanes(paneDrawable).map((key, index) => {
        const visible = !panesHidden[key]
        const tab = PANE_TABS[key]
        return (
          <button
            key={key}
            type="button"
            className={styles.paneTab}
            onClick={(event) => paneClick(event, key, { togglePane, showOnlyPane })}
            aria-pressed={visible}
            aria-label={tab.label}
            {...tooltip(`${tab.label}: ${tab.title}\nClick: show only this · Shift-click: ${visible ? 'hide' : 'add beside'} · key ${index + 1}`)}
          >
            <LineIcon name={key} small />
            <span className={styles.paneTabLabel} aria-hidden>{tab.label}</span>
          </button>
        )
      })}
    </div>
  )
}

/** The view tabs folded into one button, for a header too narrow for the strip: the
 *  icon of the view on screen and a caret, opening a list of the same tabs with their
 *  words. `Chat.module.css` shows this in place of `ViewTabs` by the header's width.
 *  A pick does what the tab does, modifier keys included, and closes the list. */
function ViewTabsMenu({ panesHidden, togglePane, showOnlyPane, paneDrawable }: ViewTabsProps) {
  const [open, setOpen] = useState(false)
  const wrapRef = useRef<HTMLSpanElement | null>(null)
  useCloseOnOutsideOrEscape(wrapRef, open, () => setOpen(false))

  const drawable = drawablePanes(paneDrawable)
  const shown = drawable.filter((key) => !panesHidden[key])
  const shownWords = shown.map((key) => PANE_TABS[key].label).join(' and ')
  const name = shown.length ? `Views: ${shownWords} shown` : 'Views: none shown'

  return (
    <span className={`bc-pane-menu ${styles.paneMenu}`} ref={wrapRef}>
      <button
        type="button"
        className={styles.paneMenuToggle}
        onClick={() => setOpen((wasOpen) => !wasOpen)}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-label={name}
        {...tooltip(`${name}. Choose a view`)}
      >
        <LineIcon name={shown[0] ?? drawable[0]} small />
        {shown.length > 1 && <span className={styles.paneMenuCount} aria-hidden>{shown.length}</span>}
        <LineIcon name="caret" small />
      </button>
      {open && (
        <div className={`bc-header-popup ${styles.paneMenuList}`} role="menu" aria-label="Views">
          {drawable.map((key, index) => {
            const visible = !panesHidden[key]
            const tab = PANE_TABS[key]
            return (
              <button
                key={key}
                type="button"
                role="menuitemcheckbox"
                aria-checked={visible}
                className={styles.paneMenuItem}
                {...tooltip(`${tab.title}\nClick: show only this · Shift-click: ${visible ? 'hide' : 'add beside'} · key ${index + 1}`)}
                onClick={(event) => {
                  paneClick(event, key, { togglePane, showOnlyPane })
                  setOpen(false)
                }}
              >
                <LineIcon name={key} small />
                <span>{tab.label}</span>
                <kbd className={styles.paneMenuKey} aria-hidden>{index + 1}</kbd>
              </button>
            )
          })}
        </div>
      )}
    </span>
  )
}
