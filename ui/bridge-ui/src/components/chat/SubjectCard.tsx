import type { JSX, ReactNode } from 'react'
import type { Project } from '@kayushkin/project-store-types'
import { standingCountsInFull } from '../../sessionTeams'
import { subjectSections, type SubjectCard as SubjectCardOfChats, type SubjectChat } from '../../subjectCards'
import { ClosedSidebarCardRows, SidebarCardSections, SidebarCardStrip } from './SidebarCard'
import styles from './Chat.module.css'

// The open chats about one subject, as one card in the place of the newest of them. The
// rules are in `src/subjectCards.ts`; the rows are the list's own, handed in.

export function SubjectCard({
  card,
  projects,
  open,
  finishedToggled,
  chatsOnScreen,
  pageAddress,
  chatRows,
  onToggle,
  onToggleFinished,
  onOpenPage,
}: {
  card: SubjectCardOfChats
  projects: readonly Project[]
  open: boolean
  /** Whether a person turned the list of finished chats from how it starts. */
  finishedToggled: boolean
  /** The chat on screen, which a closed card keeps in sight. It lists no other: how many
   *  wait is in its counts. */
  chatsOnScreen: readonly SubjectChat[]
  pageAddress: string | null
  /** A chat's place in the list: its row and what stands under it, or its team's card. */
  chatRows: (chat: SubjectChat) => ReactNode
  onToggle: () => void
  onToggleFinished: () => void
  onOpenPage: () => void
}): JSX.Element {
  const { subject, chats } = card
  const { sections, finished } = subjectSections(card, projects)
  return (
    <section
      className={`bc-sidebar-card bc-subject-card ${styles.sidebarCard} ${styles.subjectCard}`}
      data-project-id={subject.id}
      data-open={open ? '' : undefined}
      aria-label={`Chats about ${subject.name}`}
    >
      <SidebarCardStrip
        title={
          <span className={`bc-subject-card-name ${styles.subjectCardName}`}>
            <span className={styles.subjectCardIcon} aria-hidden>
              ▦
            </span>
            {subject.name}
          </span>
        }
        rows={chats}
        open={open}
        toggleLabel={`${open ? 'Hide' : 'Show'} the ${chats.length} chats about ${subject.name}: ${standingCountsInFull(chats)}`}
        pageAddress={pageAddress}
        pageOpen={false}
        pageLabel={`Open project ${subject.name}`}
        pageHoverLabel="Open the project"
        onToggle={onToggle}
        onOpenPage={onOpenPage}
      />
      {open ? (
        <SidebarCardSections
          sections={sections.map(({ heading, chats: rows }) => ({ heading, rows }))}
          unnamedSectionLabel="Chats"
          finished={finished}
          finishedToggled={finishedToggled}
          drawRow={chatRows}
          onToggleFinished={onToggleFinished}
        />
      ) : (
        <ClosedSidebarCardRows rows={chatsOnScreen} drawRow={chatRows} />
      )}
    </section>
  )
}
