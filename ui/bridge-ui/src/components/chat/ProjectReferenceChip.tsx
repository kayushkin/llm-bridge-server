// The chip of a project, and its sticker (sheet 4 of the reference chip
// mockups).
//
// A pinned project shows its name; its stage as a badge; how many chats,
// repos and services it owns; what its filed chats have cost and when the
// last one moved; its goal; and its newest chats and its repos as chips.
// Rules in src/projectSticker.ts.
//
// The project itself comes with reference-store's answer. What it owns is read
// when the sticker is pinned: project-store's rollup (`GET /projects/{id}/rollup`)
// and the bridge's summaries of its filed chats, for their times and spend.
// Neither is read in a connected server's thread, where the project is that
// server's and this host's stores know nothing of it.
//
// The sheet's actions (New chat in project, Stage, Open cards) wait on open
// question 4 of the reference chips note: whether a sticker's actions come
// with its rows.

import { useEffect, useState, type JSX } from 'react'
import { useChatContext, type SessionSummary } from '@kayushkin/chat-core'
import type { Project, Rollup } from '@kayushkin/project-store-types'
import { useBridgeConfig } from '../../context'
import {
  filedChatSpendText,
  filedSessionsNewestFirst,
  lastFiledChatAt,
  projectLinkCountsText,
  projectStageState,
  projectStickerFooterText,
} from '../../projectSticker'
import { filedSessionSpend, projectRollupPath, repoMention, SESSION_ENTITY_TYPE, STREAM_KIND } from '../../projects'
import { referencePeekExcerpt } from '../../referenceChips'
import { tooltip } from '../../tooltip'
import { useStickerRead } from '../../useStickerRead'
import { StateBadge } from './NoteOrTodoReferenceChip'
import { RefChip, RefRow, timeAgo } from './RefChip'
import { ReferenceChip } from './ReferenceChip'
import { ReferenceChipIcon } from './ReferenceChipIcons'
import { useRefChipServer } from './refChipServer'

/** How many of the newest chats show before the rest fold behind "+N". */
const RECENT_CHATS_SHOWN = 3

/**
 * A project id, resolved by project-store: the project's name on the chip, its
 * stage and goal in the peek, and the sticker when pinned. Open goes to the
 * project's page in the chat's projects view, which reads
 * `?view=projects&project=` when the chat loads.
 */
export function ProjectRefChip({
  refId,
  project,
  className,
}: {
  refId: string
  project: Project
  className?: string
}): JSX.Element {
  const { routes } = useBridgeConfig()
  const server = useRefChipServer()
  const href = routes.chat ? `${routes.chat}?view=projects&project=${encodeURIComponent(refId)}` : ''
  const stage = project.stage.replace(/_/g, ' ')
  return (
    <ReferenceChip
      refId={refId}
      kind="project"
      typeName="Project"
      glyph={<ReferenceChipIcon name="project" />}
      label={project.name || refId}
      open={href ? { href } : null}
      className={className}
      peek={{ status: `${project.kind} · ${stage}`, content: project.goal ? referencePeekExcerpt(project.goal) : undefined }}
    >
      <ProjectSticker project={project} readsThisServer={!server} />
    </ReferenceChip>
  )
}

/** The summaries of the filed chats, read once the rollup names them. */
interface FiledChatSummariesRead {
  summaries: Map<string, SessionSummary> | null
  error: string | null
}

function useFiledChatSummaries(sessionIds: readonly string[]): FiledChatSummariesRead {
  const { api } = useChatContext()
  const [read, setRead] = useState<FiledChatSummariesRead>({ summaries: null, error: null })
  const key = sessionIds.join(',')

  useEffect(() => {
    setRead({ summaries: null, error: null })
    if (key === '') {
      setRead({ summaries: new Map(), error: null })
      return
    }
    const ids = key.split(',')
    let live = true
    api.getSummary({ sessionIds: ids, limit: ids.length }).then(
      (answer) => {
        if (live) setRead({ summaries: new Map(answer.sessions.map((s) => [s.sessionId, s])), error: null })
      },
      (failure: unknown) => {
        if (live) setRead({ summaries: null, error: failure instanceof Error ? failure.message : String(failure) })
      },
    )
    return () => {
      live = false
    }
  }, [api, key])

  return read
}

function ProjectSticker({ project, readsThisServer }: { project: Project; readsThisServer: boolean }): JSX.Element {
  const { projectsBasePath } = useBridgeConfig()
  const store = readsThisServer ? projectsBasePath : ''
  const rollup = useStickerRead<Rollup>(store ? projectRollupPath(store, project.id) : '')
  // Go writes an empty list as null.
  const links = rollup.answer?.links ?? []
  const repos = rollup.answer?.repos ?? []
  const sessionLinks = links.filter((link) => link.entity_type === SESSION_ENTITY_TYPE)
  const sessionIds = sessionLinks.map((link) => link.entity_ref)
  const chats = useFiledChatSummaries(sessionIds)
  const countsText = projectLinkCountsText(links)
  const spendText = chats.summaries ? filedChatSpendText(filedSessionSpend(sessionIds, chats.summaries)) : null
  const lastChat = chats.summaries ? lastFiledChatAt(sessionIds, chats.summaries) : null

  return (
    <div className="ref-chip-sticker ref-chip-sticker-project">
      <div className="ref-chip-sticker-name">{project.name || '(unnamed)'}</div>
      <div className="ref-chip-sticker-facts">
        <StateBadge state={projectStageState(project)} />
        {project.kind === STREAM_KIND && <span>stream</span>}
        {store && !rollup.answer && !rollup.error && <span>reading what it owns…</span>}
        {countsText && <span className="ref-chip-sticker-placement">{countsText}</span>}
        {spendText && <span>{spendText}</span>}
        {lastChat && <span {...tooltip(new Date(lastChat).toLocaleString())}>last chat {timeAgo(lastChat)}</span>}
      </div>
      {rollup.error && <div className="ref-chip-panel-error">Couldn’t read what it owns: {rollup.error}</div>}
      {project.goal && <div className="ref-chip-sticker-prose ref-chip-sticker-body">{project.goal}</div>}
      {project.done_when && <RefRow label="Done when" value={project.done_when} />}
      {project.parent_id && (
        <div className="ref-chip-panel-row">
          <span className="ref-chip-panel-label">Part of</span>
          <span className="ref-chip-panel-value ref-chip-sticker-chips">
            <RefChip kind="registered" refId={project.parent_id} />
          </span>
        </div>
      )}
      {sessionLinks.length > 0 && (
        <RecentChats
          sessionIds={chats.summaries || chats.error ? filedSessionsNewestFirst(sessionLinks, chats.summaries ?? new Map()) : null}
          error={chats.error}
        />
      )}
      {repos.length > 0 && (
        <>
          <div className="ref-chip-sticker-section-label">Repos</div>
          <div className="ref-chip-sticker-chips">
            {repos.map((repo) => (
              <RefChip key={repo.repo_store_id} kind="registered" refId={repoMention(repo.name)} />
            ))}
          </div>
        </>
      )}
      <div className="ref-chip-sticker-footer">{projectStickerFooterText(project)}</div>
    </div>
  )
}

/**
 * The newest filed chats as session chips, the rest behind "+N". Null
 * `sessionIds` means the order is still being read. When the summaries could
 * not be read, the chats are shown newest filing first, with the reason.
 */
function RecentChats({ sessionIds, error }: { sessionIds: string[] | null; error: string | null }): JSX.Element {
  const [unfolded, setUnfolded] = useState(false)
  const shown = sessionIds === null ? [] : unfolded ? sessionIds : sessionIds.slice(0, RECENT_CHATS_SHOWN)
  const folded = sessionIds === null ? 0 : sessionIds.length - shown.length
  return (
    <>
      <div className="ref-chip-sticker-section-label">Recent chats</div>
      {error && <div className="ref-chip-panel-error">Couldn’t read its chats’ times and spend: {error}</div>}
      {sessionIds === null ? (
        <div className="ref-chip-sticker-facts">reading its chats…</div>
      ) : (
        <div className="ref-chip-sticker-chips">
          {shown.map((sessionId) => (
            <RefChip key={sessionId} kind="session" refId={sessionId} />
          ))}
          {folded > 0 && (
            <button type="button" className="ref-chip-panel-btn" onClick={() => setUnfolded(true)} aria-label={`Show ${folded} more chats`}>
              +{folded}
            </button>
          )}
        </div>
      )}
    </>
  )
}
