import { Fragment,
  cloneElement,
  isValidElement,
  memo,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ComponentProps,
  type ReactNode,
} from 'react'
import { VList, type VListHandle } from 'virtua'
import ReactMarkdown, { defaultUrlTransform } from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { useTurns, remarkRefChips, useResolvableIdPatterns, useActiveSession, usePendingSession, toolIdOf, useFullEntry, newestSessionActions, sessionActionIdsPlacedInProse, useChatContext } from '@kayushkin/chat-core'
import { RefChip } from './RefChip'
import { referenceStructureComponents } from './ReferenceChipRun'
import { FileLinkChip, FileMentionPlaceContext } from './FileRefChip'
import type { Entry, SessionFile, Turn } from '@kayushkin/chat-core'
import { CappedText, ShortenedPayloadBar, ToolContext, ToolItem, useToolContext } from '../tools'
import { isToolRunning, toToolEvent } from './toolEvents'

/** Shared, so the fallback below allocates nothing per row. */
const EMPTY_TOOL_IDS: ReadonlySet<string> = new Set<string>()
import type { RefChipProps } from './RefChip'
import { useBridgeHarnesses } from '../../useBridgeHarnesses'
import { UsageLine } from './UsageLine'
import { toBridgeUsage, formatHMS } from './bridgeAdapters'
import { remarkVibes } from './vibes'
import SessionStatusLine, {
  STATUS_SPACER_CLASSNAME,
  useStatusSlotContent,
  type ComposerStatus,
} from './SessionStatusLine'
import styles from './Chat.module.css'
import { bridgeBriefKindLabel, parseBridgeBrief, type BridgeBrief, type BridgeBriefQuote } from '../../bridgeBrief'
import { UntrustedText } from '../PeerMessageCards'
import { useBeforePaintEffect } from '../../useBeforePaintEffect'
import { followsTheEndAfterScroll } from '../../transcriptFollowing'
import { ReplyFileMentions, SharedFileCard, SharedFileMention, SharedImageGrid, ToolResultImageStrip, galleryImageOfSharedFile, galleryImageOfToolResult, useReplyFileMentions } from './SharedFiles'
import { SessionImagesProvider, type GalleryImage } from './ImageGallery'
import { SessionFilesContext, useSessionFileShown, type SessionFileShown } from './SessionFileChip'
import { localPathOfLink, sessionFileAddressOf, sessionFileAtLocalPath } from '../../sessionFileReferences'
import { mayDrawAsImage } from '../../sessionFileAttachments'
import { SessionActionEntry, SessionActionsContext } from './SessionActions'
import { showsActionAtOffer } from '../../sessionActionView'
import { heldMessageOutcomes, heldMessageRow, type HeldMessageOutcome } from '../../heldMessages'
import { adjacentNarrationGroups, harnessOfSpans, itemsSinceLastAnswer, placeUserAttachments, transcriptRows, type RenderItem, type RunChangeItem, type SpanSegment } from '../../transcriptRows'
import { isRunChangeSubtype, runChangeNotice } from '../../sessionHandoff'
import { useRunsOnNames } from '../../useRunsOnNames'
import { tooltip } from '../../tooltip'

// react-markdown types `components` over intrinsic elements only; `ref-chip` is the
// custom hast element remarkRefChips emits, so we cast the map like bridge-ui does.
type MdComponents = ComponentProps<typeof ReactMarkdown>['components']
type MdPlugins = ComponentProps<typeof ReactMarkdown>['remarkPlugins']
// remark-gfm is listed first to match bridge-ui's TurnsView, but the LIST ORDER is not
// what matters and a reader should not infer that it is: gfm registers micromark/mdast
// PARSER extensions and returns no transformer, so it takes effect while the markdown is
// being parsed, whatever position it holds. remarkRefChips is a transformer and therefore
// always sees a tree gfm has already shaped.
//
// gfm's PRESENCE, though, is load-bearing for the chips. remarkRefChips skips `link`
// subtrees so a linkified id keeps its link, and only gfm's autolink-literal extension
// makes a bare pasted URL a `link` node — without it, a session id in a URL's query
// string is cut out of the middle of the text into a chip and the address is left in
// pieces. `e2e/chat-markdown-gfm.spec.ts` holds both halves.
//
// remarkVibes is LAST, and unlike the pair above that position is load-bearing. It wraps
// each top-level node in a `div[data-vibe]`, so a transformer added after it would walk
// a root whose children are wrappers rather than the paragraphs and fences it expects.
// It reads the source through `node.position`, which `remark-gfm` has already shaped, and
// it never descends into a block, so `remarkRefChips` sees exactly the tree it saw before
// — its chips are built inside the nodes this one wraps.
const REMARK_PLUGINS = [remarkGfm, remarkRefChips, remarkVibes] as unknown as MdPlugins

// The same list with the id patterns the host's resolver answers (`project_…`,
// `prediction_…`, …) handed to `remarkRefChips`, so those ids become chips too. One list
// per patterns array: chat-core hands every reader the same array, so every row shares
// one plugins identity and ReactMarkdown re-parses a row only when the patterns arrive.
//
// The session's shared-file ids (`file_000305`) ride along as patterns of their own: an
// id written in prose then becomes a chip that RefChip draws as the file's own chip. The
// ids are the session's own, read from its transcript, so nothing here knows file-store's
// id shape. Cached by the list's contents, so every row shares one plugins identity.
const remarkPluginsByPatterns = new Map<string, MdPlugins>()
function remarkPluginsFor(patterns: readonly string[] | null, sessionFileIds: readonly string[]): MdPlugins {
  if (!patterns && sessionFileIds.length === 0) return REMARK_PLUGINS
  const all = [...(patterns ?? []), ...sessionFileIds.map(escapeRegExp)]
  const key = all.join('\u0000')
  let plugins = remarkPluginsByPatterns.get(key)
  if (!plugins) {
    plugins = [remarkGfm, [remarkRefChips, { resolvableIdPatterns: all }], remarkVibes] as unknown as MdPlugins
    remarkPluginsByPatterns.set(key, plugins)
  }
  return plugins
}

function escapeRegExp(text: string): string {
  return text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}

/** Whether two rows of the session's file list say the same thing. The file record
 *  never changes once shared, so its id and the sharer's name are all that can. */
function sameSessionFileShown(a: SessionFileShown | undefined, b: SessionFileShown): boolean {
  return !!a && a.file.file_id === b.file.file_id && a.personName === b.personName
}

/** The session file of the loaded transcript that a pasted address names, or null:
 *  the address must name this file in the session that holds it. */
function useSessionFileAtAddress(address: string): SessionFileShown | null {
  const named = sessionFileAddressOf(address)
  const shown = useSessionFileShown(named?.fileId ?? '')
  return named && shown && shown.file.session_id === named.sessionId ? shown : null
}

/** A markdown image in a reply. One that points at a file shared into this session —
 *  by its content address or by a path on the agent's machine — is that file's card,
 *  chip and fold included; any other is the plain picture. */
function ProseImage({ src, alt }: { src: string; alt: string }) {
  const atAddress = useSessionFileAtAddress(src)
  const atLocalPath = useSessionFileAtLocalPath(useMemo(() => localPathOfLink(src)?.path ?? null, [src]))
  const shown = atAddress ?? atLocalPath
  if (shown) return <SharedFileMention shown={shown} caption={alt} />
  return <img src={src} alt={alt} loading="lazy" />
}

/** The session file of the loaded transcript that a path on the agent's machine names,
 *  or null: the copy the server made for the agent, or the place it was shared from. */
function useSessionFileAtLocalPath(path: string | null): SessionFileShown | null {
  const sessionFiles = useContext(SessionFilesContext)
  const writtenAt = useContext(FileMentionPlaceContext)?.writtenAt ?? null
  return useMemo(
    () => (sessionFiles && path !== null ? sessionFileAtLocalPath(sessionFiles.values(), path, writtenAt) : null),
    [sessionFiles, path, writtenAt],
  )
}

/**
 * A markdown link in a reply. One that points at a file shared into this session — by
 * its content address, or by a path on the agent's machine, which a browser can open
 * nowhere — is that file's chip, reading as the link did: the chip's panel has the
 * viewer and the download. A link to any other path on the agent's machine is the chip
 * of the file the session's tools named there, when they named one. Any other link is
 * the plain link.
 */
function ProseLink({
  href,
  anchorProps,
  children,
}: {
  href: string
  anchorProps: Record<string, unknown>
  children: ReactNode
}) {
  const atAddress = useSessionFileAtAddress(href)
  const local = useMemo(() => localPathOfLink(href), [href])
  const atLocalPath = useSessionFileAtLocalPath(local?.path ?? null)
  const shown = atAddress ?? atLocalPath
  const plainLink = <a href={href} {...anchorProps}>{children}</a>
  if (shown) {
    const words = plainTextOf(children).trim()
    return <SharedFileMention shown={shown} label={words || shown.file.filename} />
  }
  if (local) {
    return (
      <FileLinkChip path={local.path} line={local.line} label={plainTextOf(children).trim()}>
        {plainLink}
      </FileLinkChip>
    )
  }
  return plainLink
}

/** The words inside a rendered markdown node, without their markup. */
function plainTextOf(node: ReactNode): string {
  if (typeof node === 'string' || typeof node === 'number') return String(node)
  if (Array.isArray(node)) return node.map(plainTextOf).join('')
  if (isValidElement<{ children?: ReactNode }>(node)) return plainTextOf(node.props.children)
  return ''
}

/** How long the provisional-narration guess may stand after the transcript last
 *  changed — the PROMOTE half of "assume narration, promote at the end".
 *
 *  ⚠️ This is the fix for a turn's final answer never appearing. The guess in
 *  `buildTurnItems` demotes the last open message's prose into the narration
 *  dropdown, and it was withdrawn only by `streaming` going false on some later
 *  render. `streaming` cannot be relied on to fall: `Chat.tsx` ORs the session
 *  summary with the live activity, and `activity` returns to idle ONLY on a
 *  terminal signal (result / turn_complete / close / TURN_IDLE_TIMEOUT /
 *  PROCESS_DIED / a settled session_state). A turn that emits its answer and then
 *  nothing at all — measured 110 sessions in 7 days ending on an assistant block
 *  against 1838 ending on a result — produces no such signal, so the flag latched
 *  on and the answer stayed collapsed for as long as the session stayed selected.
 *  Switching away and back fixed it, which is what made it read as "the reply
 *  never came" rather than "the reply is in the wrong place".
 *
 *  Five seconds because the window only has to cover the gap in which a tool call
 *  could still arrive and reclassify the message as narration: that call was
 *  measured landing ~750ms after its text, while the answer's own `result` is the
 *  immediately next event. A long answer keeps the window open on its own — every
 *  delta is a new `entries` identity and rearms the timer — so this bounds the
 *  SILENCE after the text, not the length of the answer.
 *
 *  Deliberately not a fix to `streaming` itself: that flag also drives the live
 *  indicator, where a false "busy" is cheap and a false "idle" hides a running
 *  tool call that legitimately emits nothing for minutes. Hiding the user's answer
 *  needs more confidence than drawing a spinner does, so only this use is bounded. */
const PROVISIONAL_NARRATION_MS = 5000

/** One key for the status slot in every branch the pane renders, so React keeps the
 *  same slot when "Loading…" gives way to the transcript, rather than removing it and
 *  drawing it again. */
const STATUS_SLOT_KEY = 'status-slot'

/** A transcript row's React key, which the rows are all given; null for no row. */
function keyOfRow(row: ReactNode): string | null {
  return isValidElement(row) ? row.key : null
}

interface TurnListProps {
  sessionId: string | null
  view: 'turns' | 'raw'
  /** Render assistant/user prose through ReactMarkdown (default) or as plain text. */
  markdown: boolean
  /** The session is actively producing output — show a live streaming indicator on
   *  the trailing assistant turn. Derived from the session state by the parent. */
  streaming: boolean
  /** A compaction this page asked for is in flight. Resolved by the parent's single
   *  `useSessionControls` — see the status slot's own note below for why it cannot be
   *  read here. */
  compacting: boolean
  /** The status slice of the parent's single `useComposer` instance (paused/stopped/
   *  error), rendered in the pane's status slot. Hook-local state, same one-instance
   *  rule as `compacting`. */
  composerStatus: ComposerStatus
  /** The pane's share of the split row, as `flex: <grow> 1 0`. Owned by the parent,
   *  which is the only place that knows what the other pane was given. Passed even when
   *  this pane is alone: the parent scales the visible panes' shares to a fixed total, so
   *  a lone pane is handed the whole row — see the note at the call site. */
  style?: React.CSSProperties
}

/** Renders the active session's turns, virtualized with virtua, in bridge-ui's turns
 *  DOM (bc-turns-pane / bc-turns-body / bc-turns-item / bc-turns-meta / bc-turns-text
 *  / bc-turns-aside / bc-turns-marker) so it inherits the shared stylesheet. Supports
 *  the collapsed 'turns' view (dupes hidden, sources badge per message) and the 'raw'
 *  view (every entry incl. duplicates, with source + eventId — chat-only audit
 *  affordances). Consumes chat-core's pre-materialized turns/entries — no transcript
 *  re-derivation here. */
export default function TurnList({
  sessionId,
  view,
  markdown,
  streaming,
  compacting,
  composerStatus,
  style,
}: TurnListProps) {
  const { turns, entries, sourceGroups, visibleEntryIds, sourcesFor, loading, more, loadOlder } = useTurns(
    sessionId,
    view,
  )
  const { select, summary } = useActiveSession()

  // THE status slot's content, decided here (not inside the slot component) so this
  // pane can also manage the empty spacer that stands in for the slot after it
  // empties. The transcript sits flush against the slot, so the slot vanishing at
  // end of turn used to shift every line the user was reading — instead the space
  // stays reserved until they scroll (wheel/touch below), or a new status fills it.
  const status = useStatusSlotContent(sessionId, compacting, composerStatus)
  const statusVisible = status !== null
  const [lingerSpacer, setLingerSpacer] = useState(false)
  // The kind on screen last render. Only a departing RUNNING kind (live/compacting)
  // arms the spacer: those are the ones whose exit yanks a transcript the user is
  // mid-reading. The "connecting…" flash every page load ends in, or a stopped
  // notice cleared by a resume, may collapse normally — reserving space after them
  // would pin 30px of nothing to every freshly opened idle session.
  const lastStatusKind = useRef<string | null>(null)
  const statusKind = status?.kind ?? null
  useEffect(() => {
    if (statusKind) {
      setLingerSpacer(false)
    } else if (lastStatusKind.current === 'live' || lastStatusKind.current === 'compacting') {
      setLingerSpacer(true)
    }
    lastStatusKind.current = statusKind
  }, [statusKind])
  // A fresh session must not inherit the previous one's reserved space.
  useEffect(() => {
    lastStatusKind.current = null
    setLingerSpacer(false)
  }, [sessionId])
  // Wheel/touch rather than the VList's onScroll: the list autoscrolls itself when
  // the final answer lands — exactly the moment the linger exists to survive — and
  // onScroll cannot tell that programmatic settle from the user reaching for the
  // wheel. Wheel and touch are user-only by construction.
  const clearLingerSpacer = useCallback(() => setLingerSpacer(false), [])

  // The promote step of "assume narration, promote at the end" — see
  // PROVISIONAL_NARRATION_MS. Open while the transcript is still moving, closed
  // once it has been still for that long, and rearmed by every change.
  //
  // `entries` is the right thing to watch and the only one: it comes straight off
  // chat-core's stored model (`useTurns` returns `model.entries`, or the shared
  // EMPTY_ENTRIES constant), so its identity changes when and only when the
  // transcript does. Watching a render-built value instead would rearm the timer
  // on every paint and the window would never close.
  //
  // The state records WHICH transcript the window was closed for, rather than a
  // bare boolean, so re-opening on a change is DERIVED and needs no write. A
  // boolean would have to be set back to true synchronously inside the effect on
  // every fold — a render-cascade the lint rule names, and one this pane pays for
  // per streamed token.
  const [closedForEntries, setClosedForEntries] = useState<Record<string, Entry> | null>(null)
  useEffect(() => {
    const timer = setTimeout(() => setClosedForEntries(entries), PROVISIONAL_NARRATION_MS)
    return () => clearTimeout(timer)
  }, [entries, sessionId])
  const provisionalWindowOpen = closedForEntries !== entries

  const pending = usePendingSession()

  // Applied to EVERY `bc-turns-pane` root below, of which there are four — the main
  // render and three early returns. One object rather than four copies of two
  // attributes, because the resizer resolves its pair with
  // `querySelector('[data-pane="turns"]')`: a `data-pane` added to the main root only
  // would give a boundary that drags perfectly once the transcript has loaded and is
  // silently a no-op while the pane says "Loading…" or "No messages yet" — dead
  // exactly when the page is slowest and the user is most likely to be adjusting it.
  const rootProps = { className: 'bc-turns-pane', style, 'data-pane': 'turns' }

  // The assistant's actor label is the agent/harness display name (matching
  // bridge-ui's `agent` prop), NOT the literal role "assistant". Resolve it from the
  // server-registered harness metadata — the same single source of truth SessionHeader
  // reads — falling through to the raw harness id, then a generic "assistant" only when
  // the session reports no harness at all.
  const { harnessMap } = useBridgeHarnesses()
  const agentNameOf = useCallback(
    (harness: string | undefined) => (harness ? harnessMap.get(harness)?.label : undefined) || harness || 'assistant',
    [harnessMap],
  )
  const agentName = agentNameOf(summary?.harness)

  // SOURCES BADGE (Turns view). Raw asks chat-core's `sourcesFor` per entry, which
  // re-annotates the whole model on every call — affordable there because Raw is the
  // audit surface, not affordable in the default view, where it would run once per
  // rendered item on every streamed event. The annotations are already on the stored
  // entries (the reducer writes duplicate/primary/groupId, and the Turns view's own
  // dedup selector already trusts them), so one O(entries) pass per model change gives
  // every group its distinct source names. Read the dedup group, never the entry alone:
  // the hidden copy is where the second source name lives.
  const sourceNamesByGroupId = useMemo(() => {
    const byGroup = new Map<string, string[]>()
    // Seed from log-store's own record first. A projected page carries ONE copy of a
    // dual-emitted prompt and deletes the other, so the entries alone can never say
    // "2 sources" for it; `sourceGroups` was computed over every stored entry before
    // that deletion and is the only place the pairing survives. The entries loop
    // below then adds whatever the live tail knows (its `otelgrp_` pairs).
    for (const [groupId, names] of Object.entries(sourceGroups ?? {})) byGroup.set(groupId, [...names])
    for (const entry of Object.values(entries)) {
      if (!entry.groupId) continue
      let names = byGroup.get(entry.groupId)
      if (!names) {
        names = []
        byGroup.set(entry.groupId, names)
      }
      if (!names.includes(entry.source)) names.push(entry.source)
    }
    return byGroup
  }, [entries, sourceGroups])

  // Distinct sources that reported the content of one rendered Turns item, across every
  // entry that fed it. An ungrouped entry contributes only its own source, so a
  // single-source item returns one name and draws no badge.
  const sourceNamesForEntries = useCallback(
    (entryIds: string[]) => {
      const names: string[] = []
      for (const entryId of entryIds) {
        const entry = entries[entryId]
        if (!entry) continue
        const groupNames = entry.groupId ? sourceNamesByGroupId.get(entry.groupId) : undefined
        for (const name of groupNames ?? [entry.source]) {
          if (!names.includes(name)) names.push(name)
        }
      }
      return names
    },
    [entries, sourceNamesByGroupId],
  )

  // Which tool ids already have a result somewhere in the loaded model.
  //
  // A cold-loaded model keeps a call and its result as two separate rows, so a
  // `tool_call` entry's OWN fields say nothing about whether it finished — only the
  // presence of a sibling result does. Without this set every tool in a reloaded
  // transcript renders as still running, i.e. a page full of spinners for work that
  // finished days ago. The live tail merges the two, which is why this was invisible
  // until someone reloaded.
  const resultedToolIds = useMemo(() => {
    const ids = new Set<string>()
    for (const entry of Object.values(entries)) {
      if (entry.kind !== 'tool_result') continue
      const id = toolIdOf(entry)
      if (id) ids.add(id)
    }
    return ids
  }, [entries])

  // Memoized: a fresh object here would re-render every mounted tool card on every
  // folded event, and the cards are the most expensive rows in the pane.
  const toolContextValue = useMemo(() => ({ sessionId: sessionId ?? '' }), [sessionId])
  // Every image in the loaded transcript, in order, for the viewer to step through:
  // files shared into the session, and — in Raw, the only view that draws them — the
  // images tool results carried.
  const { api } = useChatContext()
  const previousGalleryImages = useRef<GalleryImage[]>([])
  const galleryImages = useMemo(() => {
    const out: GalleryImage[] = []
    const sharedIds = new Set<string>()
    for (const turn of turns) {
      for (const id of visibleEntryIds(turn.id)) {
        const entry = entries[id]
        if (!entry) continue
        if (entry.kind === 'file' && entry.sessionFile && mayDrawAsImage(entry.sessionFile.media_type)) {
          if (sharedIds.has(entry.sessionFile.file_id)) continue
          sharedIds.add(entry.sessionFile.file_id)
          out.push(galleryImageOfSharedFile(api, entry.sessionFile))
        }
        if (view === 'raw' && entry.toolResultImages) {
          entry.toolResultImages.forEach((image, position) => {
            const name = `${toolImageLabel(entry)} image ${position + 1}`
            const galleryImage = galleryImageOfToolResult(api, sessionId || null, entry.id, image, name)
            if (galleryImage) out.push(galleryImage)
          })
        }
      }
    }
    // The same array while nothing in it changed: `entries` changes on every streamed
    // token, and a new array would redraw every message that reads the context.
    const previous = previousGalleryImages.current
    if (previous.length === out.length && previous.every((image, position) => sameGalleryImage(image, out[position]!))) {
      return previous
    }
    previousGalleryImages.current = out
    return out
  }, [turns, entries, visibleEntryIds, view, api, sessionId])
  // Every file shared into the loaded transcript, by id, for the chips: a card, a
  // pasted address or a mention in prose all draw the same record from here.
  const previousSessionFiles = useRef<ReadonlyMap<string, SessionFileShown>>(new Map())
  const sessionFiles = useMemo(() => {
    const out = new Map<string, SessionFileShown>()
    for (const entry of Object.values(entries)) {
      if (entry.kind !== 'file' || !entry.sessionFile) continue
      const file = entry.sessionFile
      out.set(file.file_id, { file, personName: file.shared_by === 'agent' ? null : userActorLabel(entry) })
    }
    // The same map while nothing in it changed, for the reason the gallery keeps its
    // array: `entries` changes on every streamed token.
    const previous = previousSessionFiles.current
    if (previous.size === out.size && [...out].every(([id, shown]) => sameSessionFileShown(previous.get(id), shown))) {
      return previous
    }
    previousSessionFiles.current = out
    return out
  }, [entries])
  // A session action's button sits where the agent wrote its id, or at its offer when
  // it wrote none, and reads its state from the newest of its records, which arrive as
  // later entries.
  const sessionActions = useMemo(() => {
    const all = Object.values(entries)
    return { newest: newestSessionActions(all), placedInProse: sessionActionIdsPlacedInProse(all) }
  }, [entries])

  const listRef = useRef<VListHandle>(null)
  // Whether the reader is following the end of the transcript: new text, and the
  // pane changing size, keep the end in view only while they are. The state draws
  // the jump button; the ref is what the scroll and resize callbacks read, so
  // neither is rebuilt when it flips.
  const [followingTheEnd, setFollowingTheEndState] = useState(true)
  const followingTheEndRef = useRef(true)
  const setFollowingTheEnd = useCallback((follows: boolean) => {
    if (followingTheEndRef.current === follows) return
    followingTheEndRef.current = follows
    setFollowingTheEndState(follows)
  }, [])
  // The element that scrolls: the list library's root, which it gives no handle to.
  // Set by the pane's ref below, in the commit that draws the list.
  const [scroller, setScroller] = useState<HTMLElement | null>(null)
  const scrollerRef = useRef<HTMLElement | null>(null)
  const previousScrollTop = useRef(0)
  const attachPane = useCallback((pane: HTMLDivElement | null) => {
    const found = pane?.querySelector<HTMLElement>(':scope > .bc-turns-body') ?? null
    scrollerRef.current = found
    previousScrollTop.current = found?.scrollTop ?? 0
    setScroller(found)
  }, [])


  // Linkify bare session ids and cue-prefixed noteboard uuids: a `ref-chip` mdast
  // node (from remarkRefChips) renders via RefChip.
  //
  // Only session chips call this. RefChip invokes `onActivate` for kinds that have
  // somewhere to go, and a noteboard item has none — dash's /notes page takes no
  // item deep-link — so note and todo chips open their detail panel instead. This
  // used to be a `kind === 'session'` guard on a handler wired to EVERY chip, which
  // gave todo chips `role="button"` and a click that did nothing.
  //
  // Held through a ref so its identity never changes. `select` is rebuilt on every
  // change to the session list, which churns on every poll; handed down directly it
  // changed every `ProseBody`'s props on every poll, so each one re-parsed its markdown
  // and remounted its reference chips. Timeline.tsx does the same, for the same reason.
  const selectRef = useRef(select)
  selectRef.current = select
  const onActivateSessionRef = useCallback(
    (_kind: string, refId: string) => selectRef.current(refId),
    [],
  )

  // The first prompt on a page can name files shared on the page before
  // it. Only request the session's file list when the transcript lacks one.
  const [listed, setListed] = useState<{ api: typeof api; sessionId: string; files: SessionFile[] }>()
  const { rows, needsFiles } = useMemo(() => {
    if (view === 'raw') return { rows: [], needsFiles: false }
    const transcript = transcriptRows(
      turns.map((turn, t) => ({
        turnId: turn.id,
        items: buildTurnItems(
          entries,
          visibleEntryIds(turn.id),
          streaming && provisionalWindowOpen && t === turns.length - 1,
        ),
      })),
      streaming,
    )
    const files = listed?.api === api && listed.sessionId === sessionId ? listed.files : undefined
    return placeUserAttachments(transcript, sessionId, files)
  }, [turns, entries, view, visibleEntryIds, streaming, provisionalWindowOpen, sessionId, api, listed])
  useEffect(() => {
    if (!needsFiles || !sessionId) return
    let active = true
    api.sessionFiles(sessionId).then(files => {
      if (active) setListed({ api, sessionId, files })
    }).catch(error => console.error('Could not load the attachments for this chat', error))
    return () => { active = false }
  }, [api, sessionId, needsFiles])

  // Recomputed when the model (turns/entries), the view or the markdown/streaming
  // flags change.
  //
  // ⚠️ This comment used to claim the row memos are "skipped" so that streaming
  // re-renders only the changed turn. That was false and worth correcting rather
  // than deleting, because it is the kind of claim that stops someone measuring.
  // `entries` is replaced wholesale on every folded event and `visibleEntryIdsFor`
  // returns a fresh sorted array per call, so any memo handed either prop misses
  // every time. What actually bounds the work is virtua's windowing — only the
  // mounted rows render — which is precisely why the flattening below matters:
  // it makes the window a window of ROWS instead of whole turns.
  const items = useMemo(
    () => {
      // RAW keeps one child per TURN, and that is deliberate: it draws a per-turn
      // header with its entries beneath, so the turn IS the row there. It is also
      // the audit surface, opened on purpose and briefly, over a window the
      // server already pages.
      if (view === 'raw') {
        return turns.map((turn, idx) => (
          <TurnItem
            key={turn.id}
            turn={turn}
            entries={entries}
            entryIds={visibleEntryIds(turn.id)}
            view={view}
            markdown={markdown}
            agentName={agentName}
            sourcesFor={sourcesFor}
            sourceNamesForEntries={sourceNamesForEntries}
            onActivateSessionRef={onActivateSessionRef}
            resultedToolIds={resultedToolIds}
            streaming={streaming && idx === turns.length - 1}
          />
        ))
      }

      // TURNS is FLATTENED: one list child per ROW, never one per turn.
      //
      // A turn used to be a single child holding all of its rows, and virtua
      // sizes a child it has not mounted by estimate and corrects on measure.
      // Timeline hit exactly this and recorded the numbers when it fixed it:
      // scrollHeight swinging 78,860 → 92,388 → 84,919 → 55,713 during ONE
      // scroll, a scroll target moving backwards mid-sequence, and rows drawn
      // over each other because the children are absolutely positioned.
      //
      // This pane got away with it only because a turn collapses to about two
      // near-uniform items today. It stops being true the moment tool calls are
      // admitted here: measured across six live sessions that is 12.6x the rows,
      // and 40x on a subagent session whose entire 170-event transcript is one
      // turn — i.e. one absolutely-positioned child ~40 rows tall, sized by
      // guess. Flattening first is what makes that change safe to make at all.
      //
      // Which items are rows, and each row's key, is `transcriptRows`' rule
      // (src/transcriptRows.ts), where it has a test: no two rows may share a key.
      // Another harness may have written the replies before a handoff.
      const harnesses = harnessOfSpans(rows)
      const out: React.ReactNode[] = rows.map((row) => {
        if (row.kind === 'user') {
          return (
            <UserTurnRow
              key={row.key}
              item={row.item}
              sourceNames={sourceNamesForEntries(row.item.entryIds)}
              markdown={markdown}
              onActivateSessionRef={onActivateSessionRef}
            />
          )
        }
        if (row.kind === 'file') return <UserFileRow key={row.key} item={row.item} />
        if (row.kind === 'runChange') return <RunChangeRow key={row.key} item={row.item} onActivateSessionRef={onActivateSessionRef} />
        return (
          <SpanRow
            key={row.key}
            rowKey={row.key}
            segments={row.segments}
            agentName={harnesses.has(row.key) ? agentNameOf(harnesses.get(row.key)) : agentName}
            streaming={row.streaming}
            markdown={markdown}
            sourceNamesForEntries={sourceNamesForEntries}
            onActivateSessionRef={onActivateSessionRef}
          />
        )
      })
      // The newest row is told so, for themes that mark or animate it. CSS cannot
      // find it with `:last-child`: virtua mounts only the rows near the viewport,
      // so while the user is scrolled up the last MOUNTED row is some older one.
      const newest = out[out.length - 1]
      if (isValidElement<{ latest?: boolean }>(newest)) out[out.length - 1] = cloneElement(newest, { latest: true })
      return out
    },
    [
      turns,
      entries,
      view,
      markdown,
      agentName,
      agentNameOf,
      visibleEntryIds,
      sourcesFor,
      sourceNamesForEntries,
      onActivateSessionRef,
      streaming,
      rows,
    ],
  )

  // Read from the element, never from the list library's own numbers: its record
  // of the pane's height is a frame behind when the pane has just changed size.
  // `followsTheEndAfterScroll` has the measurement.
  const onScroll = useCallback(() => {
    const element = scrollerRef.current
    if (!element) return
    const scrollTop = element.scrollTop
    const follows = followsTheEndAfterScroll(followingTheEndRef.current, previousScrollTop.current, {
      scrollTop,
      scrollHeight: element.scrollHeight,
      clientHeight: element.clientHeight,
    })
    previousScrollTop.current = scrollTop
    setFollowingTheEnd(follows)
  }, [setFollowingTheEnd])

  // virtua indexes the VList's direct children: an optional "Load older" button is
  // prepended before the turn items, so the last turn's child index is offset by it.
  const lastChildIndex = (more ? 1 : 0) + items.length - 1

  // Whether the transcript's last change added rows ABOVE the ones already drawn —
  // the page of history landing over the one cached turn a reload paints first, or
  // "Load older". virtua keeps its distance from the top by default, so such a change
  // showed the top of the conversation until the rows were measured and the list
  // scrolled back down: measured 2026-09-28, the rows at the bottom removed and added
  // again 70ms apart on 3 of 3 reloads, even with the jump to the end run before
  // paint. `shift` keeps the distance from the end instead, and virtua asks that it
  // be off for any other change, which is why it follows the last change only.
  //
  // Compared by the first and last rows' keys, which are the turn and entry ids the
  // rows are built from. State adjusted during render, so `shift` reaches the VList in
  // the same commit as the rows it describes.
  const firstItemKey = keyOfRow(items[0])
  const lastItemKey = keyOfRow(items[items.length - 1])
  const [itemEdges, setItemEdges] = useState({ firstItemKey, lastItemKey, rowsWereAddedAbove: false })
  if (itemEdges.firstItemKey !== firstItemKey || itemEdges.lastItemKey !== lastItemKey) {
    setItemEdges({
      firstItemKey,
      lastItemKey,
      rowsWereAddedAbove:
        lastItemKey !== null && itemEdges.lastItemKey === lastItemKey && itemEdges.firstItemKey !== firstItemKey,
    })
  }

  const jumpToLatest = useCallback(() => {
    const h = listRef.current
    if (h && lastChildIndex >= 0) h.scrollToIndex(lastChildIndex, { align: 'end' })
  }, [lastChildIndex])

  // Open at the latest message, and stay pinned to the bottom while new/streaming
  // content arrives IF the user is already there — mirroring bridge-ui's
  // useStickyBottomScroll. virtua doesn't stick on its own, so we drive scrollToIndex:
  //  - a session switch (settledSession changes) always jumps to the last turn once its
  //    turns have materialized, so a chat never opens scrolled to the top;
  //  - afterwards we only re-pin while the reader is following the end, so scrolling
  //    up to read isn't yanked back down. `entries` changes on every folded event, so an in-place streaming
  //    growth of the trailing turn (which leaves `turns` length unchanged) still sticks.
  //
  // Before paint, not after: when the page of history lands on top of the one cached
  // turn a reload paints first, the list grows upward from scroll offset 0. Scrolled
  // after paint, the reader saw the top of the conversation for a frame and the final
  // reply vanish and come back — measured 2026-09-28, rows added, windowed out and
  // re-added 60–115ms apart on 3 of 9 reloads.
  const settledSession = useRef<string | null>(null)
  useBeforePaintEffect(() => {
    if (!sessionId) return
    const h = listRef.current
    if (!h || items.length === 0 || lastChildIndex < 0) return
    if (settledSession.current !== sessionId) {
      settledSession.current = sessionId
      // A different session opens at its end, whatever the reader was doing in the
      // last one. The pane is not remounted on a switch, and a transcript that fits
      // the pane fires no scroll event to say the reader is at its end.
      setFollowingTheEnd(true)
      h.scrollToIndex(lastChildIndex, { align: 'end' })
      return
    }
    if (followingTheEnd) h.scrollToIndex(lastChildIndex, { align: 'end' })
  }, [sessionId, lastChildIndex, entries, followingTheEnd, setFollowingTheEnd])

  // The pane changing size is not the transcript changing, so the effect above never
  // sees it. The answer tray below the pane is what does it most: a question
  // arriving, a choice being edited, or the tray being shown again takes height
  // from this pane, virtua keeps the scroll offset, and the last lines sink
  // under the tray until the next event lands. A reader following the end keeps
  // it in view; one scrolled up is left alone.
  //
  // Watches the scrolling element itself, so the status slot taking a line from it
  // counts too. Reads the ref, so the observer is not rebuilt when the reader starts
  // or stops following: a new observer reports at once, and that report used to pull
  // a reader who had come within reach of the end the rest of the way down.
  useEffect(() => {
    if (!scroller || lastChildIndex < 0) return
    const observer = new ResizeObserver(() => {
      if (followingTheEndRef.current) listRef.current?.scrollToIndex(lastChildIndex, { align: 'end' })
    })
    observer.observe(scroller)
    return () => observer.disconnect()
  }, [scroller, lastChildIndex])

  if (!sessionId) {
    // Two different situations arrive here as `sessionId === null`: nothing is selected,
    // and a new chat is open but unsent. Only the store's pending record separates them,
    // and drawing the second as "select a session" is what made a fresh / load
    // look like a dead end.
    return (
      <div {...rootProps}>
        <div className="bc-turns-body">
          <div className="bc-turns-empty">
            {pending
              ? 'New chat — type a message below to start it.'
              : 'Select a session, or start a new one.'}
          </div>
        </div>
      </div>
    )
  }

  // Both empty branches below carry the status slot, and the branch above does NOT.
  //
  // The line they used to share said "nothing can be running, compacting or stopping in
  // a pane with no turns to stand under". That is false, and it cost the user the one
  // thing this slot exists for: a session stopped before it produced any output, a send
  // that failed on a fresh session, a paused session nobody has written to — each is a
  // pane with no turns and something urgent to say. On those the composer offered
  // Resume while NOTHING on the page explained why, which is the hung-session-with-no-
  // visible-cause this slot was built to prevent. Seven e2e cases were red on it.
  //
  // `!sessionId` above still omits it, and that is not the same omission: there is no
  // session there to be stopped, paused or disconnected. A slot with nothing to report.
  //
  // No linger spacer here either. The spacer holds a TRANSCRIPT still when the slot
  // empties under it, and these branches have no transcript to hold.
  const emptyStateStatus = statusVisible ? (
    <SessionStatusLine key={STATUS_SLOT_KEY} status={status} onOpenSession={select} />
  ) : null

  if (loading && turns.length === 0) {
    return (
      <div {...rootProps}>
        <div className="bc-turns-body">
          <div className="bc-turns-empty bc-delayed-loading-message">Loading…</div>
        </div>
        {emptyStateStatus}
      </div>
    )
  }

  if (turns.length === 0) {
    return (
      <div {...rootProps}>
        <div className="bc-turns-body">
          <div className="bc-turns-empty">No messages yet</div>
        </div>
        {emptyStateStatus}
      </div>
    )
  }

  return (
    <div
      {...rootProps}
      ref={attachPane}
      // Read by the stylesheet: a pane that is scrolled up fades its last line in
      // view, where the pane's edge would otherwise slice it.
      data-following-end={followingTheEnd ? 'true' : 'false'}
      // User-initiated scroll intent clears the status slot's linger spacer. Attached
      // only while the spacer is up, so the pane carries no live wheel handler the
      // rest of the time.
      onWheel={lingerSpacer ? clearLingerSpacer : undefined}
      onTouchMove={lingerSpacer ? clearLingerSpacer : undefined}
    >
      {/* The session the tool renderers fetch snapshots for.
          `EditRenderer` and `BashRenderer` read `GET /sessions/{id}/tools/{tool_id}/snapshots`
          to draw a real before/after diff, and they take the session id from this context
          rather than from props so the components between (here, the turn, the entry) do
          not each have to carry it. Without the provider they read the default `''`, ask
          for `/sessions//tools/...` and quietly draw a card with no diff — which looks
          exactly like a tool that changed nothing. */}
      <ToolContext.Provider value={toolContextValue}>
      <SessionActionsContext.Provider value={sessionActions}>
      <SessionImagesProvider images={galleryImages}>
      <SessionFilesContext.Provider value={sessionFiles}>
      <VList ref={listRef} className="bc-turns-body" onScroll={onScroll} shift={itemEdges.rowsWereAddedAbove}>
        {more ? (
          <button key="__older__" className={styles.loadOlder} onClick={loadOlder}>
            ↑ Load older messages
          </button>
        ) : null}
        {items}
      </VList>
      </SessionFilesContext.Provider>
      </SessionImagesProvider>
      </SessionActionsContext.Provider>
      </ToolContext.Provider>
      {/* "Compacting context…" — the only thing on screen that says a compaction is
          running. The POST only ACKs; the work happens server-side and produces no turn,
          no state change and no error, so without this the pane simply sits there.

          Two deliberate divergences from bridge-ui's `TurnsView.tsx:522-527`:

          1. It is a SIBLING of the scroll body, not its last child. `bc-turns-body` is a
             virtua `VList` here, whose children are virtualized items — the strip would
             become row n+1, shift `lastChildIndex` and the sticky-bottom scroll that
             depends on it, and disappear whenever it was windowed out. As a pane-level
             sibling it is also visible while the user is scrolled up reading, which is
             the moment they are most likely to be wondering why nothing is happening.
          2. COMPACTING specifically cannot arise in the two empty branches above: Compact
             is gated on a live session with turns (`useSessionSettings`'s
             `acceptsChanges`), and chat-core drops the flag when the active session
             changes, so there is no path to a compacting empty pane. That reasoning was
             once used to keep the whole SLOT out of those branches, which was wrong —
             the slot also carries stopped, paused, disconnected and a failed send, and
             every one of those reaches an empty pane. They render it now.

          The class is bridge-ui's and the stylesheet chat already loads carries the
          rule (`styles.css:794-806`), animation included — no CSS ships with this. */}
      {/* The pane's ONE status slot — live activity (todo · current call · started-at
          · elapsed · subagents popover), compacting, paused, stopped, disconnected and
          action errors all render here, fixed-height, one at a time. A pane-level
          sibling of the scroll body: a VList child would be virtualized away and would
          shift `lastChildIndex` and the sticky-bottom scroll. The two EMPTY branches
          above now render the slot too — see the note beside them; only `!sessionId`
          omits it, because there is no session there to report on.

          When the slot empties (turn finished), an equal-height spacer stays behind so
          the transcript the user is reading does not shift down; it leaves on the
          user's own wheel/touch scroll (handlers on the pane root above) or when the
          next status fills the slot. */}
      {statusVisible ? (
        <SessionStatusLine key={STATUS_SLOT_KEY} status={status} onOpenSession={select} />
      ) : lingerSpacer ? (
        <div className={STATUS_SPACER_CLASSNAME} aria-hidden />
      ) : null}
      {!followingTheEnd && (
        <button className="bc-jump-latest" onClick={jumpToLatest} title="Jump to latest">
          ↓ New messages
        </button>
      )}
    </div>
  )
}

interface TurnItemProps {
  turn: Turn
  entries: Record<string, Entry>
  entryIds: string[]
  view: 'turns' | 'raw'
  markdown: boolean
  /** The agent/harness display name — the assistant's actor label in the Turns view. */
  agentName: string
  streaming: boolean
  sourcesFor: (entryId: string) => Entry[]
  /** Distinct source names across the dedup groups of the given entries — the Turns
   *  view's sources badge. Raw uses `sourcesFor` instead, which returns the copies. */
  sourceNamesForEntries: (entryIds: string[]) => string[]
  onActivateSessionRef: (kind: string, refId: string) => void
  /** Tool ids that already have a result in the loaded model. Raw's tool cards read it
   *  to decide whether a call is still running — a cold-loaded model keeps call and
   *  result as two rows, so the call alone cannot answer. */
  resultedToolIds: ReadonlySet<string>
}

/** A message the person did not write, though it arrives as a user_message because
 *  that is the only way to start the agent's turn:
 *   - Claude Code's `<task-notification>…</task-notification>`: a background task ended;
 *   - llm-bridge's `<bridge-report kind="…">…</bridge-report>` (msg.WrapBridgeReport):
 *     a button's outcome, how a deploy this session started ended, or that the
 *     harness was restarted under the session;
 *   - the same reports as the server and deploy-gate wrote them before 2026-10-21,
 *     untagged, starting `[session action] `, `[deploy-gate] ` or `[llm-bridge] `.
 *     Nothing writes the untagged form any more.
 *  Anchored at both ends, so a real prompt that merely quotes one still renders. */
function isHarnessNotification(text: string): boolean {
  const t = text.trim()
  return (
    (t.startsWith('<task-notification>') && t.endsWith('</task-notification>')) ||
    (/^<bridge-report kind="[a-z-]+">/.test(t) && t.endsWith('</bridge-report>')) ||
    t.startsWith('[session action] ') ||
    t.startsWith('[deploy-gate] ') ||
    t.startsWith('[llm-bridge] ')
  )
}

/** The label over a person's message or shared file: who wrote it, by the name the
 *  server recorded beside their principal id when it was written. "You" for the row
 *  this browser just sent and the server has not confirmed (it is the viewer's own),
 *  and "User" when no sender was recorded — a script or agent sent it, or it was
 *  written before senders were recorded — rather than claiming it was the viewer. */
export function userActorLabel(entry: Pick<Entry, 'senderDisplayName' | 'senderPrincipalId' | 'raw'>): string {
  if (entry.senderDisplayName) return entry.senderDisplayName
  if (entry.senderPrincipalId) return entry.senderPrincipalId
  if ((entry.raw as { optimistic?: boolean } | undefined)?.optimistic) return 'You'
  return 'User'
}

/** `userActorLabel` for a whole turn in the raw view: its first user entry's sender. */
function userActorLabelOfTurn(turnEntries: (Entry | undefined)[]): string {
  const first = turnEntries.find((e) => e?.role === 'user')
  return first ? userActorLabel(first) : 'User'
}

/** Split one turn's visible entries into content-derived render items. The unit is the
 *  MESSAGE (dash docs/chat-turns-per-message.md):
 *   - a user_message (role user text) → its OWN `user` item (dropping task-notifications);
 *   - a `compact_boundary` system entry → a `marker` item;
 *   - every other conversation entry (text / result / thinking / error / tool_call)
 *     joins its MESSAGE's assistant item, keyed `msg:<messageId>` — stable from birth,
 *     so React never remounts a row because the turn grew, and text never relocates
 *     between rows. A message with only tool calls yields nothing here (Raw/Timeline
 *     show it); tool_result, hook/permission and other system/meta events are dropped
 *     the same as before.
 *
 * Use the harness's phase when it supplies one. Codex gives each tool
 * a message id of its own, so a tool on the same message cannot identify
 * its commentary. For messages without a phase:
 *   - text on a message that ALSO carries a tool call → narration (the commentary
 *     written before acting; the result never repeats it);
 *   - text on a message with NO tool call → the answer (prose). The terminating
 *     `result` shares that message's id (measured: all 40 sampled turns), so the
 *     result folds into the answer's own row rather than duplicating it;
 *   - thinking attaches to its own message's row.
 *
 * This replaced a per-TURN pool that decided prose-vs-narration from turn-wide state
 * (`hasTool` over the whole turn, last-text-wins) and re-decided it as the turn grew —
 * which is what made text render as prose and then jump into a dropdown, and what a
 * position-based key (`a_<ts>_<index>`) turned into full row remounts. Classify on
 * `kind`, never on role: the live reducer gives tool_call role 'tool' and log-store
 * gives it 'assistant', so a role-switching classifier disagrees with itself across
 * the reconcile boundary.
 *
 * An entry with NO messageId (legacy history, bookkeeping) falls back to its own entry
 * id — one row per entry, nothing invented. */
export function buildTurnItems(
  entries: Record<string, Entry>,
  entryIds: string[],
  /** Presentation hint: this turn is still producing. Decides only how the LAST,
   *  still-open message's bare text is shown while its classification is genuinely
   *  unknown — see the provisional-narration pass below. Never reclassifies
   *  anything already resolved. */
  turnStreaming = false,
): RenderItem[] {
  const out: RenderItem[] = []
  type AssistantItem = Extract<RenderItem, { kind: 'assistant' }>
  interface MessageGroup {
    item: AssistantItem
    texts: string[]
    results: string[]
    thinkings: string[]
    hasTool: boolean
    phase?: string
  }
  const groups = new Map<string, MessageGroup>()

  // Items are pushed at first sight of their message, so `out` keeps min-eventId
  // order (entryIds arrive sorted by eventId); the group objects are finalized
  // after the loop, before anything renders them.
  const groupFor = (e: Entry): MessageGroup => {
    const key = `msg:${e.messageId || e.id}`
    let g = groups.get(key)
    if (!g) {
      const item: AssistantItem = {
        kind: 'assistant',
        key,
        ts: e.ts,
        prose: '',
        narration: '',
        thinking: '',
        errors: [],
        entryIds: [],
      }
      g = { item, texts: [], results: [], thinkings: [], hasTool: false }
      groups.set(key, g)
      out.push(item)
    }
    return g
  }

  // How each held message ended, read only when this turn holds one: the
  // delivered or failed event can land in a later turn than the held one.
  let heldOutcomes: Map<string, HeldMessageOutcome> | null = null
  const outcomesOfHeldMessages = () => (heldOutcomes ??= heldMessageOutcomes(entries))

  for (const id of entryIds) {
    const e = entries[id]
    if (!e) continue
    if (e.kind === 'system' && e.subtype === 'compact_boundary') {
      out.push({ kind: 'marker', key: id, ts: e.ts })
      continue
    }
    if (e.kind === 'system' && e.subtype === CONVERSATION_RESTORED_SUBTYPE) {
      out.push({ kind: 'conversationRestored', key: id, ts: e.ts, text: e.text ?? '' })
      continue
    }
    if (e.kind === 'system' && isRunChangeSubtype(e.subtype)) {
      out.push({ kind: 'runChange', key: id, ts: e.ts, subtype: e.subtype, change: e.runChange, text: e.text ?? '' })
      continue
    }
    // A message the server held while it waited to restart: it stands where
    // the person sent it until it is sent (then its own user_message is the
    // row), or with the reason it was not.
    const held = heldMessageRow(e, outcomesOfHeldMessages)
    if (held === 'hidden') continue
    if (held) {
      out.push({ kind: 'user', key: id, ts: e.ts, text: e.text ?? '', entryIds: [id], held, actor: userActorLabel(e) })
      continue
    }
    if (e.kind === 'file' && e.sessionFile) {
      out.push({ kind: 'file', key: id, ts: e.ts, file: e.sessionFile, sharedByAgent: e.sessionFile.shared_by === 'agent', actor: userActorLabel(e) })
      continue
    }
    if (e.kind === 'action' && e.sessionAction) {
      out.push({ kind: 'action', key: id, ts: e.ts, action: e.sessionAction })
      continue
    }
    if (e.role === 'user' && (e.kind === 'text' || e.kind === 'result') && e.text) {
      if (isHarnessNotification(e.text)) {
        out.push({ kind: 'notification', key: id, ts: e.ts, text: e.text })
        continue
      }
      out.push({ kind: 'user', key: id, ts: e.ts, text: e.text, entryIds: [id], brief: parseBridgeBrief(e.text) ?? undefined, actor: userActorLabel(e) })
      continue
    }
    // Assistant conversation content — everything else (tool_result, meta, non-compact
    // system) is dropped from the Turns view.
    if (
      e.kind === 'text' ||
      e.kind === 'result' ||
      e.kind === 'thinking' ||
      e.kind === 'error' ||
      e.kind === 'tool_call'
    ) {
      const g = groupFor(e)
      if (e.usage) g.item.usage = e.usage
      switch (e.kind) {
        case 'text':
          if (e.messagePhase) g.phase = e.messagePhase
          if (e.text) g.texts.push(e.text)
          g.item.entryIds.push(e.id)
          break
        case 'result':
          if (e.text) g.results.push(e.text)
          g.item.entryIds.push(e.id)
          break
        case 'thinking':
          if (e.text) g.thinkings.push(e.text)
          g.item.entryIds.push(e.id)
          break
        case 'error':
          g.item.errors.push(e)
          g.item.entryIds.push(e.id)
          break
        case 'tool_call':
          // A tool call is not rendered in Turns and is not a dual-emitted class,
          // so it contributes no source to the badge — but it is what classifies
          // its message's text as narration.
          g.hasTool = true
          break
      }
    }
  }

  for (const g of groups.values()) {
    const text = g.texts.join('\n\n')
    const resultText = g.results.join('\n\n')
    if (g.phase === 'commentary' || (g.phase !== 'final_answer' && g.hasTool)) {
      // Narration, from birth. A result on a tooled message does not occur on the
      // measured wire (the result rides the ANSWER message), but if one arrives it
      // is still the authoritative prose.
      g.item.narration = text
      g.item.prose = resultText
    } else {
      // The answer. On the live path this is the streamed text; on a cold load the
      // answer block stays superseded and the result's own text is the prose.
      g.item.prose = text || resultText
    }
    // Devin stores one fragment per event. Only separate distinct messages below.
    g.item.thinking = g.thinkings.join('')
  }

  // The still-OPEN last message of a streaming turn: text has arrived, but neither
  // the tool call that would make it narration nor the result that would crown it
  // the answer. The truth is "unknown", and the view must pick a side for a moment.
  // Narration is the right provisional side, twice over: measured, 30 of 31
  // text-bearing messages ARE narration, and the gap it papers over is asymmetric —
  // a narration message's tool call lands ~750ms after its text (measured live,
  // br_1787617143776318105: prose visible at +3.30s, relocated at +4.05s), while
  // the answer's result is the immediately NEXT event. This is the
  // assume-narration-promote-at-the-end rule the owner asked for, scoped to the
  // one message whose classification is genuinely still open.
  if (turnStreaming) {
    for (let i = out.length - 1; i >= 0; i--) {
      const it = out[i]!
      if (it.kind !== 'assistant') break // user/marker after it: nothing open
      const g = groups.get(it.key)
      if (!g) break
      if (!g.phase && !g.hasTool && g.results.length === 0 && g.texts.length > 0) {
        it.narration = it.prose
        it.prose = ''
      }
      break // only the LAST assistant message can be open
    }
  }

  // Claude Code ends each reasoning text with a blank line of its own. The joins below
  // add the blank line between steps, so keeping it would show three.
  for (const it of out) {
    if (it.kind !== 'assistant') continue
    it.thinking = it.thinking.trim()
    it.narration = it.narration.trim()
  }

  // A message with only tool calls (63 of the measured turn's 96) renders nothing here.
  const perMessage = out.filter(
    (it) =>
      it.kind !== 'assistant' || it.prose || it.narration || it.thinking || it.errors.length > 0,
  )

  // Group messages in display order. A block draws its reasoning, then its
  // narration, then its answer and errors, so a step joins the block only when
  // nothing drawn below that step is already there. Otherwise it starts a new
  // block, and a box above never grows after the reader has moved past it.
  // SpanRow joins narration across gaps left by files and buttons placed in the reply.
  const merged: RenderItem[] = []
  let block: Extract<RenderItem, { kind: 'assistant' }> | null = null
  for (const it of perMessage) {
    if (it.kind !== 'assistant') {
      block = null
      merged.push(it)
      continue
    }
    const answered = !!block && (!!block.prose || block.errors.length > 0)
    if (!block || (it.thinking && (block.narration || answered)) || (it.narration && answered)) {
      block = { ...it, narrationCount: it.narration ? 1 : 0 }
      merged.push(block)
      continue
    }
    if (it.narration) {
      block.narration = block.narration ? `${block.narration}\n\n${it.narration}` : it.narration
      block.narrationCount = (block.narrationCount ?? 0) + 1
    }
    if (it.prose) block.prose = block.prose ? `${block.prose}\n\n${it.prose}` : it.prose
    if (it.thinking)
      block.thinking = block.thinking ? `${block.thinking}\n\n${it.thinking}` : it.thinking
    if (it.errors.length > 0) block.errors = [...block.errors, ...it.errors]
    if (it.usage) block.usage = it.usage
    block.entryIds = [...block.entryIds, ...it.entryIds]
  }
  return merged
}

const TurnItem = memo(function TurnItem({
  turn,
  entries,
  entryIds,
  view,
  markdown,
  streaming,
  sourcesFor,
  onActivateSessionRef,
  resultedToolIds,
}: TurnItemProps) {
  const [revealed, setRevealed] = useState<Set<string>>(() => new Set())

  const roleClass =
    turn.role === 'user'
      ? 'bc-turns-user'
      : turn.role === 'system'
        ? 'bc-turns-system'
        : 'bc-turns-assistant'

  const toggleReveal = (id: string) => {
    setRevealed((prev) => {
      const next = new Set(prev)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })
  }

  // Does this turn carry a streamed `text` entry? If so, `text` is the authoritative
  // prose and a `result` entry is redundant metadata (its text duplicates the streamed
  // answer — bridge-ui prefers result over the streaming row per message, we prefer the
  // streaming row and drop result). If NOT (e.g. a subagent/agent session whose whole
  // transcript is `result` envelopes), the result's own text is the only prose there is,
  // so we render it. Either way, envelope JSON never shows in Turns.
  const turnHasText = entryIds.some((id) => entries[id]?.kind === 'text' && !!entries[id]?.text)

  // TURNS VIEW — the turn is split by CONTENT into its user prompt(s), its assistant
  // reply, and any compact markers, matching bridge-ui's bc-turns-item DOM. Each item
  // carries its own actor: "You" for the prompt, the agent name for the reply. Tool
  // calls/results, hook/permission (`tool_decision`) and every other system/meta event
  // are NOT rendered here — the real chat shows those only in the Timeline/Raw views.
  // TurnItem renders ONLY the raw audit view. The turns view stopped mounting it
  // when flattening landed, and its stale turns branch was deleted when the span
  // renderer replaced AssistantTurn — dead code that still compiled was a place
  // for the two paths to drift apart silently.
  // RAW VIEW — every entry with source + eventId meta and JSON (the audit surface).
  return (
    <div className={`bc-turns-item ${roleClass} ${streaming ? 'bc-turns-streaming' : ''} ${styles.vrow}`}>
      <div className="bc-turns-meta">
        <span className="bc-turns-actor">{turn.role === 'user' ? userActorLabelOfTurn(entryIds.map((id) => entries[id])) : turn.role}</span>
        <span className="bc-turns-ts">{formatHMS(turn.ts)}</span>
        {streaming && <span className="bc-turns-streaming-tag">streaming…</span>}
      </div>
      {entryIds.map((id) => {
        const entry = entries[id]
        if (!entry) return null
        // compact_boundary is a horizontal marker, not a bubble.
        if (entry.kind === 'system' && entry.subtype === 'compact_boundary') {
          return <CompactBoundary key={id} ts={entry.ts} />
        }
        if (entry.kind === 'system' && entry.subtype === CONVERSATION_RESTORED_SUBTYPE) {
          return <ConversationRestoredNotice key={id} ts={entry.ts} text={entry.text ?? ''} />
        }
        if (entry.kind === 'system' && isRunChangeSubtype(entry.subtype)) {
          return (
            <RunChangeLine
              key={id}
              item={{ kind: 'runChange', key: id, ts: entry.ts, subtype: entry.subtype, change: entry.runChange, text: entry.text ?? '' }}
              onActivateSessionRef={onActivateSessionRef}
            />
          )
        }
        // Raw is the full audit surface: every entry, its source+eventId meta, its usage,
        // and (for multi-source entries) a reveal of each source copy.
        const sources = sourcesFor(id)
        const isRevealed = revealed.has(id)
        return (
          <div key={id} className={styles.entry}>
            <div className={styles.rawMeta}>
              #{entry.eventId} · {entry.source} · {entry.kind} · {entry.role}
              {entry.duplicate && <span className={styles.rawDupTag}>duplicate</span>}
              {entry.primary && <span className={styles.sourcePrimary}> primary</span>}
            </div>
            <EntryBody entry={entry} view="raw" turnHasText={turnHasText} markdown={markdown} onActivateSessionRef={onActivateSessionRef} resultedToolIds={resultedToolIds} />
            {entry.usage && <UsageLine usage={toBridgeUsage(entry.usage)} />}
            {sources.length > 1 && (
              <>
                <button className={styles.sourcesBadge} onClick={() => toggleReveal(id)}>
                  {sources.length} sources: {sourceLabel(sources)} {isRevealed ? '▲' : '▼'}
                </button>
                {isRevealed && (
                  <div className={styles.sourcesReveal}>
                    {sources.map((copy) => (
                      <div key={copy.id + ':' + copy.eventId} className={styles.sourceCopy}>
                        <div className={styles.sourceMeta}>
                          #{copy.eventId} · {copy.source}
                          {copy.primary && <span className={styles.sourcePrimary}> · primary</span>}
                          {copy.duplicate && <span className={styles.sourceDup}> · duplicate</span>}
                        </div>
                        <EntryBody entry={copy} view={view} turnHasText={turnHasText} markdown={markdown} onActivateSessionRef={onActivateSessionRef} resultedToolIds={resultedToolIds} />
                      </div>
                    ))}
                  </div>
                )}
              </>
            )}
          </div>
        )
      })}
    </div>
  )
})

/** The Turns-view sources badge: which sources reported the content on screen, when
 *  more than one did. Deliberately a label and not a control — the Turns view hides the
 *  duplicate copies, and the per-copy audit (event ids, primary/duplicate, each copy's
 *  body) stays in Raw, which is the one place that shows every entry. Renders nothing
 *  for single-source content, which is the ordinary case. */
function SourcesTag({ names }: { names: string[] }) {
  if (names.length < 2) return null
  return (
    <span
      className={styles.turnsSourcesBadge}
      data-testid="turns-sources-badge"
      title={`Reported by ${names.length} sources: ${names.join(', ')}. Per-copy detail is in the Raw view.`}
    >
      {names.length} sources: {names.join(' + ')}
    </span>
  )
}

/** Distinct source labels for the badge, e.g. "harness + otel". */
function sourceLabel(sources: Entry[]): string {
  const seen: string[] = []
  for (const s of sources) if (!seen.includes(s.source)) seen.push(s.source)
  return seen.join(' + ')
}

/** A context-compaction marker — the harness dropped older context. Mirrors
 *  bridge-ui's bc-turns-marker (compact variant). */
/** llm-bridge msg.SystemSubtypeConversationRestored. */
const CONVERSATION_RESTORED_SUBTYPE = 'conversation_restored'

/** Where the server put back a conversation the harness had lost from disk: the line
 *  marks the seam, and the server's own sentence below it says where the history came
 *  from and what, if anything, the agent no longer has. */
function ConversationRestoredNotice({ ts, text }: { ts: string; text: string }) {
  return (
    <div className="bc-turns-restored" role="note">
      <div className="bc-turns-marker bc-turns-marker-restored">
        <span className="bc-turns-marker-line" aria-hidden />
        <span className="bc-turns-marker-text">Conversation restored</span>
        <span className="bc-turns-marker-ts">{formatHMS(ts)}</span>
        <span className="bc-turns-marker-line" aria-hidden />
      </div>
      <p className="bc-turns-restored-text">{text}</p>
    </div>
  )
}

/** What the chat runs on changed, or it was forked: `Handoff → CC@opus-4.6 on laptop`,
 *  `Model → CC@opus-4.6`, `Forked to CC@opus-4.6` with the new session's chip. What it
 *  ran on before, and why it changed, is on the line's tooltip. */
function RunChangeLine({ item, onActivateSessionRef }: { item: RunChangeItem; onActivateSessionRef: (kind: string, refId: string) => void }) {
  const notice = runChangeNotice(item, useRunsOnNames())
  return (
    <div className="bc-turns-run-change" role="note" data-subtype={item.subtype}>
      <div className={`bc-turns-marker bc-turns-marker-run-change${notice.failed ? ' bc-turns-marker-run-change-failed' : ''}`}>
        <span className="bc-turns-marker-line" aria-hidden />
        <span className="bc-turns-run-change-what">
          <span className="bc-turns-marker-text" {...tooltip(notice.detail)}>{notice.text}</span>
          {notice.forkedSessionId && <RefChip kind="session" refId={notice.forkedSessionId} onActivate={onActivateSessionRef} />}
        </span>
        <span className="bc-turns-marker-ts">{formatHMS(item.ts)}</span>
        <span className="bc-turns-marker-line" aria-hidden />
      </div>
      {notice.failed && <p className="bc-turns-restored-text">{notice.detail}</p>}
    </div>
  )
}

/** A run change between two replies, as a row of the transcript. */
function RunChangeRow({ item, onActivateSessionRef, latest = false }: {
  item: RunChangeItem
  onActivateSessionRef: (kind: string, refId: string) => void
  latest?: boolean
}) {
  const arriving = useArrivingRow(item.key, latest)
  return (
    <div className={styles.vrow} {...rowMarks(latest, arriving)}>
      <RunChangeLine item={item} onActivateSessionRef={onActivateSessionRef} />
    </div>
  )
}

function CompactBoundary({ ts }: { ts: string }) {
  return (
    <div className="bc-turns-marker bc-turns-marker-compact" role="separator">
      <span className="bc-turns-marker-line" aria-hidden />
      <span className="bc-turns-marker-text">Context compacted</span>
      <span className="bc-turns-marker-ts">{formatHMS(ts)}</span>
      <span className="bc-turns-marker-line" aria-hidden />
    </div>
  )
}

/** Codes that terminate a turn (contract): styled as a hard/red chip. Everything
 *  else is informational — retryable → amber, otherwise red. */
const TERMINAL_ERROR_CODES = new Set(['TURN_IDLE_TIMEOUT', 'PROCESS_DIED'])

/** A reasoning/narration aside, in bridge-ui's bc-turns-aside DOM. Thinking and narration
 *  are secondary to the answer: once the turn is done they render as a COLLAPSED <details>
 *  disclosure; while the turn is still streaming (`live`) they render open with a live
 *  "…" affordance, mirroring bridge-ui's TurnsAside so the reader sees reasoning/narration
 *  as it arrives and it folds away when the answer lands. */
/**
 * A collapsed reasoning or narration box.
 *
 * ⚠️ ONE element type, always `<details>`. This used to render a `<div>` while live and
 * a `<details>` once settled, and swapping the element is what made an opened box snap
 * shut: React cannot re-render a `<div>` into a `<details>`, so it unmounts one and
 * mounts the other, and `open` is DOM state that dies with the node. Every flip of
 * `live` therefore threw away the user's choice — which is the reported
 * "I open the reasoning section and it resets when new things stream in".
 *
 * `open` is set imperatively rather than passed as a prop, and that is the difference
 * between a hint and a cage. Passing `open={live}` would make React own it: the box
 * would spring back open on the next streamed token no matter how many times the user
 * closed it, and slam shut the moment the turn ended. Setting it once on the transition
 * INTO live opens it when reasoning starts and then leaves it alone — the user closes it
 * and it stays closed, the turn ends and it stays as they left it.
 */
function Aside({
  variant,
  text,
  live = false,
  growing = false,
  count,
}: {
  variant: 'reasoning' | 'narration' | 'status'
  text: string
  /** The reply is still being written and this box came after its last finished
   *  answer: the box stands open. */
  live?: boolean
  /** The newest box of a live reply, the one the next step may join: it shows the dots. */
  growing?: boolean
  /** For narration: how many messages fed this dropdown. Two or more earns the
   *  "· N steps" suffix; one step is just narration and says nothing extra. */
  count?: number
}) {
  const icon = variant === 'reasoning' ? '💭' : variant === 'status' ? '⏳' : '💬'
  const label =
    variant === 'reasoning'
      ? 'Reasoning'
      : variant === 'status'
        ? 'Status'
        : count && count >= 2
        ? `Narration · ${count} steps`
        : 'Narration'
  const cls = `bc-turns-aside bc-turns-aside-${variant}${live ? ' bc-turns-aside-live' : ''}`
  const ref = useRef<HTMLDetailsElement>(null)
  const wasLive = useRef(false)
  // Whether the user has taken control of this box. Once they have, it is theirs: no
  // stream event, and no end of turn, moves it again. Before they do, it follows the
  // turn — open while there is something being said, shut once the answer is there.
  const userDecided = useRef(false)
  // ⚠️ Set while THIS component changes `open`, because assigning `el.open` fires a
  // `toggle` event exactly like a click does — the HTML spec makes no distinction. Without
  // this the first auto-open would mark the box as user-decided and the auto-collapse
  // below would never run again. The comment here previously claimed a programmatic
  // change fires nothing; it does.
  const changingOurselves = useRef(false)

  useEffect(() => {
    const el = ref.current
    if (!el || userDecided.current) return
    // EDGES only, never every render. Re-asserting `open` on each streamed token is the
    // cage the prop version would have been — the box would spring back open however
    // many times it was closed.
    const next = live && !wasLive.current ? true : !live && wasLive.current ? false : null
    wasLive.current = live
    if (next === null || el.open === next) return
    changingOurselves.current = true
    el.open = next
  }, [live])

  return (
    <details
      ref={ref}
      className={cls}
      onToggle={() => {
        // Ours or theirs? Both arrive here identically, so the flag is the only way to
        // tell — and getting it wrong means the box either never auto-collapses or never
        // respects a click.
        if (changingOurselves.current) {
          changingOurselves.current = false
          return
        }
        userDecided.current = true
      }}
    >
      <summary>
        <span className="bc-turns-aside-icon" aria-hidden>{icon}</span>
        <span>{label}</span>
        {growing && <span className="bc-turns-aside-dots" aria-hidden>…</span>}
        <span className="bc-turns-aside-preview">{latestStep(text)}</span>
      </summary>
      <div className="bc-turns-aside-text">{text}</div>
    </details>
  )
}

/** The last non-empty line of an aside's text: what the agent said most recently, for
 *  the one-line preview a shut box shows beside its label. */
function latestStep(text: string): string {
  const lines = text.split('\n')
  for (let i = lines.length - 1; i >= 0; i--) {
    const line = lines[i].trim()
    if (line) return line
  }
  return ''
}

/** Row keys that have mounted at least once on this page. virtua unmounts a row
 *  scrolled out of view and mounts it again on the way back; this is how a row
 *  tells its first arrival from a return. */
const rowKeysMountedBefore = new Set<string>()

/** True for the whole life of a row that mounted for the first time as the newest
 *  row: a message just sent or received, or the last one on first load. Fixed at
 *  mount, so streaming re-renders do not restart a theme's arrival animation, and
 *  a row mounted again after scrolling, or mounted for the first time while
 *  scrolling up through history, does not play it at all. */
function useArrivingRow(rowKey: string, latest: boolean): boolean {
  const [arriving] = useState(() => latest && !rowKeysMountedBefore.has(rowKey))
  useEffect(() => {
    rowKeysMountedBefore.add(rowKey)
  }, [rowKey])
  return arriving
}

/** `data-latest` and `data-arriving` on a row, for themes (zine.css). */
function rowMarks(latest: boolean, arriving: boolean) {
  return {
    'data-latest': latest ? '' : undefined,
    'data-arriving': arriving ? '' : undefined,
  }
}

/** One user prompt row.
 *
 *  Its own component so the flattened list has a memo boundary per row rather
 *  than per turn. Props are the row itself plus resolved source names — no
 *  entries dict, whose identity is replaced on every folded event and would
 *  defeat the memo it is passed to.
 *
 *  ⚠️ User prompts render as PLAIN text, never markdown. bridge-ui parity, and
 *  it is the safer direction: what the user typed is shown as typed. */
export const UserTurnRow = memo(function UserTurnRow({
  item,
  sourceNames,
  markdown,
  onActivateSessionRef,
  latest = false,
}: {
  item: Extract<RenderItem, { kind: 'user' }>
  sourceNames: string[]
  markdown: boolean
  onActivateSessionRef: (kind: string, refId: string) => void
  latest?: boolean
}) {
  const arriving = useArrivingRow(item.key, latest)
  // The plain-text toggle shows a brief exactly as the agent got it.
  const brief = markdown ? item.brief : undefined
  return (
    <div className={`bc-turns-item bc-turns-user ${brief ? 'bc-turns-brief' : ''} ${styles.vrow}`}
      data-entry-ids={item.entryIds.join(' ')} {...rowMarks(latest, arriving)}>
      <div className="bc-turns-meta">
        <span className="bc-turns-actor">{brief ? brief.from || 'a service' : item.actor}</span>
        <span className="bc-turns-ts">{formatHMS(item.ts)}</span>
        <SourcesTag names={sourceNames} />
        {item.held && (
          <span className="bc-turns-held" data-held={item.held.failedBecause === undefined ? 'waiting' : 'failed'}>
            {item.held.failedBecause === undefined
              ? 'waiting: the server sends this once it has restarted'
              : `not sent: ${item.held.failedBecause}`}
          </span>
        )}
      </div>
      {brief ? (
        <BridgeBriefCard brief={brief} nested={false} onActivateSessionRef={onActivateSessionRef} writtenAt={item.ts} />
      ) : item.text ? (
        <div className="bc-turns-text">{item.text}</div>
      ) : null}
      {item.attachments?.map(file => <SharedFileCard key={file.file_id} file={file} />)}
    </div>
  )
})

/** A message a service wrote, as a card: what it is and its title as the
 *  heading, the service's own markdown, and the text it quotes in a box of its
 *  own. A brief quoted inside another (the orchestrator's placement quoting a
 *  session's first message) is drawn as a card too, folded. */
function BridgeBriefCard({
  brief,
  nested,
  onActivateSessionRef,
  writtenAt,
}: {
  brief: BridgeBrief
  nested: boolean
  onActivateSessionRef: (kind: string, refId: string) => void
  writtenAt: string
}) {
  const prose = (text: string) =>
    text.trim() ? <ProseBody text={text} markdown onActivateSessionRef={onActivateSessionRef} writtenAt={writtenAt} /> : null
  return (
    <details className={`bc-brief ${styles.brief}`} data-brief-kind={brief.kind} open={!nested}>
      <summary className={styles.briefSummary}>
        <span className={styles.briefKind}>{bridgeBriefKindLabel(brief.kind)}</span>
        {brief.title && <span className={styles.briefTitle}>{brief.title}</span>}
      </summary>
      {prose(brief.lead)}
      {brief.quote && (
        <BridgeBriefQuoteBox quote={brief.quote} onActivateSessionRef={onActivateSessionRef} writtenAt={writtenAt} />
      )}
      {prose(brief.trailer)}
    </details>
  )
}

/** The text a brief quotes. A whole brief is drawn as a card; anything else
 *  came from someone other than the service, so it is drawn as plain text,
 *  never as markdown. */
function BridgeBriefQuoteBox({
  quote,
  onActivateSessionRef,
  writtenAt,
}: {
  quote: BridgeBriefQuote
  onActivateSessionRef: (kind: string, refId: string) => void
  writtenAt: string
}) {
  const inner = parseBridgeBrief(quote.text)
  return (
    <figure className={`bc-brief-quote ${styles.briefQuote}`}>
      <figcaption className={styles.briefQuoteCaption}>
        {quote.caption.charAt(0).toUpperCase() + quote.caption.slice(1)}
        {!inner && <span className={styles.briefQuoteNote}> · not written by this server, shown as plain text</span>}
      </figcaption>
      {inner ? (
        <BridgeBriefCard brief={inner} nested onActivateSessionRef={onActivateSessionRef} writtenAt={writtenAt} />
      ) : (
        <UntrustedText text={quote.text} className={styles.briefQuoteText} />
      )}
    </figure>
  )
}

/** A file the user shared, on the user's side of the conversation like their messages. */
function UserFileRow({ item, latest = false }: { item: Extract<RenderItem, { kind: 'file' }>; latest?: boolean }) {
  const arriving = useArrivingRow(item.key, latest)
  return (
    <div className={`bc-turns-item bc-turns-user ${styles.vrow}`} data-file-id={item.file.file_id}
      {...rowMarks(latest, arriving)}>
      <div className="bc-turns-meta">
        <span className="bc-turns-actor">{item.actor}</span>
        <span className="bc-turns-ts">{formatHMS(item.ts)}</span>
      </div>
      <SharedFileCard file={item.file} />
    </div>
  )
}

/** The salvageable meaning of a notification: a task-notification's human summary
 *  when the harness provided one; a bridge report's first sentence, without its
 *  `[session action]`, `[deploy-gate]` or `[llm-bridge]` tag; else the text stripped of its tags. */
function taskNotificationLabel(text: string): string {
  const summary = text.match(/<summary>([\s\S]*?)<\/summary>/)?.[1]?.trim()
  if (summary) return summary
  const report = text
    .trim()
    .replace(/^<bridge-report kind="[a-z-]+">\s*/, '')
    .match(/^\[(?:session action|deploy-gate|llm-bridge)\] ([^\n]+?\.)(?:\s|$)/)?.[1]
  if (report) return report.length > 140 ? `${report.slice(0, 140)}…` : report
  const stripped = text.replace(/<[^>]+>/g, ' ').replace(/\s+/g, ' ').trim()
  return stripped.length > 140 ? `${stripped.slice(0, 140)}…` : stripped || 'background notification'
}

/** A hidden harness notification, surfaced: a formatted, auto-collapsed chip at
 *  the seam it explains. The reader never wrote it, so it is not a user row —
 *  but hiding it entirely is why a span used to read as unexplained separate
 *  answers. Expands to the raw text for audit. */
function NotificationChip({ text, ts }: { text: string; ts: string }) {
  return (
    <details className={`bc-turns-notification ${styles.notificationChip}`}>
      <summary className={styles.notificationChipSummary}>
        <span aria-hidden>⏱</span>
        <span className={styles.notificationChipLabel}>{taskNotificationLabel(text)}</span>
        <span className="bc-turns-ts">{formatHMS(ts)}</span>
      </summary>
      <CappedText className={styles.entryPre} text={text} />
    </details>
  )
}

function sameGalleryImage(a: GalleryImage, b: GalleryImage): boolean {
  return a.key === b.key && a.src === b.src && a.name === b.name && a.sizeBytes === b.sizeBytes
}

/** What a tool's images are called in the strip and the viewer. */
function toolImageLabel(entry: Entry): string {
  return entry.toolName ?? (entry.kind === 'tool_call' ? 'tool' : 'result')
}

type SegmentItem = RenderItem | { kind: 'imageGroup'; key: string; files: SessionFile[] }

/** Runs of two or more images shared back to back, folded into one grid item, so a
 *  batch of screenshots reads as one compact block rather than a card per line. */
function groupSharedImages(items: RenderItem[]): SegmentItem[] {
  const out: SegmentItem[] = []
  let run: Extract<RenderItem, { kind: 'file' }>[] = []
  const flush = () => {
    if (run.length >= 2) out.push({ kind: 'imageGroup', key: run[0]!.key, files: run.map((it) => it.file) })
    else out.push(...run)
    run = []
  }
  for (const it of items) {
    if (it.kind === 'file' && mayDrawAsImage(it.file.media_type)) {
      run.push(it)
      continue
    }
    flush()
    out.push(it)
  }
  flush()
  return out
}

/** One segment's content: its notification chip, then per item — reasoning and
 *  narration as collapsed asides, prose through ProseBody, errors as chips.
 *  A group can start in an earlier segment than its live step. */
function SegmentContent({
  segment,
  liveAssistant,
  unansweredItems,
  narrationGroups,
  foldStatusLines,
  markdown,
  onActivateSessionRef,
}: {
  segment: SpanSegment
  liveAssistant: Extract<RenderItem, { kind: 'assistant' }> | null
  /** The live reply's items since its last answer, whose boxes stand open. */
  unansweredItems: ReadonlySet<RenderItem>
  narrationGroups: ReturnType<typeof adjacentNarrationGroups>
  /** Fold a short answer into a Status aside: true for every segment but the span's
   *  last, so the newest status line stays readable until the next one arrives. */
  foldStatusLines: boolean
  markdown: boolean
  onActivateSessionRef: (kind: string, refId: string) => void
}) {
  return (
    <>
      {segment.notification && <NotificationChip text={segment.notification} ts={segment.ts} />}
      {groupSharedImages(segment.items).map((it) => {
        if (it.kind === 'marker') return <CompactBoundary key={it.key} ts={it.ts} />
        if (it.kind === 'conversationRestored') return <ConversationRestoredNotice key={it.key} ts={it.ts} text={it.text} />
        if (it.kind === 'runChange') return <RunChangeLine key={it.key} item={it} onActivateSessionRef={onActivateSessionRef} />
        if (it.kind === 'imageGroup') return <SharedImageGrid key={it.key} files={it.files} />
        if (it.kind === 'file') return <SharedFileCard key={it.key} file={it.file} />
        if (it.kind === 'action') return <SessionActionEntry key={it.key} action={it.action} />
        if (it.kind !== 'assistant') return null
        const narration = narrationGroups.get(it)
        return (
          <Fragment key={it.key}>
            {it.thinking && (
              <Aside
                variant="reasoning"
                text={it.thinking}
                live={unansweredItems.has(it)}
                growing={it === liveAssistant && !it.narration}
              />
            )}
            {narration && (
              <Aside
                variant="narration"
                text={narration.text}
                live={unansweredItems.has(narration.last)}
                growing={narration.last === liveAssistant}
                count={narration.count}
              />
            )}
            {it.prose && foldStatusLines && it.errors.length === 0 && isStatusLine(it.prose) ? (
              <Aside variant="status" text={it.prose.trim()} />
            ) : it.prose && (
              <ProseBody
                text={it.prose}
                markdown={markdown}
                onActivateSessionRef={onActivateSessionRef}
                writtenAt={it.ts}
              />
            )}
            {it.errors.map((e) => (
              <EntryBody
                key={e.id}
                entry={e}
                view="turns"
                turnHasText={true}
                markdown={markdown}
                onActivateSessionRef={onActivateSessionRef}
              />
            ))}
          </Fragment>
        )
      })}
    </>
  )
}

/** Whether an answer that is not the span's last reads as a status line — "waiting
 *  for runs 4–6", "the sweeps are still running" — and folds into a Status aside.
 *  One paragraph of at most 300 characters: measured 2026-10-22 over 2330 sessions,
 *  that took 72 of the 154 answers ahead of a span's last segment, nearly all of
 *  them status lines; the few short facts among them ("Pushed as …@12dcebe") stay
 *  one click away. Nothing longer was a status line. */
function isStatusLine(prose: string): boolean {
  const text = prose.trim()
  return text.length <= 300 && !text.includes('\n')
}

/** ONE message row for a whole response span (owner-designed, 2026-08-25): one
 *  header, and each segment in order — its notification chip at the seam it
 *  explains, its reasoning and narration folded, its answer at full prose weight,
 *  or, ahead of the last segment, folded into a Status aside when it is a short
 *  status line (isStatusLine).
 *  Keyed by the span's FIRST turn id, which growing never changes.
 *
 *  Until 2026-10-21 every segment but the last folded into one "N progress
 *  reports" group. That hid answers: in br_1792035273491008381 a two-line note
 *  after a late upload became the last segment and the findings went behind the
 *  fold. Measured over 2330 sessions, no rule on what opened the next segment
 *  told a status line from an answer — "fold a segment when the next one is a
 *  task's first completion" would have hidden 55 answers over 500 characters,
 *  39 of them the first reply to the person's own message. So every segment's
 *  answer shows, as Claude Code's own terminal shows every turn's text. */
export function SpanRow({
  rowKey,
  segments,
  agentName,
  streaming,
  markdown,
  sourceNamesForEntries,
  onActivateSessionRef,
  latest = false,
}: {
  /** The key this row is drawn under (`transcriptRows`). */
  rowKey: string
  segments: SpanSegment[]
  agentName: string
  streaming: boolean
  markdown: boolean
  sourceNamesForEntries: (entryIds: string[]) => string[]
  onActivateSessionRef: (kind: string, refId: string) => void
  latest?: boolean
}) {
  const arriving = useArrivingRow(rowKey, latest)
  const mentions = useReplyFileMentions(segments)
  const { placedInProse } = useContext(SessionActionsContext)
  const visibleSegments = segments.map(segment => ({
    ...segment,
    items: segment.items.filter(item => {
      if (item.kind === 'action') return showsActionAtOffer(item.action, placedInProse)
      if (item.kind !== 'file') return true
      return mentions.uploads.get(item.file.file_id) === item && !mentions.first.has(item.file.file_id)
    }),
  }))
  const narrationGroups = adjacentNarrationGroups(visibleSegments)
  const final = visibleSegments[visibleSegments.length - 1]!
  const finalLast = [...final.items].reverse().find((it) => it.kind === 'assistant')
  const lastAssistant = finalLast && finalLast.kind === 'assistant' ? finalLast : null
  const asideLive = streaming && !!(lastAssistant?.thinking || lastAssistant?.narration)
  const unansweredItems = streaming ? itemsSinceLastAnswer(final.items) : new Set<RenderItem>()
  // Only the final segment decides whether the row reads as failed. An earlier
  // segment's error shows in that segment, as a chip. Coloring the whole row for one
  // made a successful answer read as a failure when an interrupt left a 138 ms errored
  // turn in front of it (br_1790618948251389077, 2026-09-28).
  const finalSegmentHasError = final.items.some((it) => it.kind === 'assistant' && it.errors.length > 0)
  const headerTs = segments[0]!.ts

  return (
    <div
      className={`bc-turns-item bc-turns-assistant${finalSegmentHasError ? ' bc-turns-error' : ''}${streaming ? ' bc-turns-streaming' : ''} ${styles.vrow}`}
      data-entry-ids={segments.flatMap((seg) => seg.items.flatMap((it) => (it.kind === 'assistant' || it.kind === 'user' ? it.entryIds : []))).join(' ')}
      {...rowMarks(latest, arriving)}
    >
      <div className="bc-turns-meta">
        <span className="bc-turns-actor">{agentName}</span>
        <span className="bc-turns-ts">{formatHMS(headerTs)}</span>
        {lastAssistant?.usage && <UsageLine usage={toBridgeUsage(lastAssistant.usage)} />}
        <SourcesTag names={sourceNamesForEntries(lastAssistant?.entryIds ?? [])} />
        {asideLive && lastAssistant?.thinking && !lastAssistant.narration && (
          <span className="bc-turns-aside-tag bc-turns-aside-reasoning">reasoning…</span>
        )}
        {asideLive && lastAssistant?.narration && (
          <span className="bc-turns-aside-tag bc-turns-aside-narration">narration…</span>
        )}
        {streaming && !asideLive && <span className="bc-turns-streaming-tag">streaming…</span>}
      </div>
      <ReplyFileMentions.Provider value={mentions}>
        {visibleSegments.map((seg, i) => (
          <SegmentContent
            key={`${seg.turnId}:${i}`}
            segment={seg}
            liveAssistant={streaming ? lastAssistant : null}
            unansweredItems={unansweredItems}
            narrationGroups={narrationGroups}
            foldStatusLines={seg !== final}
            markdown={markdown}
            onActivateSessionRef={onActivateSessionRef}
          />
        ))}
      </ReplyFileMentions.Provider>
    </div>
  )
}

/** Assistant/user prose, rendered as markdown (with ref-chip linkification) or as plain
 *  text when the markdown toggle is off. Shared by the `text` and sole-source `result`
 *  cases so an all-`result` agent transcript renders with the same markdown treatment as
 *  a streamed one (headings, lists, links) rather than a flat block. */
//
// Memoized, and its markdown `components` map is built once per activation handler.
// Parsing is the cost here (gfm, ref chips and vibes over the whole text), and it used
// to run for every mounted row on every render of the list — every streamed event and
// every session-list poll — for text that had not changed. The inline `components`
// object was also a new `ref-chip` component TYPE each render, so React unmounted and
// remounted every reference chip, closing any chip panel that was open.
export const ProseBody = memo(function ProseBody({
  text,
  markdown,
  onActivateSessionRef,
  writtenAt,
}: {
  text: string
  markdown: boolean
  onActivateSessionRef: (kind: string, refId: string) => void
  /** When the message was written; a file chip in it says so when the file changed
   *  after this. */
  writtenAt: string
}) {
  const { sessionId } = useToolContext()
  const fileMentionPlace = useMemo(() => ({ sessionId, writtenAt }), [sessionId, writtenAt])
  const components = useMemo(
    () =>
      ({
        ...referenceStructureComponents,
        'ref-chip': (props: RefChipProps) => (
          <RefChip {...props} onActivate={onActivateSessionRef} />
        ),
        // An agent that pastes a shared file's content address as a picture or a link
        // has named a record: draw the record's chip, not a bare picture or address.
        img: ({ src, alt }: { src?: unknown; alt?: string }) =>
          typeof src === 'string' && src ? <ProseImage src={src} alt={alt ?? ''} /> : alt,
        a: ({ node: _node, href, children, ...rest }: { node?: unknown; href?: string; children?: ReactNode }) =>
          href ? <ProseLink href={href} anchorProps={rest}>{children}</ProseLink> : children,
      }) as unknown as MdComponents,
    [onActivateSessionRef],
  )
  const sessionFiles = useContext(SessionFilesContext)
  const sessionFileIds = useMemo(() => [...(sessionFiles?.keys() ?? [])], [sessionFiles])
  const remarkPlugins = remarkPluginsFor(useResolvableIdPatterns(), sessionFileIds)
  const { api } = useChatContext()

  // Markdown strips unknown schemes before ProseLink and ProseImage see them.
  // Only a file shared in this chat can give a sandbox path a browser address.
  function proseUrl(url: string) {
    if (!/^sandbox:/i.test(url)) return defaultUrlTransform(url)
    const local = localPathOfLink(url.slice('sandbox:'.length))
    if (!local || !sessionFiles) return undefined
    const match = sessionFileAtLocalPath(sessionFiles.values(), local.path, writtenAt)
    return match && api.sessionFileContentUrl(match.file.session_id, match.file.file_id)
  }
  // The plain-text toggle wins, and it takes the vibes with it: TXT is the "show me
  // exactly what the model sent" mode, and a rail drawn beside unparsed source would be
  // claiming a structure the user just asked not to have interpreted.
  if (!markdown) return <div className="bc-turns-text">{text}</div>
  return (
    <div className={`bc-turns-text bc-turns-md ${styles.vibeProse}`}>
      <FileMentionPlaceContext.Provider value={fileMentionPlace}>
        <ReactMarkdown remarkPlugins={remarkPlugins} components={components} urlTransform={proseUrl}>
          {text}
        </ReactMarkdown>
      </FileMentionPlaceContext.Provider>
    </div>
  )
})

/** Renders one entry by kind, respecting the view. Assistant/user prose as markdown (or
 *  plain text when the markdown toggle is off); thinking/narration as collapsed asides;
 *  tool blocks with their command input + output; errors as a styled chip. In the Turns
 *  view, envelope kinds (`result`/`meta`) never emit raw JSON — a sole-source `result`
 *  renders its prose, everything else renders nothing. The Raw view keeps the raw JSON as
 *  the audit surface. */
function EntryBody({
  entry,
  view,
  turnHasText,
  markdown,
  onActivateSessionRef,
  resultedToolIds,
}: {
  entry: Entry
  view: 'turns' | 'raw'
  turnHasText: boolean
  markdown: boolean
  onActivateSessionRef: (kind: string, refId: string) => void
  /** Tool ids with a result in the loaded model. Optional, and safely so: the only
   *  branch that reads it is the tool one, which is reachable from Raw alone — the
   *  Turns view drops tool entries before they get here and its one call site passes
   *  `error` entries. Absent therefore cannot mean "every tool looks finished" on a
   *  surface that draws tools. */
  resultedToolIds?: ReadonlySet<string>
}) {
  switch (entry.kind) {
    case 'text':
      return (
        <>
          <ProseBody text={entry.text ?? ''} markdown={markdown} onActivateSessionRef={onActivateSessionRef} writtenAt={entry.ts} />
          {entry.recovered && (
            <span className={styles.recoveredMarker}>↻ recovered after stream interruption</span>
          )}
        </>
      )
    case 'error': {
      const isTerminal = entry.code ? TERMINAL_ERROR_CODES.has(entry.code) : false
      const chipClass =
        entry.retryable && !isTerminal ? styles.errorChipRetryable : styles.errorChipTerminal
      return (
        <div className={`${styles.errorChip} ${chipClass}`}>
          <span aria-hidden>⚠</span>
          {entry.code && <span className={styles.errorChipCode}>{entry.code}</span>}
          <span>{entry.text ?? 'error'}</span>
          {entry.statusCode ? (
            <span className={styles.errorChipStatus}>· {entry.statusCode}</span>
          ) : null}
          {entry.retryable ? <span className={styles.errorChipStatus}>· retryable</span> : null}
        </div>
      )
    }
    case 'thinking':
      return <Aside variant="reasoning" text={entry.text ?? ''} />
    case 'tool_call':
      // bridge-ui's own tool renderers — Bash, Grep, Web, File and
      // Edit/Write/MultiEdit/NotebookEdit — reached through `toToolEvent`, which had
      // been written and left wired to nothing.
      //
      // What this replaces: the tool's name over one or two `JSON.stringify` blocks. It
      // was honest and nearly unreadable — an Edit call rendered as its `old_string` and
      // `new_string` escaped into a single line, which is the exact payload a diff
      // exists to make legible. `EditRenderer` and `BashRenderer` additionally fetch
      // `/sessions/{id}/tools/{tool_id}/snapshots` and draw a real before/after diff,
      // which no amount of pretty-printing here could have produced.
      //
      // `ToolItem` rather than `ToolsSection`: the section groups a whole turn's tools
      // behind one collapsible header, which is Thread's shape because Thread's row IS
      // the turn. Raw's row is the ENTRY, so the unit here is one card. Each starts
      // collapsed, which also keeps this from making Raw's per-turn virtualized children
      // much taller than they already are.
      return <EntryToolCall entry={entry} resultedToolIds={resultedToolIds ?? EMPTY_TOOL_IDS} />
    case 'file':
      return entry.sessionFile ? <SharedFileCard file={entry.sessionFile} /> : null
    case 'action':
      return entry.sessionAction ? <SessionActionEntry action={entry.sessionAction} /> : null
    case 'tool_result':
      // ⚠️ A result is NOT a second tool card, and making it one was a real fault before
      // it was a failing test. A cold-loaded model keeps the call and the result as two
      // rows; rendering both through `ToolItem` drew the same Edit twice, and the second
      // card had no `input` at all — so `EditRenderer` took its FETCH path (no fast-path
      // payload to diff), asked the server for snapshots a second time, and drew a
      // header over nothing. Two cards for one tool call, one of them empty, plus a
      // wasted round trip per tool on every cold load.
      //
      // The row stays, because Raw is the audit surface and one row per event is its
      // whole contract. It just renders as what it is: the output.
      return <EntryToolResult entry={entry} />
    case 'result':
      // Collapsed Turns view: a sole-source result (an all-`result` agent transcript)
      // renders its prose; every other result is redundant metadata and shows nothing —
      // never its raw JSON envelope. The Raw audit view shows the envelope.
      if (view === 'turns') {
        return !turnHasText && entry.text ? (
          <ProseBody text={entry.text} markdown={markdown} onActivateSessionRef={onActivateSessionRef} writtenAt={entry.ts} />
        ) : null
      }
      return (
        <>
          {entry.text ? (
            <ProseBody text={entry.text} markdown={markdown} onActivateSessionRef={onActivateSessionRef} writtenAt={entry.ts} />
          ) : null}
          {entry.raw !== undefined && <CappedText className={styles.entryPre} text={stringify(entry.raw)} />}
        </>
      )
    case 'system':
      // A narration system entry renders as a collapsed aside; any other subtype is
      // informational text. Never raw JSON.
      if (entry.subtype && entry.subtype.includes('narration')) {
        return <Aside variant="narration" text={entry.text ?? ''} />
      }
      if (entry.text) return <div className="bc-turns-text">{entry.text}</div>
      return null
    default:
      // `meta` + any unknown envelope kind. Turns is conversation-only (the gate already
      // dropped these); the Raw audit view shows the text or the raw JSON.
      if (view !== 'raw') return null
      if (entry.text) return <div className="bc-turns-text">{entry.text}</div>
      if (entry.raw !== undefined) return <CappedText className={styles.entryPre} text={stringify(entry.raw)} />
      return null
  }
}

/** A tool call in the Raw view. A reading page carries its input shortened; the card
 *  shows the preview and loads the whole entry when asked. */
function EntryToolCall({ entry, resultedToolIds }: { entry: Entry; resultedToolIds: ReadonlySet<string> }) {
  const { sessionId } = useToolContext()
  const full = useFullEntry(sessionId || null, entry)
  return (
    <>
      <ToolItem tool={toToolEvent(full.entry)} running={isToolRunning(full.entry, resultedToolIds)} />
      {entry.toolResultImages && (
        <ToolResultImageStrip sessionId={sessionId || null} entryId={entry.id} images={entry.toolResultImages} toolName={toolImageLabel(entry)} />
      )}
      <ShortenedPayloadBar
        entry={entry}
        shortened={full.shortened}
        loading={full.loading}
        error={full.error}
        loadFull={full.loadFull}
      />
    </>
  )
}

/** A tool result in the Raw view. The row stays one row per event — see the
 *  `tool_result` case above — and its output is drawn capped, with the server's
 *  shortening loadable. */
function EntryToolResult({ entry }: { entry: Entry }) {
  const { sessionId } = useToolContext()
  const full = useFullEntry(sessionId || null, entry)
  const result = full.entry.toolResult
  return (
    <div className={styles.entryTool}>
      <span className={styles.entryToolName}>{entry.toolName ?? 'result'}</span>
      {result !== undefined && (
        // A string passes through as text. `stringify` would wrap it in quotes and
        // turn its newlines into `\n`, which is what made a Bash result unreadable —
        // and tool output is mostly strings that are already meant to be read.
        <CappedText
          className={styles.entryPre}
          text={typeof result === 'string' ? result : stringify(result)}
        />
      )}
      {entry.toolResultImages && (
        <ToolResultImageStrip sessionId={sessionId || null} entryId={entry.id} images={entry.toolResultImages} toolName={toolImageLabel(entry)} />
      )}
      <ShortenedPayloadBar
        entry={entry}
        shortened={full.shortened}
        loading={full.loading}
        error={full.error}
        loadFull={full.loadFull}
      />
    </div>
  )
}

function stringify(value: unknown): string {
  if (typeof value === 'string') return value
  try {
    return JSON.stringify(value, null, 2)
  } catch {
    return String(value)
  }
}
