import { Fragment, memo, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { VList, type VListHandle } from 'virtua'
import {
  useSessionList,
  useActiveSession,
  usePrefetch,
  useFilters,
  useSessionActions,
  useFolders,
  useConnState,
  useSubagentSessions,
  useLoadedSessionsById,
  useSessionsById,
  isRunningState,
  ARCHIVE_FOLDER,
  SEARCH_ONLY_FILTERS,
  useSessionPrincipals,
} from '@kayushkin/chat-core'
import type { SessionSummary } from '@kayushkin/chat-core'
import { sessionStarterOf, starterChipLabel, type SessionStarter } from '../../sessionStarters'
import { HERALD_MARK, HERALD_MARK_LABEL, isHeraldSession } from '../../heraldSessions'
import { useBridgeConfig } from '../../context'
import { useBridgeHarnesses } from '../../useBridgeHarnesses'
import { useBridgeInstances } from '../../useBridgeInstances'
import { useBridgeMachines } from '../../useBridgeMachines'
import { chatProjectAddress, chatSessionAddress, chatTeamAddress, chatWorkGraphAddress } from '../../chatAddresses'
import { AddressedButton } from '../AddressedButton'
import { EditableName } from './EditableName'
import { useSessionAddress } from './useSessionAddress'
import { OrchestratorRow } from './OrchestratorRow'
import { AwaitingReplySidebarSection } from './AwaitingReplySidebarSection'
import { useHomeSession } from './useHomeSession'
import { StatusDot } from './StatusDot'
import { stillRunningText } from './backgroundTaskWords'
import { countRunningSessions, runningSubagentsText, statusDotStateWithSubagents } from './statusWithSubagents'
import {
  isSubagentPutAway,
  showsArchivedSubagentsLine,
  subagentCaret,
  subagentCaretLabel,
  subagentListing,
  subagentsShownUnder,
  type SubagentListing,
} from './sidebarSubagents'
import { showSessionInSidebar, sidebarSessionGroups } from './sidebarSessions'
import { isArchivedFolder } from './bridgeAdapters'
import {
  loadCollapsedFolders,
  loadProjectGroupsToggledByHand,
  loadGroupByProject,
  loadGroupByServer,
  loadHideArchived,
  loadHideSubagents,
  loadOpenSubjectCards,
  loadOpenTeams,
  loadServerTab,
  loadSubjectCardsOn,
  saveCollapsedFolders,
  saveProjectGroupsToggledByHand,
  saveGroupByProject,
  saveGroupByServer,
  saveHideArchived,
  saveHideSubagents,
  saveOpenSubjectCards,
  saveOpenTeams,
  saveServerTab,
  saveSubjectCardsOn,
  THIS_SERVER_TAB_KEY,
} from './sidebarPersistence'
import { useProjectStore } from '../../useProjectStore'
import { useAwaitingReplyToDraw } from '../../useAwaitingReply'
import { useShownOnceKnown } from '../../useShownOnceKnown'
import { useConnectionWaitIsWorthReporting } from './useConnectionWaitIsWorthReporting'
import {
  FINISHED_GROUP_KEY,
  NOT_FILED_GROUP_KEY,
  groupSessionsByProject,
  projectGroupIsFolded,
  projectTree,
  proposedFilingBySession,
  sessionFilingGuesses,
  sessionFilingProposal,
  sessionFilings,
  type SessionFilingProposal,
  type SessionProjectGroup,
} from '../../projects'
import { SessionFilingGuessLine, SessionFilingProposalLine } from './SessionFilingProposal'
import { SessionTeamCard, SessionTeamQuestionLine, SessionTeamUndoLine, TeamMemberPlaceholderRow } from './SessionTeamCard'
import { SubjectCard } from './SubjectCard'
import { useSessionTeams } from '../../useSessionTeams'
import {
  NO_TEAM_CARDS,
  TEAM_DECIDED_IN_SIDEBAR,
  finishedChatsToFold,
  questionBySession,
  teamAnswerSentence,
  teamCards,
  type SessionTeamAnswer,
  type TeamMemberView,
} from '../../sessionTeams'
import {
  CHATS_THAT_MAKE_A_SUBJECT_CARD,
  NO_SUBJECT_CARDS,
  chatOnScreenIn,
  listedChatStanding,
  projectOfSession,
  subjectCardsOf,
  type SubjectCard as SubjectCardOfChats,
  type SubjectCards,
} from '../../subjectCards'
import { SearchFilterFields, SearchHitLine, SearchNotes, searchHitHasLine } from './SidebarSearch'
import { SessionQuestionMarker } from './QuestionMarkers'
import { SidebarGroupHeader } from './SidebarGroupHeader'
import {
  GROUP_HEADER_OWN_CONTROL_ATTRIBUTE,
  groupViewAfterQuestionMarkerClick,
  groupsStillShowingOnlyWaiting,
  hiddenSessionsNote,
} from '../../sidebarGroupHeaders'
import { isAwaitingHumanState, isOperatorSessionType, isSessionAwaitingOperator } from '@kayushkin/chat-core'
import { useSessionsWithOpenOperatorQuestion } from './sessionsWithOpenQuestion'
import NewSessionMenu from './NewSessionMenu'
import { NEW_SESSION_MENU_TOGGLE_ATTRIBUTE, type NewSessionMenuScope } from '../../newSessionMenu'
import type { NewSessionTarget } from './useNewSessionTarget'
import { useLiveTeamSessions } from './useLiveTeamSessions'
import { useSelectSession } from './useSelectSession'
import SignalsInbox from './SignalsInbox'
import { useConnectedServers } from './ConnectedServers'
import {
  ConnectedServerSessionRow,
  ConnectedServerSidebarFeed,
  ConnectedServerTabBody,
  ServerTabStrip,
  connectedServerTab,
  type ConnectedServerListReport,
  type ServerTab,
} from './ConnectedServerSidebar'
import { connectedServerSessionKey, readableConnectionIds, thisServerLabel, type ConnectedServerSessionRef } from '../../serverListings'
import { mergeSessionsNewestFirst, sessionDayHeading, shownServerTab, type MergedSessionEntry } from '../../sidebarServerTabs'
import type { HarnessInfo } from '../../types'
import styles from './Chat.module.css'
import { tooltip } from '../../tooltip'

/** The seven multi-select axes chat-core's FilterState supports. Each axis is a
 *  `string[]` (empty = no filter); `machine` matches SessionSummary.instanceId and is
 *  resolved to a machine display name/emoji for the label only (the filter value stays
 *  the instanceId). `principal` matches who the session was started as, named from the
 *  server's GET /sessions/principals; '' is a session started as no person. */
const AXES = ['harness', 'status', 'type', 'purpose', 'mode', 'machine', 'principal'] as const

/** What a chip row is called above its chips, where the axis name alone would not say. */
const AXIS_LABELS: Partial<Record<Axis, string>> = { principal: 'started by' }
type Axis = (typeof AXES)[number]

/** One selectable chip on a filter axis.
 *
 *  `value` is what the filter actually matches on and is never shown: it is the raw
 *  harness name or the instanceId. `label` is what the user reads, and for the axes
 *  that have server-registered display metadata it is the registered label, so a chip
 *  says the same thing as the session rows below it.
 *
 *  `image` is server-relative (a `HarnessInfo.image`), so rendering it needs the base
 *  path the harness registry was read from — `ChipRow` takes that separately rather
 *  than each option carrying a resolved copy of the same prefix. */
interface ChipOption {
  value: string
  count: number
  label: string
  emoji?: string
  image?: string
}

/** Toggle a value in/out of an axis's selection array. */
function toggle(arr: string[], value: string): string[] {
  return arr.includes(value) ? arr.filter((v) => v !== value) : [...arr, value]
}

/** How close to the bottom of the scroller counts as "at the end", in CSS pixels.
 *  Roughly two session rows, so the next page starts landing before the user hits
 *  the floor rather than after. */
const NEAR_END_PX = 96

/** Shortest gap between two AUTO-loaded pages, in milliseconds. Only throttles the
 *  scroll path; the button is a deliberate act and is never throttled. */
const AUTO_PAGE_COOLDOWN_MS = 1000

/** What the open context menu is pointed at, and where to draw it.
 *
 *  `type` decides the menu's whole contents, so it is part of the state rather than
 *  inferred from the id: a folder and a session can share a name, and reading the id
 *  back to work out what was right-clicked is exactly the name-join that goes wrong
 *  the first time they collide. */
type ContextMenuTarget =
  | { type: 'session'; sessionId: string; x: number; y: number }
  | { type: 'folder'; folder: string; x: number; y: number }

/** Sidebar → SessionList parity: mirrors bridge-ui's SessionList DOM (bc-session-list,
 *  bc-new-session, bc-session-search, bc-inst-filter / bc-class-filter-row chips,
 *  bc-session-item, bc-folder-header) so it inherits the shared stylesheet. A
 *  new-session split control, content search, a collapsible multi-axis chip filter
 *  with live counts, per-row status dot fed the row's own state, inline rename (bridge-ui's
 *  exported EditableName), and folder groups with collapse. Virtualized. All
 *  filtering/sorting/grouping is chat-core's — no transcript re-derivation here.
 *
 *  The loaded set is ONE page deep; older sessions are paged in on scroll-to-end or
 *  from the button at the foot of the list. */
interface SidebarProps {
  /** Where a new chat should be aimed, resolved once by the page (see
   *  `useNewSessionTarget`) and shared with the cold-load bootstrap so the button and
   *  the bootstrap can never target different instances. */
  newTarget: NewSessionTarget
  /** Fold the sidebar down to the vertical strip. The flag itself lives in `Chat` —
   *  collapsing unmounts this component, so a flag held here would go with it. */
  onToggleCollapse: () => void
  /** Called after this list has opened a session — a row, an inbox card, or the
   *  "+ New" button. The minimal (mobile) chrome renders this list inside a slide-over
   *  drawer, which has to close itself once it has been used, and the signals page has
   *  to give the thread pane back to the session the user just asked for.
   *
   *  A callback rather than watching the active id: the active id also changes for a
   *  `?session=` deeplink and for a reference chip inside a transcript, neither of
   *  which this list is involved in. */
  onAfterOpenSession: () => void
  /** Show the signals page in place of the thread (the inbox's "Open all"). */
  onOpenSignalsPage: () => void
  /** Show the work graph in place of the thread (the pinned row under the
   *  Orchestrator's). */
  onOpenWorkGraph: () => void
  /** Whether the work graph is the view on screen, so its row reads as selected. */
  workGraphOpen: boolean
  /** Show the projects view in place of the thread: the landing page for null, or
   *  one project's page. */
  onOpenProjects: (projectId: string | null) => void
  /** Whether the projects view is on screen, so its row reads as selected. */
  projectsOpen: boolean
  /** Show the page of the team a chat leads in place of the thread. */
  onOpenTeam: (leadSessionId: string) => void
  /** The lead whose team page is on screen, or null. */
  openTeamLeadId: string | null
  /** Show a multichat conversation in place of the thread (a Waiting on you row). */
  onOpenConversation: (roomID: string) => void
  /** The conversation on screen, or null, so its row reads as selected. */
  openConversationRoomID: string | null
  /** Show a connected server's session in place of the thread, or a new
   *  session there for a null id (a row or "+" in that server's folder). */
  onOpenConnectedServerSession: (ref: ConnectedServerSessionRef) => void
  /** The connected server's session on screen, or null, so its row reads as
   *  selected and none of this server's does. */
  openConnectedServerSession: ConnectedServerSessionRef | null
}

export default function Sidebar({
  newTarget,
  onToggleCollapse,
  onAfterOpenSession,
  onOpenSignalsPage,
  onOpenWorkGraph,
  workGraphOpen,
  onOpenProjects,
  projectsOpen,
  onOpenTeam,
  openTeamLeadId,
  onOpenConversation,
  openConversationRoomID,
  onOpenConnectedServerSession,
  openConnectedServerSession,
}: SidebarProps) {
  const {
    groups: allGroups,
    loading,
    firstPageSettled,
    facets,
    moreSessions,
    loadingOlderSessions,
    loadOlderSessions,
    orderStampOf,
  } = useSessionList()
  // The durable half of "this session is waiting on you". Session state is the transient
  // half and cannot answer for a session that has since finished — see the hook.
  const { sessionIds: sessionsWithOpenOperatorQuestion } = useSessionsWithOpenOperatorQuestion()
  /** Whether a row should carry the `?`. Only ever for a session that is the operator's
   *  to answer — interactive or herald, by chat-core's one rule; a background session
   *  (autoworker, delegate, scheduled task, system, external) never raises it, by state
   *  or by signal, and its signals are listed in the inbox's Background agents group.
   *
   *  A UNION, and both halves are load-bearing:
   *
   *   - an open QUESTION signal is durable and survives the session finishing, which is
   *     the case session state cannot see;
   *   - `awaiting_permission` mints no signal at all — only `AskUserQuestion` does
   *     (`recordAskUserQuestionSignals`) — so a plain tool approval is visible ONLY in the
   *     state, and dropping the state half would have traded one blind spot for another.
   *
   * `awaiting_user` overlaps both and is harmless in either. */
  const waitingOnOperator = useCallback(
    (session: SessionSummary) =>
      sessionsWithOpenOperatorQuestion.has(session.sessionId) || isSessionAwaitingOperator(session),
    [sessionsWithOpenOperatorQuestion],
  )
  const { id: activeId } = useActiveSession()
  // Not chat-core's bare `select`: opening a row also records the session as its
  // instance's last session, the same as the header's nav arrows. See `useSelectSession`.
  //
  // Wrapped ONCE here rather than at each row: every row already goes through this one
  // binding, so the drawer's close travels with the open by construction and a row added
  // later cannot forget it.
  const selectSession = useSelectSession()
  const select = useCallback((sessionId: string) => {
    selectSession(sessionId)
    onAfterOpenSession()
  }, [selectSession, onAfterOpenSession])
  // The orchestrator's home session, an ordinary chat session opened through the same
  // `select` as any row; the pinned row and the conductor dock both open it.
  const homeSession = useHomeSession(select)
  const prefetch = usePrefetch()
  const { filter, set, searchActive, searchReach, hitBySessionId, searching, searchError, searchTranscripts, deepSearch } = useFilters()
  const { newSession, archive, unarchive, rename, error: actionError } = useSessionActions()
  const {
    folders,
    createFolder,
    deleteFolder,
    renameFolder,
    moveSessionToFolder,
    error: folderError,
  } = useFolders()
  const { instanceMap } = useBridgeInstances()
  const { machineMap } = useBridgeMachines()
  const { harnessMap, basePath } = useBridgeHarnesses()
  // An empty `orchestratorBasePath` means this host proxies no orchestrator, in which
  // case its row is not rendered at all rather than pointed at a guessed path.
  const { orchestratorBasePath, gitActivityBasePath, routes } = useBridgeConfig()
  // Liveness of the session-list stream. `listLoading` only covers the FIRST fetch, so
  // without this an empty list after a dropped stream reads as "you have no sessions".
  // 'open' is the only state in which updates are flowing — see useConnState.
  const connState = useConnState()
  const connected = connState === 'open'
  const connectionWaitIsWorthReporting = useConnectionWaitIsWorthReporting(connected)

  // The servers. With none connected the sidebar is this server's list, as it always
  // was. With one or more, "by server" in the filters picks between a tab per server
  // (this server's first) and one list of every server's sessions, newest first.
  // Both read back in the useState initializer, so the first paint is already right.
  const { servers: connectedServerListings, serversKnown, thisServerName, thisServerNameError, storeOf } = useConnectedServers()
  const showServerChoice = connectedServerListings.length > 0
  const [groupByServer, setGroupByServerState] = useState(loadGroupByServer)
  const toggleGroupByServer = useCallback(() => {
    const next = !groupByServer
    saveGroupByServer(next)
    setGroupByServerState(next)
  }, [groupByServer])
  const [storedServerTab, setStoredServerTab] = useState(loadServerTab)
  const showServerTab = useCallback((key: string) => {
    saveServerTab(key)
    setStoredServerTab(key)
  }, [])
  const shownTab = shownServerTab(
    storedServerTab,
    THIS_SERVER_TAB_KEY,
    connectedServerListings.map((server) => server.connectionId),
  )
  const serverTabsOn = showServerChoice && groupByServer
  const mergedListOn = showServerChoice && !groupByServer
  const shownConnectedServer = serverTabsOn
    ? connectedServerListings.find((server) => server.connectionId === shownTab) ?? null
    : null
  // What each readable connected server's store shows, reported by its feed.
  const [connectedReports, setConnectedReports] = useState<ReadonlyMap<string, ConnectedServerListReport>>(new Map())
  const reportConnectedList = useCallback((connectionId: string, report: ConnectedServerListReport | null) => {
    setConnectedReports((prev) => {
      if (report === null) {
        if (!prev.has(connectionId)) return prev
        const next = new Map(prev)
        next.delete(connectionId)
        return next
      }
      return new Map(prev).set(connectionId, report)
    })
  }, [])
  const readableConnections = useMemo(
    () => readableConnectionIds(connectedServerListings).filter((id) => !!storeOf(id)),
    [connectedServerListings, storeOf],
  )
  const openConnectedServerNewSession = useCallback((connectionId: string) => {
    onOpenConnectedServerSession({ connectionId, sessionId: null })
  }, [onOpenConnectedServerSession])
  /** The New session menu for `scope`. A pick on this server goes through
   *  `newTarget.optsFor`, so the picked harness's saved defaults are merged on
   *  exactly as the bare "+ New" button's are; a pick on a connected server is
   *  started by the menu in that server's own store, and its thread opened. */
  const renderNewSessionMenu = (scope: NewSessionMenuScope) => (
    <NewSessionMenu
      scope={scope}
      onPick={(pick) => {
        // A deliberate pick is what the bare button reads next time.
        if ('placeByFirstMessage' in pick) {
          newTarget.rememberFirstMessagePlacement(pick.harness)
          newSession(newTarget.firstMessageOptsFor(pick.harness))
        } else {
          newTarget.remember(pick.instanceId)
          newSession(newTarget.optsFor(pick.instanceId, pick.harness))
        }
        onAfterOpenSession()
      }}
      onStartedOnConnectedServer={openConnectedServerNewSession}
      onClose={closeNewMenu}
    />
  )

  // The filters are a pop-up under the search box's funnel. Open is not kept: a
  // pop-up that opened itself on every load would sit over the list.
  const [filtersOpen, setFiltersOpen] = useState(false)
  const filtersRef = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!filtersOpen) return
    const closeOnOutside = (event: MouseEvent) => {
      if (filtersRef.current && !filtersRef.current.contains(event.target as Node)) setFiltersOpen(false)
    }
    const closeOnEscape = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setFiltersOpen(false)
    }
    document.addEventListener('mousedown', closeOnOutside)
    document.addEventListener('keydown', closeOnEscape)
    return () => {
      document.removeEventListener('mousedown', closeOnOutside)
      document.removeEventListener('keydown', closeOnEscape)
    }
  }, [filtersOpen])
  const [collapsedFolders, setCollapsedFolders] = useState<Set<string>>(loadCollapsedFolders)

  // "Hide archived" drops the Archive folder before anything reads the list, so the
  // folder view, the project groups and every count agree. Archived is a folder fact
  // (see `isArchivedFolder`), so dropping that folder drops every archived session.
  const [hideArchived, setHideArchivedState] = useState(loadHideArchived)
  const toggleHideArchived = useCallback(() => {
    const next = !hideArchived
    saveHideArchived(next)
    setHideArchivedState(next)
  }, [hideArchived])
  // "Hide sub-agents" leaves out every session another session started: no caret on
  // its parent, no rows under it (`subagentListing`), and none in the list, where a
  // purpose chip would otherwise list them. The parent's status dot still says when
  // some of them work, since that is the parent's own row.
  const [hideSubagents, setHideSubagentsState] = useState(loadHideSubagents)
  const toggleHideSubagents = useCallback(() => {
    const next = !hideSubagents
    saveHideSubagents(next)
    setHideSubagentsState(next)
  }, [hideSubagents])
  // The home session is the pinned row, so the list leaves it out. A search lists it
  // again, and the archived chats too: what was searched for has to be among the
  // results. Null while no pinned row stands for a session, and nothing is left out
  // then.
  const leaveOutArchived = hideArchived && !searchActive
  const sessionDrawnOnlyAsPinnedRow = searchActive ? null : homeSession.sessionId
  const listedGroups = useMemo(
    () => sidebarSessionGroups(allGroups, { hideArchived: leaveOutArchived, hideSubagents }, sessionDrawnOnlyAsPinnedRow),
    [leaveOutArchived, hideSubagents, sessionDrawnOnlyAsPinnedRow, allGroups],
  )
  // Every loaded session, filtered out of the list or not: a session another
  // session started is placed by the session that started it, which a chip may
  // have taken out of `groups`.
  const loadedSessionsById = useLoadedSessionsById()

  // The teams (`sessionTeams.ts`): a chat that runs others is drawn as one card that
  // holds them, in the place of its own row, and a chat whose work is done moves to one
  // folded group at the list's foot. Neither while a search runs: its results are one
  // flat list, best first, and a match must not sit inside a closed card.
  const sessionTeams = useSessionTeams()
  const decideTeam = sessionTeams.decide
  const liveOf = useLiveTeamSessions()
  const cards = useMemo(() => {
    if (searchActive || sessionTeams.teams.length === 0) return NO_TEAM_CARDS
    const listed = new Set(listedGroups.flatMap((g) => g.sessions.map((s) => s.sessionId)))
    return teamCards(sessionTeams.teams, listed, liveOf, { hideArchived, hideSubagents })
  }, [searchActive, sessionTeams.teams, listedGroups, liveOf, hideArchived, hideSubagents])
  const finishedChats = useMemo(
    () =>
      searchActive || mergedListOn
        ? []
        : finishedChatsToFold(listedGroups.flatMap((g) => g.sessions), sessionTeams.finishedSessionIds, cards, activeId, liveOf),
    [searchActive, mergedListOn, listedGroups, sessionTeams.finishedSessionIds, cards, activeId, liveOf],
  )
  // The list without them: each session is one row, so what a card or that group holds
  // is nowhere else.
  const groups = useMemo(() => {
    if (cards.heldSessionIds.size === 0 && finishedChats.length === 0) return listedGroups
    const finishedIds = new Set(finishedChats.map((s) => s.sessionId))
    return listedGroups.flatMap((g) => {
      const sessions = g.sessions.filter((s) => !cards.heldSessionIds.has(s.sessionId) && !finishedIds.has(s.sessionId))
      // A folder with none left is not drawn, unless it was listed empty to begin with.
      return sessions.length > 0 || g.sessions.length === 0 ? [{ ...g, sessions }] : []
    })
  }, [listedGroups, cards, finishedChats])
  const questionOfSession = useMemo(() => questionBySession(sessionTeams.questions), [sessionTeams.questions])
  const teamMemberIds = useMemo(() => [...cards.heldSessionIds], [cards])
  // A member's row is drawn whether or not the loaded page of the list holds it.
  const sessionRowOf = useSessionsById(teamMemberIds)
  const [openTeams, setOpenTeams] = useState<ReadonlySet<string>>(loadOpenTeams)
  useEffect(() => {
    saveOpenTeams(openTeams)
  }, [openTeams])
  const toggleTeam = useCallback((leadSessionId: string) => setOpenTeams((open) => withToggled(open, leadSessionId)), [])
  // The teams whose list of finished members a person turned from how it starts. In
  // memory, as it is a look and not an arrangement.
  const [teamsWithFinishedToggled, setTeamsWithFinishedToggled] = useState<ReadonlySet<string>>(() => new Set())
  const toggleTeamFinished = useCallback((leadSessionId: string) => setTeamsWithFinishedToggled((shown) => withToggled(shown, leadSessionId)), [])
  const [teamDecisionError, setTeamDecisionError] = useState<string | null>(null)
  const decideTeamFromMenu = useCallback(
    (answer: SessionTeamAnswer, chatName: string, leadName: string) => {
      setTeamDecisionError(null)
      decideTeam(answer, TEAM_DECIDED_IN_SIDEBAR, teamAnswerSentence(answer, chatName, leadName)).catch((error: unknown) =>
        setTeamDecisionError(error instanceof Error ? error.message : String(error)),
      )
    },
    [decideTeam],
  )

  // Grouping by project. The toggle and each project group's collapse are read back
  // in the initializer like the folders above. The projects and every filed session
  // come from one shared read (`useProjectStore`: `GET /projects` and
  // `GET /links?entity_type=session`), which the header's filing control refreshes,
  // so a filed session moves groups as soon as project-store has it.
  const projectStore = useProjectStore()
  const [groupByProject, setGroupByProjectState] = useState(loadGroupByProject)
  const toggleGroupByProject = useCallback(() => {
    const next = !groupByProject
    saveGroupByProject(next)
    setGroupByProjectState(next)
  }, [groupByProject])
  // Whether the open chats about one subject are one card (`subjectCards.ts`), in a list
  // that has no project headers, and which cards a person has open.
  const [subjectCardsOn, setSubjectCardsOn] = useState(loadSubjectCardsOn)
  const toggleSubjectCardsOn = useCallback(() => {
    const next = !subjectCardsOn
    saveSubjectCardsOn(next)
    setSubjectCardsOn(next)
  }, [subjectCardsOn])
  const [openSubjectCards, setOpenSubjectCards] = useState<ReadonlySet<string>>(loadOpenSubjectCards)
  useEffect(() => {
    saveOpenSubjectCards(openSubjectCards)
  }, [openSubjectCards])
  const toggleSubjectCard = useCallback((projectId: string) => setOpenSubjectCards((open) => withToggled(open, projectId)), [])
  // The cards whose list of finished chats a person turned from how it starts, as for teams.
  const [subjectsWithFinishedToggled, setSubjectsWithFinishedToggled] = useState<ReadonlySet<string>>(() => new Set())
  const toggleSubjectFinished = useCallback((projectId: string) => setSubjectsWithFinishedToggled((shown) => withToggled(shown, projectId)), [])
  // The list is drawn once what decides its shape has answered: a tab per server above it,
  // the people waiting on a reply, the project each chat is filed under, and the teams.
  // Drawn before, it came as folders, moved down for the tabs, and was then rebuilt as
  // projects. The browser keeps all four from the last page load, so on any but the first
  // this is a matter of reading them back.
  //
  // Before the list's first page there are only the few chats the live stream spoke of,
  // and the page would push those about. That wait has no limit, since there is no list to
  // draw without it, and the limit on the others counts from its end.
  const { known: awaitingReplyKnown } = useAwaitingReplyToDraw()
  const shapeKnown = useShownOnceKnown(
    serversKnown && awaitingReplyKnown && ((!groupByProject && !subjectCardsOn) || !projectStore.enabled || projectStore.loaded)
      && (!sessionTeams.enabled || sessionTeams.loaded),
    firstPageSettled ? 'the list' : null,
  )
  const listShapeKnown = firstPageSettled && shapeKnown
  const [projectGroupsToggledByHand, setProjectGroupsToggledByHand] = useState<Set<string>>(loadProjectGroupsToggledByHand)
  useEffect(() => {
    saveProjectGroupsToggledByHand(projectGroupsToggledByHand)
  }, [projectGroupsToggledByHand])
  const toggleProjectGroupCollapsed = useCallback((key: string) => {
    setProjectGroupsToggledByHand((prev) => {
      const next = new Set(prev)
      if (next.has(key)) next.delete(key)
      else next.add(key)
      return next
    })
  }, [])
  // The chats with nothing to file, whose group starts folded, but never the open one:
  // the chat on screen keeps its row in sight.
  const sessionIdsToPutAway = useMemo(() => {
    if (!activeId || !projectStore.sessionIdsWithNothingToFile.has(activeId)) return projectStore.sessionIdsWithNothingToFile
    const others = new Set(projectStore.sessionIdsWithNothingToFile)
    others.delete(activeId)
    return others
  }, [projectStore.sessionIdsWithNothingToFile, activeId])
  // Null when the list is grouped by folder, or by nothing while it shows results. Until project-store has answered — or
  // when it failed, which the sidebar says in words below the toggle — the list keeps
  // its folders rather than showing every session as "Not filed".
  const projectGroups = useMemo(() => {
    if (searchActive || !groupByProject || !projectStore.enabled || !projectStore.loaded || projectStore.error) return null
    return groupSessionsByProject(
      groups.flatMap((g) => g.sessions),
      projectStore.sessionLinks,
      projectStore.projects,
      sessionIdsToPutAway,
      orderStampOf,
      (sessionId) => loadedSessionsById.get(sessionId),
    )
  }, [searchActive, sessionIdsToPutAway, groupByProject, projectStore.enabled, projectStore.loaded, projectStore.error, projectStore.sessionLinks, projectStore.projects, groups, orderStampOf, loadedSessionsById])
  // Kept apart from the cards they decide: the list changes with every step of every chat,
  // and these only when a chat is filed.
  const projectsById = useMemo(() => new Map(projectStore.projects.map((p) => [p.id, p])), [projectStore.projects])
  const filingsBySession = useMemo(() => sessionFilings(projectStore.sessionLinks), [projectStore.sessionLinks])
  // Where each chat is filed, by name, for the line under a result.
  const projectNameBySession = useMemo(() => {
    return new Map([...filingsBySession].map(([sessionId, links]) => [sessionId, projectsById.get(links[0]?.project_id ?? '')?.name]))
  }, [projectsById, filingsBySession])

  // What the session filer left open, drawn as a line under the chat's row
  // (`SessionFilingProposal.tsx`): in "Not filed", the chats no project covers, with a
  // list to pick from; under a project, the filer's guesses, each with its next pick and
  // a way to say the guess is right. Only on a chat's row in the group the filing is
  // about, and never in the Archive folder, where nobody is sorting.
  const filingProposalBySession = useMemo(() => {
    const proposals = new Map<string, SessionFilingProposal>()
    for (const [sessionId, filing] of proposedFilingBySession(projectStore.proposedFilings)) {
      proposals.set(sessionId, sessionFilingProposal(filing, projectsById))
    }
    return proposals
  }, [projectStore.proposedFilings, projectsById])
  const filingGuessBySession = useMemo(() => {
    return new Map(sessionFilingGuesses(projectStore.sessionLinks, projectsById).map((guess) => [guess.sessionId, guess]))
  }, [projectStore.sessionLinks, projectsById])
  const projectTreeRows = useMemo(() => projectTree(projectStore.projects), [projectStore.projects])
  const decideSessionFiling = projectStore.decideSessionFiling

  // Write on change rather than from inside the toggles. The collapse toggle is a
  // functional `setState` updater, and React may call one of those twice — a save in
  // there would be a side effect in a function that is meant to be pure. An effect
  // keyed on the value is idempotent and stays correct if a second control ever
  // collapses a folder.
  useEffect(() => {
    saveCollapsedFolders(collapsedFolders)
  }, [collapsedFolders])

  const toggleFolderCollapsed = useCallback((folder: string) => {
    setCollapsedFolders((prev) => {
      const next = new Set(prev)
      if (next.has(folder)) next.delete(folder)
      else next.add(folder)
      return next
    })
  }, [])
  // Expand only — what a header's `?` does to a closed group. It is NOT the toggle
  // above: the `?` points at the rows that carry the answerable markers, so it must
  // never close the group that holds them. Returning `prev` unchanged when the group
  // is already open keeps the state identity stable, so nothing re-renders on a no-op.
  const expandFolder = useCallback((folder: string) => {
    setCollapsedFolders((prev) => {
      if (!prev.has(folder)) return prev
      const next = new Set(prev)
      next.delete(folder)
      return next
    })
  }, [])
  const expandProjectGroup = useCallback((key: string) => {
    setProjectGroupsToggledByHand((prev) => {
      if (!projectGroupIsFolded(key, prev)) return prev
      const next = new Set(prev)
      if (!next.delete(key)) next.add(key)
      return next
    })
  }, [])
  // The groups whose `?` is pressed: each shows only its sessions waiting on the
  // operator. Keyed `p:<project group key>` or `f:<folder>`. Kept in memory only, so
  // a reload never opens on a list with rows left out.
  const [groupsShowingOnlyWaiting, setGroupsShowingOnlyWaiting] = useState<ReadonlySet<string>>(() => new Set())
  const setGroupShowsOnlyWaiting = useCallback((groupKey: string, onlyWaiting: boolean) => {
    setGroupsShowingOnlyWaiting((prev) => {
      if (prev.has(groupKey) === onlyWaiting) return prev
      const next = new Set(prev)
      if (onlyWaiting) next.add(groupKey)
      else next.delete(groupKey)
      return next
    })
  }, [])
  // The New session menu under the New button, listing every server.
  const [newMenu, setNewMenu] = useState<{ scope: NewSessionMenuScope; at: 'new-button' } | null>(null)
  const newMenuOpen = newMenu?.at === 'new-button'
  const closeNewMenu = useCallback(() => setNewMenu(null), [])
  const listRef = useRef<VListHandle>(null)

  // Which row's question dropdown is open, by session id — null for none.
  //
  // Held HERE rather than inside each marker, and that is the whole of the "one open at a
  // time" rule: a marker cannot close a sibling it has never heard of, so the id lives
  // where every row can see it and opening one is what closes the other. It is also why
  // the rows stay cheap — see the `rows` memo below.
  const [openQuestionSessionId, setOpenQuestionSessionId] = useState<string | null>(null)
  const toggleQuestionPanel = useCallback((sessionId: string) => {
    setOpenQuestionSessionId((current) => (current === sessionId ? null : sessionId))
  }, [])
  const closeQuestionPanel = useCallback(() => setOpenQuestionSessionId(null), [])

  // The row/folder context menu. One at a time, so opening a second closes the first.
  const [ctxMenu, setCtxMenu] = useState<ContextMenuTarget | null>(null)
  // Which sub-form the open menu is showing, if any. Kept beside `ctxMenu` rather than
  // inside it so closing the menu clears both in one place.
  const [folderForm, setFolderForm] = useState<'new' | 'rename' | null>(null)
  const [folderDraft, setFolderDraft] = useState('')
  const folderInputRef = useRef<HTMLInputElement>(null)

  const closeMenu = useCallback(() => {
    setCtxMenu(null)
    setFolderForm(null)
    setFolderDraft('')
  }, [])

  // Any click outside the menu dismisses it. The menu stops propagation on its own
  // clicks, so its buttons still fire; the listener is only mounted while a menu is
  // open, so the sidebar costs nothing the rest of the time. A right-click fires
  // `contextmenu`, not `click`, which is why opening a second menu from another row
  // does not immediately close it.
  useEffect(() => {
    if (!ctxMenu) return
    window.addEventListener('click', closeMenu)
    return () => window.removeEventListener('click', closeMenu)
  }, [ctxMenu, closeMenu])

  useEffect(() => {
    if (folderForm) folderInputRef.current?.focus()
  }, [folderForm])

  const openSessionMenu = useCallback((e: React.MouseEvent, sessionId: string) => {
    e.preventDefault()
    e.stopPropagation()
    setFolderForm(null)
    setFolderDraft('')
    setCtxMenu({ type: 'session', sessionId, x: e.clientX, y: e.clientY })
  }, [])

  const openFolderMenu = useCallback((e: React.MouseEvent, folder: string) => {
    e.preventDefault()
    e.stopPropagation()
    // The unfoldered bucket is the ABSENCE of a folder, not a folder — there is
    // nothing to rename or delete, so it gets no menu at all.
    if (!folder) return
    setFolderForm(null)
    setFolderDraft('')
    setCtxMenu({ type: 'folder', folder, x: e.clientX, y: e.clientY })
  }, [])

  // Every menu action closes the menu first and then mutates. The mutations are
  // void-returning and optimistic (chat-core reverts and reports through `error`), so
  // there is nothing to await and no reason to hold the menu open over the request.
  const submitFolderForm = useCallback(() => {
    const name = folderDraft.trim()
    if (!name || !ctxMenu) return
    const target = ctxMenu
    closeMenu()
    if (folderForm === 'rename') {
      if (target.type === 'folder') renameFolder(target.folder, name)
      return
    }
    // "+ New folder" on a session row is ONE call: filing a session into a folder that
    // does not exist creates it in the same server transaction. On a folder header
    // there is no session to file, so the folder is created empty.
    if (target.type === 'session') moveSessionToFolder(target.sessionId, name)
    else createFolder(name)
  }, [folderDraft, folderForm, ctxMenu, closeMenu, renameFolder, moveSessionToFolder, createFolder])

  // Infinite scroll: reaching the end of the loaded window pulls the next page. virtua
  // 0.44's VList has no onRangeChange, so the end is measured off the handle rather
  // than off a row index — which is the right measure anyway, since the rows are a
  // flattened mix of folder headers and sessions.
  //
  // chat-core refuses a second page while one is in flight, and that is NOT enough on
  // its own: each page that lands grows the scroller under a cursor still resting at
  // the bottom, so the browser fires another scroll, which pulls another page. Measured
  // in a browser, holding at the foot chain-loaded eleven pages — 1,100 sessions — in
  // 640ms, each with a valid distinct cursor. The whole point of paging is that the
  // client never holds the whole table, so the auto-load is rate-limited to one page
  // per second. The button below has no cooldown: a click is a request, a scroll that
  // the last page caused is not.
  const lastAutoPageAtRef = useRef(0)
  const onScroll = useCallback(
    (offset: number) => {
      const handle = listRef.current
      if (!handle || !moreSessions || loadingOlderSessions) return
      if (handle.scrollSize - (offset + handle.viewportSize) >= NEAR_END_PX) return
      const now = Date.now()
      if (now - lastAutoPageAtRef.current < AUTO_PAGE_COOLDOWN_MS) return
      lastAutoPageAtRef.current = now
      loadOlderSessions()
    },
    [moreSessions, loadingOlderSessions, loadOlderSessions],
  )

  // instanceId → machine display {name, emoji}, resolved through the instance's
  // machine_id. Used for the machine chip labels and the per-row emoji. The FILTER
  // value stays the instanceId — this is presentation only.
  // Who each session was started as, named by the server. A row shows its starter only
  // when this caller can see sessions from more than one: a person who sees only their
  // own would read the same initials on every row.
  const sessionPrincipals = useSessionPrincipals()
  const starters = useMemo(() => {
    const principals = sessionPrincipals.data ?? []
    if (principals.length < 2) return null
    return new Map(principals.map((p) => [p.principalId, sessionStarterOf(p)]))
  }, [sessionPrincipals.data])

  const machineDisplay = useCallback(
    (instanceId: string | undefined): { name: string; emoji?: string } | undefined => {
      if (!instanceId) return undefined
      const machineId = instanceMap.get(instanceId)?.machine_id
      const m = machineId ? machineMap.get(machineId) : undefined
      return { name: m?.name || instanceId, emoji: m?.emoji }
    },
    [instanceMap, machineMap],
  )

  // Per-axis chip options with live counts, sourced from chat-core's cross-axis
  // `facets` (counts over the FULL loaded set, independent of the active filter —
  // fixes the Phase-1 "faceted-within-selection" limitation). The active selection is
  // always kept in the option set so it can be cleared even at count 0. The machine
  // axis's facet keys are instanceId values, resolved to a machine name/emoji label.
  const axisOptions = useMemo(() => {
    const out = {} as Record<Axis, ChipOption[]>
    for (const axis of AXES) {
      if (axis === 'principal') {
        // Every starter the server knows of, with its count over ALL the caller's
        // sessions, not just the loaded window: a person whose sessions are all older
        // than the first page is still a choice, and picking them asks the server.
        const counts = new Map((sessionPrincipals.data ?? []).map((p) => [p.principalId, p]))
        for (const sel of filter.principal) if (!counts.has(sel)) counts.set(sel, { principalId: sel, displayName: '', sessionCount: 0 })
        out.principal = [...counts.values()]
          .map((p): ChipOption => ({ value: p.principalId, count: p.sessionCount, label: starterChipLabel(p) }))
          .sort((a, b) => b.count - a.count || a.label.localeCompare(b.label))
        continue
      }
      const counts: Record<string, number> = { ...facets[axis] }
      for (const sel of filter[axis]) if (!(sel in counts)) counts[sel] = 0
      const opts = Object.entries(counts).map(([value, count]): ChipOption => {
        if (axis === 'machine') {
          const d = machineDisplay(value)
          return { value, count, label: d?.name || value, emoji: d?.emoji }
        }
        if (axis === 'harness') {
          // The facet key is the raw harness name (`claude_code`). Every other surface
          // on this page shows the server's registered label and logo for it, session
          // rows included, so the chip does too — same `harnessMap`, no icon table and
          // no second request. A harness the server has not registered keeps its raw
          // name as the label: that is what the session itself reports, and inventing a
          // prettier one here would be a second source of truth for the same string.
          const info = harnessMap.get(value)
          return {
            value,
            count,
            label: info?.label || value,
            emoji: info?.emoji || undefined,
            image: info?.image,
          }
        }
        return { value, count, label: value }
      })
      opts.sort((a, b) => a.label.localeCompare(b.label))
      out[axis] = opts
    }
    return out
    // `harnessMap` arrives from a poll, so it is empty on the first render and fills in
    // a moment later. Left out of these deps the chips keep the raw ids until something
    // unrelated re-renders them, which is indistinguishable from the bug being unfixed.
  }, [facets, filter, machineDisplay, harnessMap, sessionPrincipals.data])

  const activeFilterCount =
    AXES.reduce((n, a) => n + filter[a].length, 0) + SEARCH_ONLY_FILTERS.filter((axis) => filter[axis] !== '').length
  // The Filters badge also counts "hide archived" and "hide sub-agents", which hide
  // rows like a chip does. `activeFilterCount` stays chips only: "show all" clears
  // exactly those.
  const filterBadgeCount = activeFilterCount + (hideArchived ? 1 : 0) + (hideSubagents ? 1 : 0)
  // Count only the rows the sidebar shows.
  const visibleSessionCount = useMemo(
    () => groups.reduce((n, g) => n + g.sessions.length, 0) + finishedChats.length,
    [groups, finishedChats],
  )
  // Apply the same rules to the merged list and each server's tab count.
  const connectedSessionsShown = useCallback(
    (report: ConnectedServerListReport | undefined): SessionSummary[] => {
      // Projects and repositories are this server's, so with either picked a
      // connected server has no result to show.
      if (!report || filter.project || filter.repository) return []
      return report.sessions.filter(session => showSessionInSidebar(session, { hideArchived: leaveOutArchived, hideSubagents }))
    },
    [filter.project, filter.repository, leaveOutArchived, hideSubagents],
  )
  const serverTabs = useMemo<ServerTab[]>(() => [
    {
      key: THIS_SERVER_TAB_KEY,
      label: thisServerLabel(thisServerName),
      title: thisServerNameError
        ? `This server. Its name could not be read: ${thisServerNameError}`
        : thisServerName
          ? `${thisServerName}, this server`
          : 'This server. It has no name yet: set one in its server settings',
      count: visibleSessionCount,
      blockedWord: null,
    },
    ...connectedServerListings.map((server) => {
      const report = connectedReports.get(server.connectionId)
      return connectedServerTab(server, report ? connectedSessionsShown(report).length : null, !!report)
    }),
  ], [thisServerName, thisServerNameError, visibleSessionCount, connectedServerListings, connectedReports, connectedSessionsShown])
  // The one list: this server's visible sessions and every connected server's,
  // newest first; the results of a search keep each server's own order, best first,
  // this server's before the others'. Null while the tabs, or no connected server, are what is shown.
  const mergedEntries = useMemo<MergedSessionEntry[] | null>(() => {
    if (!mergedListOn) return null
    const entries: MergedSessionEntry[] = groups.flatMap((g) => g.sessions.map((session) => ({ server: 'this' as const, session })))
    for (const server of connectedServerListings) {
      for (const session of connectedSessionsShown(connectedReports.get(server.connectionId))) {
        entries.push({ server: 'connected', connectionId: server.connectionId, serverLabel: server.label, session })
      }
    }
    return searchActive ? entries : mergeSessionsNewestFirst(entries)
  }, [mergedListOn, searchActive, groups, connectedServerListings, connectedReports, connectedSessionsShown])
  const shownConnectedReport = shownConnectedServer ? connectedReports.get(shownConnectedServer.connectionId) : undefined
  // How many rows the view on screen lists: this server's, a connected server's tab,
  // or the one list of every server.
  const listedSessionCount = shownConnectedServer
    ? connectedSessionsShown(shownConnectedReport).length
    : mergedEntries
      ? mergedEntries.length
      : visibleSessionCount
  // Paging. In the one list the button pages every server that has more.
  const mergedReports = mergedListOn ? [...connectedReports.values()] : []
  // A search asks for its results by itself, so there is no older page of them.
  const listHasOlderSessions = !searchActive && (moreSessions || mergedReports.some((r) => r.moreSessions))
  const listLoadingOlderSessions = loadingOlderSessions || mergedReports.some((r) => r.loadingOlderSessions)
  const loadOlderSessionsShown = () => {
    if (moreSessions) loadOlderSessions()
    for (const report of mergedReports) if (report.moreSessions) report.loadOlderSessions()
  }
  // An empty list means two different things and only this tells them apart: with no
  // filter on, nothing has arrived; with one on, everything is filtered out. So the
  // "Connecting…" empty state is gated on it — saying "connecting" over a filter that
  // simply matches nothing would blame the network for the user's own filter.
  const anyFilterActive = activeFilterCount > 0 || searchActive

  // What each visible session spawned.
  //
  // The parent list is every session currently in `groups` — one request for the whole
  // page, which is also what tells the sidebar WHICH rows have children. No count field
  // exists on the wire and none was added: the children come back, and their number is
  // their number.
  //
  // ⚠️ The read is deliberately OUTSIDE the filter. `groups` is chat-core's filtered
  // set and is used here only to decide which parents to ASK about; the children
  // themselves are whatever the server says that parent spawned, so a chip, a search
  // term or the hidden-type default cannot remove one from its parent's list. A list of
  // "what this session spawned" that silently drops three of eight is worse than none.
  // What does leave a child out is said on the caret: it is archived and put away, or
  // "hide archived" or "hide sub-agents" is on (`sidebarSubagents.ts`).
  // The pinned row's session is asked about too: its children are drawn under it.
  const sessionIdsOnScreen = useMemo(() => {
    const listed = [...groups.flatMap((g) => g.sessions), ...finishedChats].map((s) => s.sessionId)
    return [...listed, ...teamMemberIds, ...(sessionDrawnOnlyAsPinnedRow === null ? [] : [sessionDrawnOnlyAsPinnedRow])]
  }, [groups, finishedChats, teamMemberIds, sessionDrawnOnlyAsPinnedRow])
  // And what the sub-agents on screen started in turn: each level is known once the one
  // above it has answered, so the ids to ask about grow by a level at a time.
  const [subagentIdsOnScreen, setSubagentIdsOnScreen] = useState<readonly string[]>([])
  const subagentsOf = useSubagentSessions(
    useMemo(() => [...sessionIdsOnScreen, ...subagentIdsOnScreen], [sessionIdsOnScreen, subagentIdsOnScreen]),
  )

  // Which parents are showing their children. In memory, not persisted: unlike a
  // collapsed folder — which is how the user has arranged their workspace — this is
  // transient exploration, and a tree that reopened itself on every load would fight
  // the reason the rows are collapsed in the first place.
  const [expandedSubagentParents, setExpandedSubagentParents] = useState<ReadonlySet<string>>(
    () => new Set(),
  )
  const toggleSubagents = useCallback((sessionId: string) => {
    setExpandedSubagentParents((previous) => {
      const next = new Set(previous)
      if (next.has(sessionId)) next.delete(sessionId)
      else next.add(sessionId)
      return next
    })
  }, [])
  useEffect(() => {
    const shown = subagentsShownUnder(sessionIdsOnScreen, expandedSubagentParents, subagentsOf)
    setSubagentIdsOnScreen((known) => (known.join() === shown.join() ? known : shown))
  }, [sessionIdsOnScreen, expandedSubagentParents, subagentsOf])
  // What is drawn under a session's caret: the sessions it started, but for those a
  // team's card holds, which have a row there.
  const listingUnder = useCallback(
    (sessionId: string): SubagentListing =>
      subagentListing(
        subagentsOf(sessionId).filter((child) => !cards.heldSessionIds.has(child.sessionId)),
        { hideArchived, hideSubagents },
      ),
    [subagentsOf, cards, hideArchived, hideSubagents],
  )
  // The open chats about one subject, as one card in the place of the newest. Each list
  // that is drawn has its own: a folder's chats stay in that folder, and the one list of
  // every server has one set, of this server's chats, whose projects are the ones read.
  // None where project headers already say it, in the Archive folder, or over a search.
  const subjectCardsByList = useMemo<ReadonlyMap<string, SubjectCards>>(() => {
    if (!subjectCardsOn || searchActive || projectGroups || !projectStore.enabled || !projectStore.loaded) return new Map()
    const projectOf = projectOfSession(filingsBySession, projectsById, (sessionId) => loadedSessionsById.get(sessionId))
    const judgedFinished = new Set(sessionTeams.finishedSessionIds)
    const standingOf = (session: SessionSummary) =>
      listedChatStanding(liveOf(session.sessionId), {
        helpersWorking: countRunningSessions(subagentsOf(session.sessionId)) > 0,
        // The chat on screen is never folded away as finished.
        judgedFinished: judgedFinished.has(session.sessionId) && session.sessionId !== activeId,
        team: cards.byLead.get(session.sessionId),
      })
    const cardsIn = (sessions: readonly SessionSummary[]) =>
      subjectCardsOf(sessions.filter((s) => !isArchivedFolder(s.folderName)), projectsById, projectOf, standingOf)
    if (mergedEntries) {
      return new Map([[ONE_LIST_KEY, cardsIn(mergedEntries.flatMap((entry) => (entry.server === 'this' ? [entry.session] : [])))]])
    }
    return new Map(groups.map((g) => [`f:${g.folder}`, cardsIn(g.sessions)]))
  }, [subjectCardsOn, searchActive, projectGroups, projectStore.enabled, projectStore.loaded, projectsById, filingsBySession, loadedSessionsById, sessionTeams.finishedSessionIds, liveOf, subagentsOf, activeId, cards, mergedEntries, groups])
  // Which open parents also show the sub-agents put away behind their "N archived"
  // line. In memory for the same reason.
  const [parentsShowingArchivedSubagents, setParentsShowingArchivedSubagents] = useState<ReadonlySet<string>>(
    () => new Set(),
  )
  const toggleArchivedSubagents = useCallback((sessionId: string) => {
    setParentsShowingArchivedSubagents((previous) => {
      const next = new Set(previous)
      if (next.has(sessionId)) next.delete(sessionId)
      else next.add(sessionId)
      return next
    })
  }, [])

  // Each group's sessions that wait on the operator, under the key its `?` is kept
  // by. A header's `?` count, the rows a pressed `?` leaves and the pruning below
  // all read this one list, so they cannot disagree.
  //
  // It holds the sessions the list has loaded and the filters let through, the same
  // population as the header's own count. A waiting session on an older page is not
  // here, by choice: the cross-session signals read knows about it, and showing
  // those is the inbox's job. An archived session never counts, so the Archive
  // folder's header carries no `?`: archiving a session is how the operator says
  // they will not go on with it.
  //
  // A lead counts when any member of its team waits: the card is the row there is.
  const waitingSessionsByGroup = useMemo(() => {
    const waits = (session: SessionSummary): boolean =>
      waitingOnOperator(session) || !!cards.byLead.get(session.sessionId)?.views.some((view) => view.standing === 'waiting')
    const byGroup = new Map<string, SessionSummary[]>()
    if (projectGroups) {
      for (const pg of projectGroups) {
        byGroup.set(
          `p:${pg.key}`,
          pg.sessions.filter((s) => !isArchivedFolder(s.folderName) && waits(s)),
        )
      }
      return byGroup
    }
    for (const g of groups) {
      byGroup.set(`f:${g.folder}`, isArchivedFolder(g.folder) ? [] : g.sessions.filter(waits))
    }
    return byGroup
  }, [projectGroups, groups, cards, waitingOnOperator])
  // A group with nothing left waiting loses its filter, rather than keep it and
  // leave rows out by itself the next time a question arrives there.
  useEffect(() => {
    setGroupsShowingOnlyWaiting((filteredGroupKeys) =>
      groupsStillShowingOnlyWaiting(filteredGroupKeys, (groupKey) => waitingSessionsByGroup.get(groupKey)?.length ?? 0),
    )
  }, [waitingSessionsByGroup])

  /** What every row of this list is given, wherever it stands: in the list, in a
   *  team's card or under the session that started it. */
  const sharedRowProps = useCallback(
    (session: SessionSummary) => ({
      session,
      harnessInfo: harnessMap.get(session.harness),
      basePath,
      displayState: session.state,
      hasOpenOperatorQuestion: sessionsWithOpenOperatorQuestion.has(session.sessionId),
      active: !workGraphOpen && !projectsOpen && !openTeamLeadId && !openConnectedServerSession && session.sessionId === activeId,
      // Only the row whose panel is open, and the one that just closed, see this prop
      // change: every other row's props are identical and `SessionRow`'s `memo` bails
      // out. Rebuilding the rows is cheap; re-rendering hundreds of them would not be.
      questionOpen: session.sessionId === openQuestionSessionId,
      onSelect: select,
      onPrefetch: prefetch,
      onArchive: archive,
      onUnarchive: unarchive,
      onRename: rename,
      onContextMenu: openSessionMenu,
      onToggleQuestion: toggleQuestionPanel,
      onDismissQuestion: closeQuestionPanel,
    }),
    [
      activeId,
      archive,
      basePath,
      closeQuestionPanel,
      harnessMap,
      openConnectedServerSession,
      openQuestionSessionId,
      openSessionMenu,
      openTeamLeadId,
      prefetch,
      projectsOpen,
      rename,
      select,
      sessionsWithOpenOperatorQuestion,
      toggleQuestionPanel,
      unarchive,
      workGraphOpen,
    ],
  )
  /** What a row's caret is given: how many sessions open under it, and whether they do. */
  const caretProps = useCallback(
    (sessionId: string, listing: SubagentListing) => {
      const caret = subagentCaret(listing)
      return {
        subagentCount: caret.count,
        subagentsOnlyArchived: caret.onlyArchived,
        subagentCaretLabel: caret.count > 0 ? subagentCaretLabel(listing) : '',
        // Counted over every sub-agent, listed or not: the dot is this row's own.
        runningSubagentCount: countRunningSessions(subagentsOf(sessionId)),
        subagentsExpanded: expandedSubagentParents.has(sessionId),
        onToggleSubagents: toggleSubagents,
      }
    },
    [subagentsOf, expandedSubagentParents, toggleSubagents],
  )

  // The sessions a session started, drawn under its row when its caret is open, and
  // under each of those what it started in turn.
  //
  // ⚠️ These come from `subagentsOf`, NOT from `groups`, and that is the whole
  // point rather than a shortcut. `groups` is chat-core's FILTERED set, so a
  // child excluded by a chip, by the search box or by the hidden-type default
  // would silently vanish from its parent's list — and a list of "what this
  // session spawned" that quietly drops three of eight is worse than none. Being
  // a separate read is what makes them immune to all of it.
  //
  // They are full `SessionRow`s: the same component, the same click-to-open, the
  // same status dot. A child that ALSO appears in the flat list therefore appears
  // twice, which is intended — the nested one is a copy, and pulling it out of the
  // main list would mean expanding a caret changed what the list above showed.
  const subagentRowsUnder = useCallback(
    (parentId: string, parentName: string, listing: SubagentListing, keyPrefix: string, depth = 1): React.ReactNode[] => {
      if (!expandedSubagentParents.has(parentId)) return []
      const rowsOf = (child: SessionSummary): React.ReactNode[] => {
        const childListing = listingUnder(child.sessionId)
        return [
          <SessionRow
            // Prefixed with the parent, because the same session can be BOTH a row
            // in the flat list and a row under its parent — and these go into ONE
            // flat array of siblings, so the bare session id would appear twice as a
            // key.
            //
            // ⚠️ Measured, not assumed: swapping this for the bare id does NOT drop
            // a row, and the spec beside this stays green with it. React's
            // production build renders both and only warns in development, so a
            // duplicate key here is undefined reconciliation behavior rather than a
            // visible break — the kind that surfaces later as row state attaching to
            // the wrong row. Scoped because it is right, not because a test caught
            // it; do not read the green spec as proof this line is load-bearing.
            key={`${keyPrefix}sub:${parentId}:${child.sessionId}`}
            // The child's own state. `useSubagentSessions` already hands back the
            // store's copy of a child where the store holds one, so this is the
            // row the list stream keeps current, not the point-in-time fetch.
            {...sharedRowProps(child)}
            {...caretProps(child.sessionId, childListing)}
            depth={depth}
          />,
          ...subagentRowsUnder(child.sessionId, child.displayName || child.sessionId, childListing, keyPrefix, depth + 1),
        ]
      }
      // A parent whose every sub-agent is archived lists them straight under its
      // caret, which says they are archived ones.
      if (subagentCaret(listing).onlyArchived) return listing.archived.flatMap(rowsOf)
      const rows = listing.listed.flatMap(rowsOf)
      // The sub-agents put away: one line saying how many, which opens them in place.
      if (!showsArchivedSubagentsLine(listing)) return rows
      const archivedShown = parentsShowingArchivedSubagents.has(parentId)
      const archivedCount = listing.archived.length
      rows.push(
        <button
          key={`${keyPrefix}sub-archived:${parentId}`}
          type="button"
          className={styles.subagentArchivedLine}
          style={subagentDepthStyle(depth)}
          aria-expanded={archivedShown}
          aria-label={`${archivedShown ? 'Hide' : 'Show'} the ${archivedCount} archived ${archivedCount === 1 ? 'sub-agent' : 'sub-agents'} of ${parentName}`}
          onClick={() => toggleArchivedSubagents(parentId)}
        >
          <span aria-hidden>{archivedShown ? '▾' : '▸'}</span>
          {archivedCount} archived
        </button>,
      )
      if (archivedShown) rows.push(...listing.archived.flatMap(rowsOf))
      return rows
    },
    [caretProps, expandedSubagentParents, listingUnder, parentsShowingArchivedSubagents, sharedRowProps, toggleArchivedSubagents],
  )

  // What the pinned row's session spawned. The list has no row to hang these on, so
  // they open under the pinned row, by the caret state every parent shares.
  const pinnedRowSubagents =
    sessionDrawnOnlyAsPinnedRow === null
      ? null
      : listingUnder(sessionDrawnOnlyAsPinnedRow)

  // Rows: folder headers (collapsible) + session rows. All filtering (incl. the
  // machine axis) is chat-core's now — `groups` already reflect it. Flattened into
  // one virtualized list.
  const rows = useMemo(() => {
    const out: React.ReactNode[] = []
    // What a click on a group header's `?` does: open a closed group, and turn its
    // filter on or off, as `groupViewAfterQuestionMarkerClick` says.
    const questionMarkerClickOn =
      (groupKey: string, collapsed: boolean, onlyWaiting: boolean, expand: () => void) => (): void => {
        const next = groupViewAfterQuestionMarkerClick({ collapsed, onlyWaiting })
        if (collapsed && !next.collapsed) expand()
        setGroupShowsOnlyWaiting(groupKey, next.onlyWaiting)
      }
    // The line under a filtered group's rows. It names what the filter left out and
    // is the way back to every row, so a group never reads as smaller than it is.
    const pushHiddenSessionsNote = (key: string, groupKey: string, sessionCount: number, waitingCount: number): void => {
      if (sessionCount === waitingCount) return
      out.push(
        <button
          key={key}
          type="button"
          className={styles.groupHiddenSessionsNote}
          onClick={() => setGroupShowsOnlyWaiting(groupKey, false)}
        >
          {hiddenSessionsNote(sessionCount, waitingCount)}
        </button>,
      )
    }
    // A session's row, and under it the sessions it spawned when its caret is open.
    // `keyPrefix` scopes the keys: grouped by project, one session can sit under two
    // projects, and every row goes into ONE flat array of siblings.
    const sessionRows = (s: SessionSummary, keyPrefix: string, projectGroup: SessionProjectGroup | null): React.ReactNode[] => {
      const rows: React.ReactNode[] = []
      const listing = listingUnder(s.sessionId)
      const name = s.displayName || s.sessionId
      const hit = hitBySessionId?.get(s.sessionId)
      const hitProjectName = projectNameBySession.get(s.sessionId)
      rows.push(
        <SessionRow
          key={`${keyPrefix}${s.sessionId}`}
          {...sharedRowProps(s)}
          {...caretProps(s.sessionId, listing)}
          searchHitBelow={hit !== undefined && searchHitHasLine(hit, hitProjectName)}
          starter={starters ? starters.get(s.principalId) ?? sessionStarterOf({ principalId: s.principalId, displayName: '' }) : undefined}
        />,
      )
      if (hit) rows.push(<SearchHitLine key={`${keyPrefix}${s.sessionId}:hit`} hit={hit} projectName={hitProjectName} />)
      // What the filer left open about this chat, as a line of its own under the row: a
      // row is one grid line of four columns, and buttons do not nest.
      const asksAboutFiling = projectGroup !== null && s.folderName !== ARCHIVE_FOLDER
      const filingProposal =
        asksAboutFiling && projectGroup.key === NOT_FILED_GROUP_KEY ? filingProposalBySession.get(s.sessionId) : undefined
      const filingGuess = asksAboutFiling ? filingGuessBySession.get(s.sessionId) : undefined
      const underSharedHeader = projectGroup?.sharedBy.some((p) => p.id === filingGuess?.project.id) ?? false
      if (filingGuess && (filingGuess.project.id === projectGroup?.key || underSharedHeader)) {
        rows.push(
          <SessionFilingGuessLine
            key={`${keyPrefix}${s.sessionId}:filing-guess`}
            guess={filingGuess}
            namesItsProject={underSharedHeader}
            sessionName={name}
            projectTreeRows={projectTreeRows}
            decide={decideSessionFiling}
          />,
        )
      }
      if (filingProposal) {
        rows.push(
          <SessionFilingProposalLine
            key={`${keyPrefix}${s.sessionId}:filing-proposal`}
            proposal={filingProposal}
            sessionName={name}
            projectTreeRows={projectTreeRows}
            decide={decideSessionFiling}
          />,
        )
      }
      const teamQuestion = searchActive || s.folderName === ARCHIVE_FOLDER ? undefined : questionOfSession.get(s.sessionId)
      if (teamQuestion) {
        rows.push(
          <SessionTeamQuestionLine
            key={`${keyPrefix}${s.sessionId}:team-question`}
            question={teamQuestion}
            chatName={name}
            decide={decideTeam}
          />,
        )
      }
      rows.push(...subagentRowsUnder(s.sessionId, name, listing, keyPrefix))
      return rows
    }
    // A member of a team, inside its lead's card: its own row, and its helpers under it.
    const teamMemberRows = (view: TeamMemberView, keyPrefix: string): React.ReactNode => {
      const { member, name } = view
      const session = sessionRowOf(member.session_id)
      if (!session) {
        return (
          <TeamMemberPlaceholderRow
            key={member.session_id}
            member={member}
            name={name}
            address={chatSessionAddress(routes.chat, member.session_id)}
            onSelect={select}
          />
        )
      }
      const listing = listingUnder(member.session_id)
      return (
        <Fragment key={member.session_id}>
          <SessionRow
            {...sharedRowProps(session)}
            {...caretProps(member.session_id, listing)}
            memberName={name}
            hoverLabel={member.doing_now ? `${name}: ${member.doing_now}` : name}
          />
          {subagentRowsUnder(member.session_id, name, listing, keyPrefix)}
        </Fragment>
      )
    }
    // A session's place in the list: its row, or its team's card.
    const sessionOrTeam = (s: SessionSummary, keyPrefix: string, projectGroup: SessionProjectGroup | null = null): React.ReactNode[] => {
      const rows = sessionRows(s, keyPrefix, projectGroup)
      const card = cards.byLead.get(s.sessionId)
      if (!card) return rows
      return [
        <SessionTeamCard
          key={`${keyPrefix}team:${s.sessionId}`}
          card={card}
          open={openTeams.has(s.sessionId)}
          finishedToggled={teamsWithFinishedToggled.has(s.sessionId)}
          openSessionId={activeId}
          pageAddress={chatTeamAddress(routes.chat, s.sessionId)}
          pageOpen={openTeamLeadId === s.sessionId}
          leadRows={rows}
          memberRows={(view) => teamMemberRows(view, `${keyPrefix}team:${s.sessionId}:`)}
          onToggle={() => toggleTeam(s.sessionId)}
          onToggleFinished={() => toggleTeamFinished(s.sessionId)}
          onOpenPage={() => onOpenTeam(s.sessionId)}
        />,
      ]
    }
    const pushSessionRows = (s: SessionSummary, keyPrefix: string, projectGroup: SessionProjectGroup | null = null): void => {
      out.push(...sessionOrTeam(s, keyPrefix, projectGroup))
    }
    // The card of the chats about one subject, in the place of the first of them.
    const pushSubjectCard = (card: SubjectCardOfChats, keyPrefix: string): void => {
      const { subject } = card
      out.push(
        <SubjectCard
          key={`${keyPrefix}subject:${subject.id}`}
          card={card}
          projects={projectStore.projects}
          open={openSubjectCards.has(subject.id)}
          finishedToggled={subjectsWithFinishedToggled.has(subject.id)}
          chatsOnScreen={chatOnScreenIn(card, activeId, (sessionId) => cards.byLead.get(sessionId))}
          pageAddress={chatProjectAddress(routes.chat, subject.id)}
          chatRows={({ session }) => (
            <Fragment key={session.sessionId}>{sessionOrTeam(session, `${keyPrefix}subject:${subject.id}:`)}</Fragment>
          )}
          onToggle={() => toggleSubjectCard(subject.id)}
          onToggleFinished={() => toggleSubjectFinished(subject.id)}
          onOpenPage={() => onOpenProjects(subject.id)}
        />,
      )
    }
    // The chats whose work is done, folded at the list's foot until a person opens them.
    const pushFinishedChats = (): void => {
      if (finishedChats.length === 0) return
      const collapsed = projectGroupIsFolded(FINISHED_GROUP_KEY, projectGroupsToggledByHand)
      const count = finishedChats.length
      out.push(
        <SidebarGroupHeader
          key={`p:${FINISHED_GROUP_KEY}`}
          label="Finished"
          icon="✓"
          hoverLabel="Chats whose work is done and that nobody has written in since. Writing in one brings it back to its place."
          collapsed={collapsed}
          sessionCount={count}
          waitingCount={0}
          onlyWaiting={false}
          onToggleCollapsed={() => toggleProjectGroupCollapsed(FINISHED_GROUP_KEY)}
          onQuestionMarkerClick={() => {}}
        >
          <button
            type="button"
            className={`bc-finished-put-away ${styles.finishedPutAway}`}
            {...{ [GROUP_HEADER_OWN_CONTROL_ATTRIBUTE]: '' }}
            {...tooltip(`Put ${count === 1 ? 'it' : `all ${count}`} in Archive. Nothing is deleted`)}
            aria-label={`Put the ${count} finished ${count === 1 ? 'chat' : 'chats'} in Archive`}
            onClick={() => finishedChats.forEach((s) => archive(s.sessionId))}
          >
            put away
          </button>
        </SidebarGroupHeader>,
      )
      if (!collapsed) for (const s of finishedChats) pushSessionRows(s, `p:${FINISHED_GROUP_KEY}:`)
    }

    // The one list of every server: a heading per local day (none over the results of
    // a search, which are not in the order of days), this server's rows as they always
    // are, and a connected server's rows tagged with its name.
    if (mergedEntries) {
      const now = new Date()
      let day: string | null = null
      const subjectCards = subjectCardsByList.get(ONE_LIST_KEY) ?? NO_SUBJECT_CARDS
      for (const entry of mergedEntries) {
        const card = entry.server === 'this' ? subjectCards.byFirstSessionId.get(entry.session.sessionId) : undefined
        // In a card further up, so neither a row nor a reason for a day's heading.
        if (entry.server === 'this' && !card && subjectCards.heldSessionIds.has(entry.session.sessionId)) continue
        const heading = sessionDayHeading(entry.session.updatedAt, now)
        if (heading !== day && !searchActive) {
          day = heading
          out.push(
            <div key={`d:${heading}`} className="bc-session-day-heading">
              {heading}
            </div>,
          )
        }
        if (entry.server === 'this') {
          if (card) pushSubjectCard(card, 'm:')
          else pushSessionRows(entry.session, 'm:')
          continue
        }
        out.push(
          <ConnectedServerSessionRow
            key={connectedServerSessionKey(entry.connectionId, entry.session.sessionId)}
            connectionId={entry.connectionId}
            serverName={entry.serverLabel}
            session={entry.session}
            active={openConnectedServerSession?.connectionId === entry.connectionId && openConnectedServerSession.sessionId === entry.session.sessionId}
            onOpen={onOpenConnectedServerSession}
            serverLabel={entry.serverLabel}
          />,
        )
      }
      return out
    }

    if (searchActive) {
      for (const g of groups) for (const s of g.sessions) pushSessionRows(s, 's:')
      return out
    }

    if (projectGroups) {
      for (const pg of projectGroups) {
        const groupKey = `p:${pg.key}`
        const collapsed = projectGroupIsFolded(pg.key, projectGroupsToggledByHand)
        const pathName = pg.parentPathName ? `${pg.parentPathName} › ${pg.name}` : pg.name
        const waitingSessions = waitingSessionsByGroup.get(groupKey) ?? []
        const onlyWaiting = waitingSessions.length > 0 && groupsShowingOnlyWaiting.has(groupKey)
        out.push(
          <SidebarGroupHeader
            key={groupKey}
            label={pg.name}
            besideLabel={pg.sharedBy.length > 0 ? pg.sharedBy.map((p) => p.name).join(', ') : pg.parentPathName}
            icon={pg.project ? '▦' : pg.key === NOT_FILED_GROUP_KEY ? '·' : '◦'}
            hoverLabel={pg.description}
            projectId={pg.project?.id}
            collapsed={collapsed}
            sessionCount={pg.sessions.length}
            waitingCount={waitingSessions.length}
            onlyWaiting={onlyWaiting}
            onToggleCollapsed={() => toggleProjectGroupCollapsed(pg.key)}
            onQuestionMarkerClick={questionMarkerClickOn(groupKey, collapsed, onlyWaiting, () => expandProjectGroup(pg.key))}
          >
            {pg.project && (
              <AddressedButton
                href={chatProjectAddress(routes.chat, pg.project.id)}
                className={styles.projectGroupOpen}
                onPress={() => onOpenProjects(pg.project?.id ?? null)}
                {...tooltip(`Open ${pathName}`)}
                {...{ [GROUP_HEADER_OWN_CONTROL_ATTRIBUTE]: '' }}
                aria-label={`Open project ${pathName}`}
              >
                ↗
              </AddressedButton>
            )}
          </SidebarGroupHeader>,
        )
        if (collapsed) continue
        for (const s of onlyWaiting ? waitingSessions : pg.sessions) {
          pushSessionRows(s, `p:${pg.key}:`, pg)
        }
        if (onlyWaiting) pushHiddenSessionsNote(`pn:${pg.key}`, groupKey, pg.sessions.length, waitingSessions.length)
      }
      pushFinishedChats()
      return out
    }

    for (const g of groups) {
      const sessions = g.sessions
      // The collapse key is the real folder name — '' for the unfoldered bucket — while
      // 'active' is only its label. Keying by the label would make a server folder
      // actually named "active" collapse the unfoldered sessions along with it.
      const folder = g.folder
      const label = folder || 'active'
      const groupKey = `f:${folder}`
      const collapsed = collapsedFolders.has(folder)
      const waitingSessions = waitingSessionsByGroup.get(groupKey) ?? []
      const onlyWaiting = waitingSessions.length > 0 && groupsShowingOnlyWaiting.has(groupKey)
      out.push(
        <SidebarGroupHeader
          key={`h:${folder}`}
          label={label}
          icon="📁"
          collapsed={collapsed}
          sessionCount={sessions.length}
          waitingCount={waitingSessions.length}
          onlyWaiting={onlyWaiting}
          onToggleCollapsed={() => toggleFolderCollapsed(folder)}
          onQuestionMarkerClick={questionMarkerClickOn(groupKey, collapsed, onlyWaiting, () => expandFolder(folder))}
          onContextMenu={(e) => openFolderMenu(e, folder)}
        />,
      )
      if (collapsed) continue
      // A `?` filter asks which chats wait, so it lists them: a card would only count them.
      const subjectCards = (!onlyWaiting && subjectCardsByList.get(groupKey)) || NO_SUBJECT_CARDS
      for (const s of onlyWaiting ? waitingSessions : sessions) {
        const card = subjectCards.byFirstSessionId.get(s.sessionId)
        if (card) pushSubjectCard(card, `${groupKey}:`)
        else if (!subjectCards.heldSessionIds.has(s.sessionId)) pushSessionRows(s, '')
      }
      if (onlyWaiting) pushHiddenSessionsNote(`hn:${folder}`, groupKey, sessions.length, waitingSessions.length)
    }
    pushFinishedChats()
    return out
  }, [
    // ⚠️ All of these, or a row is stale in a way nothing reports. What a row itself is
    // given is behind `sharedRowProps`, `caretProps` and `listingUnder`, whose identity
    // changes with any of it: a fetch that lands, a question raised, a caret opened.
    sharedRowProps,
    caretProps,
    listingUnder,
    subagentRowsUnder,
    groups,
    searchActive,
    activeId,
    starters,
    collapsedFolders,
    select,
    archive,
    waitingSessionsByGroup,
    groupsShowingOnlyWaiting,
    setGroupShowsOnlyWaiting,
    openFolderMenu,
    toggleFolderCollapsed,
    expandFolder,
    expandProjectGroup,
    projectGroups,
    mergedEntries,
    openConnectedServerSession,
    onOpenConnectedServerSession,
    projectGroupsToggledByHand,
    toggleProjectGroupCollapsed,
    onOpenProjects,
    routes.chat,
    filingProposalBySession,
    filingGuessBySession,
    projectTreeRows,
    decideSessionFiling,
    hitBySessionId,
    projectNameBySession,
    cards,
    finishedChats,
    sessionRowOf,
    openTeams,
    toggleTeam,
    teamsWithFinishedToggled,
    toggleTeamFinished,
    openTeamLeadId,
    onOpenTeam,
    questionOfSession,
    decideTeam,
    subjectCardsByList,
    projectStore.projects,
    openSubjectCards,
    toggleSubjectCard,
    subjectsWithFinishedToggled,
    toggleSubjectFinished,
  ])

  // The session the open menu points at, so the menu can tick the folder it is already in
  // and offer "Mark done" or its undo. Undefined while no session menu is open.
  const ctxSession = ctxMenu?.type === 'session' ? sessionRowOf(ctxMenu.sessionId) : undefined
  // Its team, and whether a model called its work done, for the two corrections there are.
  const ctxMembership = ctxMenu?.type === 'session' ? sessionTeams.index.byMember.get(ctxMenu.sessionId) : undefined
  const ctxJudgedFinished =
    ctxMenu?.type === 'session' &&
    (sessionTeams.finishedSessionIds.includes(ctxMenu.sessionId) || ctxMembership?.member.finished_because === 'judged')
  const ctxName = ctxSession?.displayName || ctxMembership?.member.name || (ctxMenu?.type === 'session' ? ctxMenu.sessionId : '')

  // What the bare "+ New" button will actually launch: the instance `newTarget` resolved,
  // and the harness and machine that instance belongs to. Read off the SAME
  // `newTarget.opts` the click passes, not a second resolution of the prefs ladder, so the
  // icons cannot name one target while the click starts another. Undefined all the way
  // down when nothing is recorded — the button then shows no target because it has none,
  // rather than naming a guess.
  const newInstance = newTarget.opts?.instanceId ? instanceMap.get(newTarget.opts.instanceId) : undefined
  const newHarness = newTarget.opts ? harnessMap.get(newTarget.opts.harness) : undefined
  // The instance's own embedded machine first, the registry second — the same order
  // `SessionHeader` and `NewSessionMenu` read it in, so all three name one machine even
  // on the first paint, before the `/machines` poll has answered.
  const newMachine =
    newInstance?.machine ?? (newInstance ? machineMap.get(newInstance.machine_id) : undefined)
  // A chat its first message places has a harness and no machine yet: the ⇄ the
  // menu's Auto row shows stands where the machine's emoji would.
  const newTargetPlacedByFirstMessage = newTarget.opts?.placeByFirstMessage === true
  const newTargetLabel = newTargetPlacedByFirstMessage
    ? `${newHarness?.label || newTarget.opts?.harness} on the machine its first message needs`
    : newInstance
      ? `${newHarness?.label || newInstance.harness_type} on ${newMachine?.name || 'machine'}`
      : null
  const newTargetMachineEmoji = newTargetPlacedByFirstMessage ? '⇄' : newMachine?.emoji

  // `sessionListColumn` is what makes the virtualizer below size itself: bridge-ui's
  // `bc-session-list` is a scrolling block, and this list scrolls one step further in
  // (see the rule in Chat.module.css).
  return (
    <div className={`bc-session-list ${styles.sessionListColumn}`}>
      <div className="bc-new-session">
        <div className="bc-new-session-wrap">
          <div className="bc-new-session-split">
            {/* The bare button aims at the user's recorded last instance/harness. It
                used to pass nothing, so a one-click new chat was born with no target
                and the first message landed on whatever the server defaulted to. With
                nothing recorded, `opts` is undefined and the chat still opens — the
                click is never blocked, it just has no target to name. The chat's own
                address opens on a new chat at the same target. */}
            <AddressedButton
              href={routes.chat || null}
              className="bc-new-session-btn"
              onPress={() => {
                newSession(newTarget.opts)
                onAfterOpenSession()
              }}
              disabled={!newTarget.ready}
              {...tooltip(
                !newTarget.ready
                  ? 'Loading your last-used instance…'
                  : newTarget.opts?.placeByFirstMessage
                    ? `New ${newHarness?.label || newTarget.opts.harness} chat, on the machine its first message needs`
                    : newInstance
                      ? `New chat in ${newInstance.name}${newHarness ? ` (${newHarness.label}` : ''}${newMachine ? ` on ${newMachine.name})` : newHarness ? ')' : ''}`
                      : 'New chat'
              )}
            >
              <span className="bc-new-session-plus" aria-hidden>+</span>
              <span className="bc-new-session-label">New</span>
              {/* The target the click lands on, in the same shape bridge-ui's sidebar
                  uses (`SessionList.tsx`): harness icon @ machine emoji, sharing that
                  stylesheet's `bc-new-session-target*` classes. The harness's own image
                  when it has one and its emoji otherwise — both come from the server's
                  HarnessInfo, so there is no icon table here to drift from it, and no
                  fallback glyph when a harness registers neither. Until the target is
                  known its place is kept empty, or "New" would slide aside for it. */}
              {!newTarget.ready && !newTargetLabel && <span className="bc-new-session-target" aria-hidden />}
              {newTargetLabel && (
                <span className="bc-new-session-target" aria-label={newTargetLabel}>
                  {newHarness?.image ? (
                    <img
                      className="bc-new-session-target-img"
                      src={`${basePath}${newHarness.image}`}
                      alt=""
                    />
                  ) : newHarness?.emoji ? (
                    <span className="bc-new-session-target-emoji" aria-hidden>
                      {newHarness.emoji}
                    </span>
                  ) : null}
                  {newTargetMachineEmoji && (
                    <>
                      <span className="bc-new-session-target-at" aria-hidden>@</span>
                      <span className="bc-new-session-target-emoji" aria-hidden>
                        {newTargetMachineEmoji}
                      </span>
                    </>
                  )}
                </span>
              )}
            </AddressedButton>
            <button
              {...{ [NEW_SESSION_MENU_TOGGLE_ATTRIBUTE]: '' }}
              className="bc-new-session-caret-btn"
              onClick={() => setNewMenu((menu) => (menu?.at === 'new-button' ? null : { scope: { kind: 'all' }, at: 'new-button' }))}
              aria-haspopup="menu"
              aria-expanded={newMenuOpen}
              {...tooltip("Pick a machine and a harness")}
              aria-label="Choose machine and harness"
            >
              <span className="bc-new-session-caret" aria-hidden>▾</span>
            </button>
          </div>
          {newMenuOpen && newMenu && renderNewSessionMenu(newMenu.scope)}
        </div>
        {/* Same slot bridge-ui gives it (`SessionList.tsx:463`): the last child of
            `bc-new-session`, which is a flex row whose `bc-new-session-wrap` takes the
            remaining width, so the button sits hard against the sidebar's right edge. */}
        <button
          className="bc-sidebar-collapse-btn"
          onClick={onToggleCollapse}
          {...tooltip("Collapse sessions")}
          aria-label="Collapse sessions"
        >
          ◂
        </button>
      </div>

      {/* The orchestrator's one row, between "+ New" and the search box: a click opens
          its home session as a chat, through the same `select` a session row uses; its
          count and ▸ drop Needs you down under it, with a way to the signals page. */}
      {orchestratorBasePath && (
        <OrchestratorRow
          homeSessionId={homeSession.sessionId}
          homeSessionError={homeSession.error}
          onOpenHomeSession={() => void homeSession.open()}
          onOpenSignalsPage={onOpenSignalsPage}
          onSelectSession={select}
          selected={!workGraphOpen && !projectsOpen && !openConversationRoomID && !openConnectedServerSession && homeSession.sessionId !== null && homeSession.sessionId === activeId}
        />
      )}

      {sessionDrawnOnlyAsPinnedRow !== null && pinnedRowSubagents && subagentCaret(pinnedRowSubagents).count > 0 && (
        <div className={styles.pinnedRowSubagents}>
          <button
            type="button"
            className={styles.subagentArchivedLine}
            aria-expanded={expandedSubagentParents.has(sessionDrawnOnlyAsPinnedRow)}
            aria-label={`${expandedSubagentParents.has(sessionDrawnOnlyAsPinnedRow) ? 'Hide' : 'Show'} the orchestrator’s ${subagentCaretLabel(pinnedRowSubagents)}`}
            onClick={() => toggleSubagents(sessionDrawnOnlyAsPinnedRow)}
          >
            <span aria-hidden>{expandedSubagentParents.has(sessionDrawnOnlyAsPinnedRow) ? '▾' : '▸'}</span>
            {subagentCaretLabel(pinnedRowSubagents)}
          </button>
          {subagentRowsUnder(sessionDrawnOnlyAsPinnedRow, 'the orchestrator', pinnedRowSubagents, 'pinned:')}
        </div>
      )}

      {/* Conversations where someone tagged wrote after your last word, from
          multichat. A row opens the conversation where the thread is. */}
      {listShapeKnown && <AwaitingReplySidebarSection openRoomID={openConversationRoomID} onOpenConversation={onOpenConversation} />}

      {/* With no orchestrator row to carry the count, Needs you stays in the column.
          Given `select`, not `selectSession`, so opening a session from a card closes
          the mobile drawer exactly as clicking a row does. */}
      {!orchestratorBasePath && <SignalsInbox onSelectSession={select} onOpenSignalsPage={onOpenSignalsPage} />}

      {/* One search box and one set of filters for every server: the filter this
          server's store holds is copied into each connected server's store by its feed
          below. The filters open as a pop-up from the funnel, so they never take the
          list's height. */}
      <div className="bc-session-search" ref={filtersRef}>
        <input
          type="search"
          className="bc-session-search-input"
          value={filter.search}
          onChange={(e) => set({ search: e.target.value })}
          placeholder="Search…"
          {...tooltip('Finds chats by name, goal and what you wrote in them, best match first')}
          aria-label="Search chats by name, goal and message"
        />
        {/* "results" is the number of rows on screen, not the matches the notes below
            count: this one is cut down by the filter chips, that one is what the server
            found. */}
        {searchActive && (
          <span className="bc-session-search-status" role="status">
            {searching
              ? 'searching…'
              : `${listedSessionCount} result${listedSessionCount === 1 ? '' : 's'}`}
          </span>
        )}
        <button
          type="button"
          className={`bc-sidebar-page-btn bc-filter-funnel ${filtersOpen ? 'bc-sidebar-page-btn-selected' : ''} ${filterBadgeCount > 0 ? 'bc-filter-funnel-active' : ''}`}
          onClick={() => setFiltersOpen((v) => !v)}
          aria-expanded={filtersOpen}
          aria-haspopup="dialog"
          {...tooltip(filterBadgeCount > 0 ? `Filters and view: ${filterBadgeCount} on` : 'Filters and view')}
          aria-label="Filters"
        >
          ⏷
          {filterBadgeCount > 0 && <span className="bc-filter-badge">{filterBadgeCount}</span>}
        </button>
        {/* The work graph and projects pages, as small buttons at the end of the search
            row rather than rows styled like sessions. Each is drawn only when the host
            proxies its store. */}
        {gitActivityBasePath && (
          <AddressedButton
            href={chatWorkGraphAddress(routes.chat)}
            className={`bc-sidebar-page-btn ${workGraphOpen ? 'bc-sidebar-page-btn-selected' : ''}`}
            onPress={onOpenWorkGraph}
            aria-current={workGraphOpen || undefined}
            {...tooltip("Work graph: each repo's commit graph, colored by the agent session that made each commit")}
            aria-label="Work graph"
          >
            ⎇
          </AddressedButton>
        )}
        {projectStore.enabled && (
          <AddressedButton
            href={chatProjectAddress(routes.chat, null)}
            className={`bc-sidebar-page-btn ${projectsOpen ? 'bc-sidebar-page-btn-selected' : ''}`}
            onPress={() => onOpenProjects(null)}
            aria-current={projectsOpen || undefined}
            {...tooltip("Projects: what each is for, its open cards, branches, deploys and filed sessions")}
            aria-label="Projects"
          >
            ▦
          </AddressedButton>
        )}

        {filtersOpen && (
          <div className="bc-inst-filter-body bc-filter-popover" role="dialog" aria-label="Filters and view">
            {/* How the list is shown, as chips in the same row style as the filters
                below. "hide archived" is counted in the badge, since it hides rows. */}
            <div className="bc-inst-filter-chips bc-class-filter-row">
              <span className="bc-class-filter-label">view</span>
              {showServerChoice && (
                <button
                  type="button"
                  className={`bc-inst-chip bc-class-chip ${groupByServer ? 'bc-inst-chip-active' : ''}`}
                  onClick={toggleGroupByServer}
                  aria-pressed={groupByServer}
                  {...tooltip("A tab per server. Off, every server's sessions share one list, newest first")}
                >
                  <span className="bc-class-chip-name">by server</span>
                </button>
              )}
              {projectStore.enabled && (
                <button
                  type="button"
                  className={`bc-inst-chip bc-class-chip ${groupByProject ? 'bc-inst-chip-active' : ''}`}
                  onClick={toggleGroupByProject}
                  aria-pressed={groupByProject}
                  disabled={mergedListOn}
                  {...tooltip(
                    mergedListOn
                      ? 'Projects are this server’s, so the one list of every server is not grouped by them. Turn on “by server” to group this server’s tab'
                      : 'Group the list under projects instead of folders'
                  )}
                >
                  <span className="bc-class-chip-name">by project</span>
                </button>
              )}
              {projectStore.enabled && (
                <button
                  type="button"
                  className={`bc-inst-chip bc-class-chip ${subjectCardsOn ? 'bc-inst-chip-active' : ''}`}
                  onClick={toggleSubjectCardsOn}
                  aria-pressed={subjectCardsOn}
                  disabled={projectGroups !== null}
                  {...tooltip(
                    projectGroups !== null
                      ? 'The project headers already put the chats about one subject together'
                      : `Make one card of ${CHATS_THAT_MAKE_A_SUBJECT_CARD} or more open chats about one subject, as their projects say`
                  )}
                >
                  <span className="bc-class-chip-name">subject cards</span>
                </button>
              )}
              <button
                type="button"
                className={`bc-inst-chip bc-class-chip ${hideArchived ? 'bc-inst-chip-active' : ''}`}
                onClick={toggleHideArchived}
                aria-pressed={hideArchived}
                {...tooltip('Leave archived sessions out of the list, and archived sub-agents out from under their parent. A search still finds them')}
              >
                <span className="bc-class-chip-name">hide archived</span>
              </button>
              <button
                type="button"
                className={`bc-inst-chip bc-class-chip ${hideSubagents ? 'bc-inst-chip-active' : ''}`}
                onClick={toggleHideSubagents}
                aria-pressed={hideSubagents}
                {...tooltip('Leave out the sessions other sessions started: no count on their parent, and none in the list')}
              >
                <span className="bc-class-chip-name">hide sub-agents</span>
              </button>
            </div>
            {AXES.map((axis) => {
              const opts = axisOptions[axis]
              // Show an axis when it offers a real choice (>1 option) or has an active
              // selection to clear. MODE is a canonical axis the old chat always exposes,
              // so keep it whenever it has ANY value — otherwise a homogeneous loaded set
              // (all `events`) silently drops the whole group.
              const show = opts.length > 1 || filter[axis].length > 0 || (axis === 'mode' && opts.length > 0)
              return show ? (
                <ChipRow
                  key={axis}
                  label={AXIS_LABELS[axis] ?? axis}
                  options={opts}
                  selected={filter[axis]}
                  basePath={basePath}
                  onToggle={(value) => set({ [axis]: toggle(filter[axis], value) })}
                />
              ) : null
            })}
            <SearchFilterFields filter={filter} set={set} projectTreeRows={projectTreeRows} />
            {/* The chips are counted over this server's sessions. The machine chips name
                this server's instances, so they filter this server's list only. */}
            {showServerChoice && (
              <div className="bc-filter-popover-note">Counts are this server’s. Machine, project and repo are too, and so filter only its list.</div>
            )}
            {activeFilterCount > 0 && (
              <button
                className="bc-inst-filter-clear"
                onClick={() =>
                  set({ harness: [], status: [], type: [], purpose: [], mode: [], machine: [], principal: [], project: '', repository: '', since: '', until: '' })
                }
              >
                show all
              </button>
            )}
          </div>
        )}
      </div>

      {searchActive && !shownConnectedServer && (
        <SearchNotes
          filter={filter}
          searching={searching}
          searchError={searchError}
          reach={searchReach}
          deepSearch={deepSearch}
          searchTranscripts={searchTranscripts}
          thisServerName={showServerChoice ? thisServerLabel(thisServerName) : null}
        />
      )}

      {/* One feed per readable connected server, mounted whichever view is on: it
          keeps that server's filter in step with the search box and reports what it
          shows, for its tab's count and the one list. */}
      {readableConnections.map((connectionId) => (
        <ConnectedServerSidebarFeed
          key={connectionId}
          connectionId={connectionId}
          filter={filter}
          onReport={reportConnectedList}
        />
      ))}

      {listShapeKnown && serverTabsOn && <ServerTabStrip tabs={serverTabs} shown={shownTab} onShow={showServerTab} />}

      {shownConnectedServer ? (
        <div className={`bc-server-tab-scroll ${styles.list}`}>
          <ConnectedServerTabBody
            server={shownConnectedServer}
            open={openConnectedServerSession?.connectionId === shownConnectedServer.connectionId ? openConnectedServerSession : null}
            onOpen={onOpenConnectedServerSession}
            hideArchived={hideArchived}
            hideSubagents={hideSubagents}
          />
        </div>
      ) : (<>
      {projectStore.enabled && groupByProject && !mergedListOn && projectStore.error && (
        <div className={styles.projectStoreErrorRow}>
          <span className={styles.groupByProjectError} {...tooltip(projectStore.error)}>
            project-store did not answer, so the list shows folders: {projectStore.error}
          </span>
        </div>
      )}
      {projectGroups && !mergedListOn && projectStore.notFiledReadsError && (
        <div className={styles.projectStoreErrorRow}>
          <span className={styles.groupByProjectError} {...tooltip(projectStore.notFiledReadsError)}>
            What the session filer filed nowhere may be out of date: {projectStore.notFiledReadsError}
          </span>
        </div>
      )}

      {/* The list is stale the moment the stream drops, and a stale sidebar is silent by
          nature — the rows keep rendering, they just stop changing. This strip is the only
          thing that says so. SyncEngine reconnects with backoff on its own, so this
          clears itself. */}
      {!connected && connectionWaitIsWorthReporting && listShapeKnown && visibleSessionCount > 0 && (
        <div className={styles.sidebarDisconnected}>
          {connState === 'closed' ? 'Disconnected — list is frozen' : 'Reconnecting — list may be stale'}
        </div>
      )}
      {!listShapeKnown || ((loading || (!connected && !anyFilterActive)) && listedSessionCount === 0) ? (
        <div className="bc-session-list-empty bc-delayed-loading-message">
          {connected ? 'Loading sessions…' : 'Connecting…'}
        </div>
      ) : (
        <>
          {listedSessionCount === 0 ? (
            // An empty list has three causes and the user can only act on two of them,
            // so naming which one it is IS the message. Search first, because an active
            // search is the narrowest claim and the one the user just made; "Searching…"
            // leads, because while the transcript half is still out any verdict is a
            // verdict on half the evidence.
            <div className="bc-session-list-empty">
              {searching
                ? 'Searching…'
                : searchActive
                  ? 'No sessions match this search'
                  : activeFilterCount > 0
                    ? 'No sessions match the active filter'
                    : 'No sessions yet'}
            </div>
          ) : (
            <VList ref={listRef} className={styles.list} onScroll={onScroll}>
              {rows}
            </VList>
          )}
          {/* The sidebar holds one page of the newest sessions; this box has thousands.
              The button is the only thing that says so, and it lives OUTSIDE the
              virtualizer so it survives a filter that empties the list, which is
              precisely when the loaded window is too narrow. In the one list it pages
              every server that has more. */}
          {listHasOlderSessions && (
            <button
              type="button"
              className={`bc-session-show-more ${styles.sessionPagerShim}`}
              onClick={loadOlderSessionsShown}
              disabled={listLoadingOlderSessions}
              aria-busy={listLoadingOlderSessions}
            >
              {listLoadingOlderSessions ? 'Loading older sessions…' : 'Load older sessions'}
            </button>
          )}
        </>
      )}
      </>)}

      {/* A refused mutation reverts the row, and a revert on its own is
          indistinguishable from a race — which is precisely how the archive button
          spent its whole life 404ing in silence. Both hooks report the last refusal
          here. */}
      {(folderError || actionError || teamDecisionError) && (
        <div className={styles.sidebarError} role="alert">
          {folderError || actionError || teamDecisionError}
        </div>
      )}
      {sessionTeams.undoable && (
        <SessionTeamUndoLine undoable={sessionTeams.undoable} decide={decideTeam} onForget={sessionTeams.forgetUndo} />
      )}

      {/* The context menu lives OUTSIDE the VList: it is positioned in viewport
          coordinates from the click, and a virtualized child would be unmounted the
          moment its row scrolled out from under the open menu. */}
      {ctxMenu && (
        <div
          className="bc-ctx-menu"
          style={{ top: ctxMenu.y, left: ctxMenu.x }}
          onClick={(e) => e.stopPropagation()}
        >
          {ctxMenu.type === 'session' && (
            <>
              {/* Archived is a folder fact, not a state fact: `mark-done` moves the
                  session into the canonical Archive folder, and that is what the undo
                  reverses. `ARCHIVE_FOLDER` is chat-core's single spelling of it. */}
              <button
                className="bc-ctx-menu-item"
                onClick={() => {
                  const id = ctxMenu.sessionId
                  const done = ctxSession?.folderName === ARCHIVE_FOLDER
                  closeMenu()
                  if (done) unarchive(id)
                  else archive(id)
                }}
              >
                {ctxSession?.folderName === ARCHIVE_FOLDER ? '↺ Unmark / unarchive' : '✓ Mark done'}
              </button>
              {ctxJudgedFinished && (
                <button
                  className="bc-ctx-menu-item"
                  onClick={() => {
                    const sessionId = ctxMenu.sessionId
                    closeMenu()
                    decideTeamFromMenu({ answer: 'not_finished', sessionId }, ctxName, '')
                  }}
                >
                  ↺ Not finished
                </button>
              )}
              {ctxMembership && (
                <button
                  className="bc-ctx-menu-item"
                  onClick={() => {
                    const sessionId = ctxMenu.sessionId
                    const { lead } = ctxMembership.team
                    closeMenu()
                    decideTeamFromMenu({ answer: 'not_part_of', sessionId, leadSessionId: lead.session_id }, ctxName, lead.name)
                  }}
                >
                  ⇤ Not part of “{ctxMembership.team.lead.name}”
                </button>
              )}
              <div className="bc-ctx-menu-divider" />
              <div className="bc-ctx-menu-label">Move to folder</div>
              {/* Only offered when there is a folder to leave. Un-filing an archived
                  session through here would clear the folder without clearing the
                  completed state, so that case belongs to the undo above. */}
              {ctxSession?.folderName && ctxSession.folderName !== ARCHIVE_FOLDER && (
                <button
                  className="bc-ctx-menu-item"
                  onClick={() => {
                    const id = ctxMenu.sessionId
                    closeMenu()
                    moveSessionToFolder(id, '')
                  }}
                >
                  ↩ Remove from folder
                </button>
              )}
              {/* The server's folder list, in the server's order — the SAME array the
                  sidebar groups by, so the menu can never offer a folder that would
                  paint nowhere. */}
              {folders.map((f) => (
                <button
                  key={f}
                  className={`bc-ctx-menu-item ${ctxSession?.folderName === f ? 'bc-ctx-menu-item-active' : ''}`}
                  onClick={() => {
                    const id = ctxMenu.sessionId
                    closeMenu()
                    moveSessionToFolder(id, f)
                  }}
                >
                  📁 {f}
                </button>
              ))}
            </>
          )}

          {ctxMenu.type === 'folder' && folderForm !== 'rename' && (
            <>
              <button
                className="bc-ctx-menu-item"
                onClick={() => {
                  setFolderDraft(ctxMenu.folder)
                  setFolderForm('rename')
                }}
              >
                ✎ Rename folder
              </button>
              {/* Says what it does. `DELETE /folders/{name}` un-files every session in
                  the folder in the same transaction — nothing is deleted but the
                  folder — and a menu item that read only "Delete folder" would leave
                  the user guessing which. */}
              <button
                className="bc-ctx-menu-item bc-ctx-menu-item-danger"
                onClick={() => {
                  const name = ctxMenu.folder
                  closeMenu()
                  deleteFolder(name)
                }}
              >
                🗑 Delete “{ctxMenu.folder}” (sessions are un-filed, not deleted)
              </button>
              <div className="bc-ctx-menu-divider" />
            </>
          )}

          {folderForm ? (
            <div className="bc-ctx-new-folder">
              <input
                ref={folderInputRef}
                className="bc-ctx-new-folder-input"
                value={folderDraft}
                onChange={(e) => setFolderDraft(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') submitFolderForm()
                  if (e.key === 'Escape') {
                    setFolderForm(null)
                    setFolderDraft('')
                  }
                }}
                placeholder={folderForm === 'rename' ? 'New folder name' : 'Folder name'}
                aria-label={folderForm === 'rename' ? 'New folder name' : 'New folder name'}
              />
              <button className="bc-ctx-new-folder-btn" onClick={submitFolderForm}>
                ✓
              </button>
            </div>
          ) : (
            <button className="bc-ctx-menu-item" onClick={() => setFolderForm('new')}>
              + New folder
            </button>
          )}
        </div>
      )}
    </div>
  )
}

function ChipRow({
  label,
  options,
  selected,
  basePath,
  onToggle,
}: {
  label: string
  options: ChipOption[]
  selected: string[]
  /** Resolves an option's `image` (a server-relative path) to a full URL, the same way
   *  the session rows below this do. */
  basePath: string
  onToggle: (value: string) => void
}) {
  return (
    <div className="bc-inst-filter-chips bc-class-filter-row">
      <span className="bc-class-filter-label">{label}</span>
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          className={`bc-inst-chip bc-class-chip ${selected.includes(o.value) ? 'bc-inst-chip-active' : ''}`}
          onClick={() => onToggle(o.value)}
          // Facet counts tally the LOADED window only (see selectFacets), and the
          // sidebar is one page deep until the user pages. This tooltip used to read
          // "<label> · N session(s)", which sounds like a total for the box and is
          // wrong by thousands. Name the population the number actually describes.
          {...tooltip(`${o.label} · ${o.count} of the loaded session(s)`)}
        >
          {/* The harness mark, mirroring the session rows: the server's logo when the
              harness registers one, else its emoji, else nothing. bridge-ui's harness
              chips fall back once further, to a `·` — but those chips are icon-only, so
              a mark is the whole chip and an empty one would be an unlabeled button.
              These carry a name and a count, so a missing mark costs nothing and a dot
              standing in for one would appear on every status and type chip too. */}
          {o.image ? (
            <img className="bc-inst-chip-img" src={`${basePath}${o.image}`} alt="" />
          ) : o.emoji ? (
            <span className="bc-inst-chip-emoji">{o.emoji}</span>
          ) : null}
          <span className="bc-class-chip-name">{o.label}</span>
          <span className={styles.chipCount}>{o.count}</span>
        </button>
      ))}
    </div>
  )
}

interface SessionRowProps {
  session: SessionSummary
  /** Server-registered metadata for this session's harness — the single source for
   *  its logo image / emoji. Undefined when the server hasn't registered the harness. */
  harnessInfo?: HarnessInfo
  /** Resolves `harnessInfo.image` (a server-relative path) to a full URL. */
  basePath: string
  /** Who started the session, drawn as initials after its name. Absent when the
   *  caller sees only one starter's sessions. */
  starter?: SessionStarter
  displayState: string
  /** Whether an open QUESTION signal the operator is to answer is recorded against this
   *  session, regardless of what the session is doing now. Always false for a background
   *  session. Resolved once for the whole list and passed down, so a sidebar of 200 rows
   *  costs one request rather than 200. */
  hasOpenOperatorQuestion: boolean
  active: boolean
  /** Whether the message a search matched is drawn under this row, as part of it. */
  searchHitBelow?: boolean
  /** Whether THIS row's question dropdown is the one open. The sidebar allows one at a
   *  time and owns the id, so a row is only ever told about itself. */
  questionOpen: boolean
  onSelect: (id: string) => void
  onPrefetch: (id: string) => void
  onArchive: (id: string) => void
  onUnarchive: (id: string) => void
  onRename: (id: string, name: string) => void
  /** Right-click opens the folder / mark-done menu, the only way to file or unfile a
   *  session. Takes the event so the menu can be drawn at the pointer. */
  onContextMenu: (e: React.MouseEvent, sessionId: string) => void
  /** Open this row's question dropdown, or close it if it is already the open one. */
  onToggleQuestion: (sessionId: string) => void
  /** Escape or a click outside the dropdown. */
  onDismissQuestion: () => void
  /** How many rows open under this one: the sessions it spawned that the sidebar
   *  lists (`subagentCaret`). Zero draws no disclosure control at all — most sessions
   *  spawn nothing, and a caret on every row would be noise. */
  subagentCount: number
  /** Whether every one of those is an archived sub-agent, which draws the caret
   *  dimmed and says so in its name. */
  subagentsOnlyArchived: boolean
  /** The caret's hover label: what is under it and what was left out. */
  subagentCaretLabel: string
  /** How many of those subagent sessions are mid-turn. A parent whose own turn ended
   *  while some still work draws as `background_tasks_running` rather than `idle`
   *  (`statusWithSubagents.ts`). */
  runningSubagentCount: number
  /** Whether this row's subagents are showing. */
  subagentsExpanded: boolean
  onToggleSubagents: (sessionId: string) => void
  /** How many levels a row stands UNDER another rather than in the list proper: 1 for a
   *  sub-agent, 2 for one it started in turn. It is the same session either way — this
   *  only changes the indent. */
  depth?: number
  /** Set on a row inside a team's card: what the team calls this session, which for one
   *  an agent runs is its work and not the command that started it. */
  memberName?: string
  /** The name's hover label, when the row has more to say than the name. */
  hoverLabel?: string
}

/** The indent of a row, or a line, further down than the first level. */
function subagentDepthStyle(depth: number): React.CSSProperties | undefined {
  return depth > 1 ? ({ '--subagent-depth': depth } as React.CSSProperties) : undefined
}

/** The key of the one list of every server among the lists that have subject cards; a
 *  folder's is `f:` and its name. */
const ONE_LIST_KEY = 'm:'

function withToggled(ids: ReadonlySet<string>, id: string): ReadonlySet<string> {
  const next = new Set(ids)
  if (!next.delete(id)) next.add(id)
  return next
}

const SessionRow = memo(function SessionRow({
  session,
  harnessInfo,
  basePath,
  starter,
  displayState,
  hasOpenOperatorQuestion,
  active,
  questionOpen,
  onSelect,
  onPrefetch,
  onArchive,
  onUnarchive,
  onRename,
  onContextMenu,
  onToggleQuestion,
  onDismissQuestion,
  subagentCount,
  subagentsOnlyArchived,
  subagentCaretLabel,
  runningSubagentCount,
  subagentsExpanded,
  onToggleSubagents,
  depth = 0,
  memberName,
  hoverLabel,
  searchHitBelow = false,
}: SessionRowProps) {
  const nested = depth > 0
  const isArchived = isArchivedFolder(session.folderName)
  const name = memberName || session.displayName || session.sessionId
  const harnessTitle = harnessInfo?.label || session.harness
  const herald = isHeraldSession(session)
  const address = useSessionAddress()(session.sessionId)
  // Two deliberate exclusions, both of them product decisions rather than oversights:
  //
  //  - ARCHIVED sessions never surface a `?`. Archiving a session is the user saying they
  //    were not going to continue it; a question it stopped on is not work waiting on
  //    them, and a marker would be the list asking them to reconsider every session they
  //    have already dismissed. The row keeps its ordinary status dot — the state is still
  //    the state, and hiding that would be a lie — it just gets no way to open the
  //    question from here.
  //  - Sessions the active FILTER CHIPS exclude never surface one either, and that falls
  //    out of where the marker lives: `groups` is chat-core's filtered set, so a row that
  //    is filtered out is not rendered and has nothing to draw a marker on. The sidebar
  //    deliberately does not reach past the filter to count them — a filter is the user
  //    narrowing what they want to see, and a badge that ignored it would be a second,
  //    louder list.
  // The union — see `waitingOnOperator` in `Sidebar`. A question outlives the state that
  // raised it, so `completed` and `aborted` rows keep their `?`; `awaiting_permission`
  // mints no signal, so the state half still has to be here. Both halves are the
  // operator's only: a background session's row keeps its plain status dot.
  const awaitingHuman =
    !isArchived &&
    (hasOpenOperatorQuestion || isSessionAwaitingOperator({ type: session.type, state: displayState }))
  const backgroundWaiting = !isOperatorSessionType(session.type) && isAwaitingHumanState(displayState)

  // A subagent that is still working. Marked explicitly rather than left to the status
  // dot, because the dot's job is the state vocabulary and this list is opened to answer
  // one narrower question — which of these is still going. ⚠️ It cannot be read off a
  // terminal state instead: a delegate's turn ends in `idle`, not `completed`, so
  // "finished" and "never started" can be the same value.
  const running = nested && isRunningState(displayState)
  // A sub-agent put away, drawn faded when its parent's archived ones are opened.
  const putAway = nested && isSubagentPutAway(session)

  // The dot, once the subagent sessions are counted: an `idle` parent whose delegates
  // still work draws as the server draws a turn that ended over in-process subagents.
  // The label keeps the parent's own state first, so hovering never hides what the
  // session row says.
  const dotState = statusDotStateWithSubagents(displayState, runningSubagentCount)
  // What still works once the turn is over: the subagent sessions counted above, or the
  // tasks the server lists on a turn that ended over them, each by its own name.
  const stillWorking =
    dotState !== displayState
      ? runningSubagentsText(runningSubagentCount)
      : displayState === 'background_tasks_running'
        ? stillRunningText(session.status?.subagents)
        : ''
  const dotTitle = backgroundWaiting
    ? `${displayState} (background session — not counted as needing you)`
    : stillWorking
      ? `${displayState} · ${stillWorking}`
      : displayState

  return (
    <div
      className={[
        'bc-session-item',
        'bc-session-row-grid',
        searchHitBelow ? 'bc-session-row-with-search-hit' : '',
        active ? 'bc-session-item-selected' : '',
        nested ? styles.subagentRow : '',
        memberName === undefined ? '' : 'bc-session-team-member',
        running ? styles.subagentRowRunning : '',
        putAway ? styles.subagentRowArchived : '',
      ]
        .filter(Boolean)
        .join(' ')}
      style={subagentDepthStyle(depth)}
      data-session-kind={herald ? 'herald' : undefined}
      onMouseEnter={() => onPrefetch(session.sessionId)}
      onContextMenu={(e) => onContextMenu(e, session.sessionId)}
    >
      {/* The row is four fixed columns (the `bc-session-row-grid` grid): the status, the
          select button holding the harness mark and the name, the subagent toggle, and
          the archive button. Every column is drawn on every row, empty when it has
          nothing to say, so a row with subagents or a question lines its name up with one
          that has neither.

          The status column: the question marker when the session waits on a person,
          otherwise the plain dot. The marker takes the dot's job for those states rather
          than sitting beside one — two indicators for one fact would read as two facts.
          Outside `bc-session-item-main` because the marker is a button. A click on the dot
          opens the row like a click on the name, so it carries the same address; the name
          is the one the keyboard and a screen reader reach. */}
      {awaitingHuman ? (
        <SessionQuestionMarker
          sessionId={session.sessionId}
          sessionName={name}
          displayState={displayState}
          isActiveSession={active}
          open={questionOpen}
          onToggle={onToggleQuestion}
          onDismiss={onDismissQuestion}
        />
      ) : (
        <AddressedButton
          href={address}
          className="bc-session-status"
          tabIndex={-1}
          onPress={() => onSelect(session.sessionId)}
        >
          {/* A background session waiting on a human keeps its true state, but drawn
              still and grey: the pulsing amber `?` is what tells the operator a row is
              theirs, and this one is not. Its signals are in the inbox's Background
              agents group. */}
          <StatusDot
            state={dotState}
            {...tooltip(dotTitle)}
            className={backgroundWaiting ? 'bc-status-dot-background-waiting' : undefined}
          />
        </AddressedButton>
      )}
      <AddressedButton href={address} className="bc-session-item-main" onPress={() => onSelect(session.sessionId)}>
        {/* Harness mark: mirror bridge-ui SessionList — the server logo image when the
            harness registers one, else its emoji, else a neutral dot. Never the literal
            harness id. */}
        <span className="bc-session-harness" {...tooltip(harnessTitle)}>
          {harnessInfo?.image ? (
            <img src={`${basePath}${harnessInfo.image}`} alt="" />
          ) : (
            <span className="bc-session-harness-emoji">{harnessInfo?.emoji || '·'}</span>
          )}
        </span>
        {/* A herald is a session an agent or a job sent, not one the reader started, and
            the mark before its name says so. The session chip draws the same mark. */}
        {herald && (
          <span className="bc-session-herald" role="img" aria-label={HERALD_MARK_LABEL} {...tooltip(HERALD_MARK_LABEL)}>
            {HERALD_MARK}
          </span>
        )}
        <EditableName
          value={name}
          onSave={(next) => onRename(session.sessionId, next)}
          className="bc-session-label"
          hoverLabel={hoverLabel}
        />
        {starter && (
          <span className="bc-session-starter" {...tooltip(starter.title)} aria-label={starter.title} data-principal-id={starter.principalId}>
            {starter.initials}
          </span>
        )}
      </AddressedButton>
      {/* The subagent toggle, at the right-hand end of the row where it moves nothing.
          Outside `bc-session-item-main` because buttons do not nest. Its slot is empty
          rather than holding a disabled caret when nothing was spawned — most sessions
          spawn nothing, and a dead caret on every row is noise. */}
      {subagentCount > 0 ? (
        <button
          type="button"
          className={[styles.subagentToggle, subagentsOnlyArchived ? styles.subagentToggleOnlyArchived : ''].filter(Boolean).join(' ')}
          aria-expanded={subagentsExpanded}
          aria-label={`${subagentsExpanded ? 'Hide' : 'Show'} the ${subagentCount}${subagentsOnlyArchived ? ' archived' : ''} sessions ${name} spawned`}
          {...tooltip(subagentCaretLabel)}
          onClick={() => onToggleSubagents(session.sessionId)}
        >
          <span aria-hidden>{subagentsExpanded ? '▾' : '▸'}</span>
          <span className={styles.subagentToggleCount}>{subagentCount}</span>
        </button>
      ) : (
        <span className="bc-session-slot-empty" aria-hidden />
      )}
      <span
        className="bc-session-menu-btn"
        role="button"
        tabIndex={0}
        {...tooltip(isArchived ? 'Unarchive' : 'Archive')}
        aria-label={isArchived ? 'Unarchive' : 'Archive'}
        data-archived={isArchived ? 'true' : 'false'}
        onClick={(e) => {
          e.stopPropagation()
          if (isArchived) onUnarchive(session.sessionId)
          else onArchive(session.sessionId)
        }}
      >
        {isArchived ? <UnarchiveIcon /> : <ArchiveIcon />}
      </span>
    </div>
  )
})

/** The archive button's icons: a file box, and the same box with an arrow coming back
 *  out of it. Drawn rather than emoji, which render at a different size and weight on
 *  every platform (🗄 is a filing cabinet on some and a blank box on others). A host
 *  theme can replace them: the button carries `data-archived`. */
const archiveIconProps = {
  viewBox: '0 0 16 16',
  width: 14,
  height: 14,
  fill: 'none',
  stroke: 'currentColor',
  strokeWidth: 1.5,
  strokeLinecap: 'round',
  strokeLinejoin: 'round',
  'aria-hidden': true,
} as const

function ArchiveIcon() {
  return (
    <svg {...archiveIconProps}>
      <rect x="1.5" y="2.5" width="13" height="3.5" rx="0.8" />
      <path d="M2.8 6v6.7c0 .5.4.8.8.8h8.8c.4 0 .8-.3.8-.8V6" />
      <path d="M6.3 9h3.4" />
    </svg>
  )
}

function UnarchiveIcon() {
  return (
    <svg {...archiveIconProps}>
      <path d="M2.8 7v5.7c0 .5.4.8.8.8h8.8c.4 0 .8-.3.8-.8V7" />
      <path d="M8 11V2.5M5.3 5.2 8 2.5l2.7 2.7" />
    </svg>
  )
}
