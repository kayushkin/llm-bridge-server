// A principal's sticker (sheet 5 of the reference chip mockups): initials and
// name, its kind, administrator or disabled, its email, the groups it is in (or
// a group's members) as chips of their own, and how many cards it is on, read
// from the issues store when the sticker is pinned. Grants, Sessions and
// Assigned cards are not here yet: whether a sticker's actions come with its
// rows is open question 4 of the reference chips note.

import { useState, type JSX } from 'react'
import type { ResolvedRefMatch } from '@kayushkin/chat-core'
import type { Principal } from '@kayushkin/principal-store-types'
import { useBridgeConfig } from '../../context'
import { principalInitials } from '../../referenceStickers'
import { useStickerRead } from '../../useStickerRead'
import { useReferenceTypeChip } from './GenericReferenceChip'
import { RefChip, RefRow } from './RefChip'
import { ReferenceChip } from './ReferenceChip'

/** How many related principals show before the rest fold behind "+N". */
const PRINCIPALS_SHOWN_FOLDED = 3

export function PrincipalReferenceChip({
  refId,
  match,
  className,
}: {
  refId: string
  match: ResolvedRefMatch
  className?: string
}): JSX.Element {
  const { chip } = useReferenceTypeChip(refId, match, className)
  const principal = match.data as Principal
  return (
    <ReferenceChip {...chip}>
      <PrincipalPanel principal={principal} />
    </ReferenceChip>
  )
}

function PrincipalPanel({ principal }: { principal: Principal }): JSX.Element {
  const { issuesBasePath } = useBridgeConfig()
  const assignmentsPath = issuesBasePath
    ? `${issuesBasePath}/assignments?principal_id=${encodeURIComponent(principal.id)}`
    : ''
  const assignments = useStickerRead<unknown[]>(assignmentsPath)
  const initials = principalInitials(principal.display_name)
  return (
    <div className="ref-chip-sticker ref-chip-sticker-principal">
      <div className="ref-chip-sticker-lead">
        {initials && (
          <span className="ref-chip-sticker-avatar" aria-hidden>
            {initials}
          </span>
        )}
        <div>
          <div className="ref-chip-sticker-name">{principal.display_name || principal.id}</div>
          <div className="ref-chip-sticker-facts">
            <span>{principal.kind}</span>
            {principal.is_administrator && <span className="ref-chip-sticker-badge ref-chip-sticker-badge-on">administrator</span>}
            {principal.disabled_at > 0 && <span className="ref-chip-sticker-badge ref-chip-sticker-badge-off">disabled</span>}
          </div>
        </div>
      </div>
      {principal.email && <RefRow label="Email" value={principal.email} />}
      {principal.groups && principal.groups.length > 0 && <RelatedPrincipals label="Groups" principals={principal.groups} />}
      {principal.members && principal.members.length > 0 && <RelatedPrincipals label="Members" principals={principal.members} />}
      {assignmentsPath && (
        <div className="ref-chip-panel-row">
          <span className="ref-chip-panel-label">Cards</span>
          <span className="ref-chip-panel-value">
            {assignments.answer
              ? assignments.answer.length === 1
                ? 'assigned to 1 card'
                : `assigned to ${assignments.answer.length} cards`
              : assignments.error
                ? <span className="ref-chip-panel-error">Couldn’t read its cards: {assignments.error}</span>
                : 'reading…'}
          </span>
        </div>
      )}
    </div>
  )
}

/** Groups or members as chips, the first few shown and the rest behind "+N". */
function RelatedPrincipals({ label, principals }: { label: string; principals: readonly Principal[] }): JSX.Element {
  const [unfolded, setUnfolded] = useState(false)
  const shown = unfolded ? principals : principals.slice(0, PRINCIPALS_SHOWN_FOLDED)
  const folded = principals.length - shown.length
  return (
    <div className="ref-chip-panel-row">
      <span className="ref-chip-panel-label">{label}</span>
      <span className="ref-chip-panel-value ref-chip-sticker-chips">
        {shown.map((related) => (
          <RefChip key={related.id} kind="registered" refId={related.id} />
        ))}
        {folded > 0 && (
          <button type="button" className="ref-chip-panel-btn" onClick={() => setUnfolded(true)}>
            +{folded}
          </button>
        )}
      </span>
    </div>
  )
}
