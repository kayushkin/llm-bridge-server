import type { JSX } from 'react'
import { continuationBasisText, type Continuation, type SessionContinuationsLookup } from '../../sessionContinuations'
import { tooltip } from '../../tooltip'
import { RefChip } from './RefChip'
import styles from './Chat.module.css'

/** Beside a chat's name in the header: the earlier chat it continues, as a chip that
 *  opens it. With several, the newest and how many more; the details menu has all. */
export function ContinuesChip({ lookup }: { lookup: SessionContinuationsLookup }): JSX.Element | null {
  if (lookup.state !== 'found') return null
  const [newest, ...others] = lookup.continuations.continues
  if (!newest) return null
  return (
    <span className={styles.continuesChip} data-continues={newest.session_id}>
      <span {...tooltip(`This chat continues an earlier one: ${continuationBasisText(newest.basis)}`)}>
        ↖<span className={styles.continuesWord}> continues</span>
      </span>
      <RefChip kind="session" refId={newest.session_id} />
      {others.length > 0 && <span>+{others.length}</span>}
    </span>
  )
}

/** In the details menu: every earlier chat this one continues, and every later one
 *  that continues it. */
export function ContinuationsSection({ lookup }: { lookup: SessionContinuationsLookup }): JSX.Element | null {
  if (lookup.state === 'loading') return null
  if (lookup.state === 'failed') {
    return (
      <div className={styles.detailsSection}>
        <span className={styles.detailsSectionLabel}>Continues</span>
        <span className="bc-placement-error">Could not read what it continues: {lookup.error}</span>
      </div>
    )
  }
  const { continues, continued_by } = lookup.continuations
  return (
    <>
      <ContinuationList label="Continues" continuations={continues} />
      <ContinuationList label="Continued by" continuations={continued_by} />
    </>
  )
}

function ContinuationList({ label, continuations }: { label: string; continuations: Continuation[] }): JSX.Element | null {
  if (continuations.length === 0) return null
  return (
    <div className={styles.detailsSection}>
      <span className={styles.detailsSectionLabel}>{label}</span>
      {continuations.map((continuation) => (
        <span key={continuation.session_id} className="bc-placement-related">
          <RefChip kind="session" refId={continuation.session_id} />{' '}
          <span className="bc-placement-dim">{continuationBasisText(continuation.basis)}</span>
        </span>
      ))}
    </div>
  )
}
