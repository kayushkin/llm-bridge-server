import { useState, type ReactNode } from 'react'
import { AddressedButton } from '../AddressedButton'
import { LineIcon } from './LineIcon'
import { timeAgo } from '../../utils'
import styles from './Chat.module.css'

export interface SignalEntry {
  id: string
  title: string
  /** The address of the chat the entry is about, which a middle click on its heading
   *  opens in a new tab. A plain click unfolds the entry. */
  address: string | null
  preview: string
  updatedAt: string
  count: number
  content: ReactNode
}

/** Mount the form on first use and keep it mounted while closed. Its edited
 * options, drafts and any in-flight submission belong to this request. */
function SignalEntryView({ entry, open, toggle }: { entry: SignalEntry; open: boolean; toggle: () => void }) {
  const [visited, setVisited] = useState(open)
  if (open && !visited) setVisited(true)
  return (
    <article className={styles.signalEntry} data-signal-entry="" data-expanded={open}>
      <AddressedButton href={entry.address} role="button" className={styles.signalHeading} aria-expanded={open} onPress={toggle}>
        <span className={styles.signalSymbol}><LineIcon name="turns" /></span>
        <span className={styles.signalText}>
          <strong>{entry.title}</strong>
          {!open && <span className={styles.signalPreview}>{entry.preview}</span>}
        </span>
        {entry.count > 1 && <span className={styles.inboxCount}>{entry.count}</span>}
        <time dateTime={entry.updatedAt}>{timeAgo(entry.updatedAt)}</time>
        <LineIcon name="caret" />
      </AddressedButton>
      {visited && <div hidden={!open} className={styles.signalContent}>{entry.content}</div>}
    </article>
  )
}

export function SignalStack({ entries, label, initialOpen = false, controls }: {
  entries: SignalEntry[]
  label: string
  initialOpen?: boolean
  controls?: ReactNode
}) {
  // Once the person picks a card, a refresh that reorders the list must
  // leave their selection alone.
  const [expanded, setExpanded] = useState(() => new Set(initialOpen && entries.length ? [entries[0].id] : []))
  const anyOpen = entries.some(entry => expanded.has(entry.id))
  return (
    <section className={styles.signalsPageSection} aria-label={label}>
      <div className={styles.signalsPageSectionHead}>
        <h3 className={styles.signalsPageSectionTitle}>{label}</h3>
        {controls}
        {entries.length > 1 && (
          <button type="button" className="bc-ctrl-btn"
            onClick={() => setExpanded(new Set(anyOpen ? [] : entries.map(entry => entry.id)))}>
            {anyOpen ? 'Collapse all' : 'Expand all'}
          </button>
        )}
      </div>
      {entries.map(entry => (
        <SignalEntryView key={entry.id} entry={entry} open={expanded.has(entry.id)} toggle={() => {
          const next = new Set(expanded)
          if (!next.delete(entry.id)) next.add(entry.id)
          setExpanded(next)
        }} />
      ))}
    </section>
  )
}
