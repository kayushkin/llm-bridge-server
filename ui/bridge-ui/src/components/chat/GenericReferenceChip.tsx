// The chip for a record whose type has no chip of its own, drawn from the
// type's row in reference-store's list: its glyph and name on the chip, and in
// the panel what the type is and the summary fields its row names. Open goes
// to the record's page, or the generic record page. And the chip for a record
// the signed-in person may not see, which shows only that. Rules in
// src/referenceChips.ts and src/referenceChipStates.ts.

import type { JSX } from 'react'
import { useReferenceTypes, type ResolvedRefMatch } from '@kayushkin/chat-core'
import { useBridgeConfig } from '../../context'
import {
  byteSizeText,
  referenceChipLabel,
  referencePageHref,
  referencePeekLines,
  referenceSummaryRows,
  referenceTypeName,
  shownReferenceId,
} from '../../referenceChips'
import { referenceChipState } from '../../referenceChipStates'
import { RefChip, RefRow } from './RefChip'
import { ReferenceChip } from './ReferenceChip'
import { ReferenceChipIcon } from './ReferenceChipIcons'
import { useRefChipServer } from './refChipServer'

export function GenericReferenceChip({
  refId,
  match,
  className,
}: {
  refId: string
  match: ResolvedRefMatch
  className?: string
}): JSX.Element {
  const types = useReferenceTypes()
  const { routes } = useBridgeConfig()
  const server = useRefChipServer()
  const type = types?.get(match.type)
  const label = referenceChipLabel(match, refId)
  const rows = referenceSummaryRows(type, match.data)
  const peekLines = referencePeekLines(rows)
  const state = referenceChipState(match, Date.now())
  // A page link from a connected server names that server's page, which this
  // site does not serve, so a chip there links nowhere.
  const href = server ? '' : referencePageHref(match, refId, routes.reference)
  const tooLargeBytes = match.data_too_large_bytes
  return (
    <ReferenceChip
      refId={refId}
      kind={match.type}
      typeName={referenceTypeName(match.type)}
      glyph={type?.glyph ?? '🔗'}
      label={label === refId ? shownReferenceId(refId) : label}
      state={state}
      appearance={state?.word === 'deleted' ? 'finished' : 'record'}
      open={href ? { href } : null}
      className={className}
      panelLabel="Reference details"
      peek={{
        content:
          tooLargeBytes !== undefined
            ? `Too large to show here (${byteSizeText(tooLargeBytes)}).`
            : peekLines.length > 0
              ? peekLines.map((line) => <div key={line}>{line}</div>)
              : undefined,
      }}
    >
      <div className="ref-chip-panel-title">{label}</div>
      {type?.description && <div className="ref-chip-panel-loading">{type.description}</div>}
      {tooLargeBytes !== undefined && (
        <div className="ref-chip-panel-note">
          This record is too large to show here ({byteSizeText(tooLargeBytes)}).{href ? ' Open it to read it.' : ''}
        </div>
      )}
      {rows.map((row) =>
        row.format === 'reference' ? (
          <div className="ref-chip-panel-row" key={row.label}>
            <span className="ref-chip-panel-label">{row.label}</span>
            <span className="ref-chip-panel-value">
              <RefChip kind="uuid" refId={row.text} />
            </span>
          </div>
        ) : row.format === 'url' ? (
          <div className="ref-chip-panel-row" key={row.label}>
            <span className="ref-chip-panel-label">{row.label}</span>
            <span className="ref-chip-panel-value">
              <a href={row.text} target="_blank" rel="noreferrer">
                {row.text}
              </a>
            </span>
          </div>
        ) : (
          <RefRow key={row.label} label={row.label || 'About'} value={row.text} />
        ),
      )}
    </ReferenceChip>
  )
}

/** A record that exists and that the signed-in person may not see: its type
 *  and id, and nothing about the record. */
export function RefusedReferenceChip({ refId, match }: { refId: string; match: ResolvedRefMatch }): JSX.Element {
  const typeWords = match.type.replace(/_/g, ' ')
  const shownId = shownReferenceId(refId)
  return (
    <ReferenceChip
      refId={refId}
      kind={match.type}
      typeName={referenceTypeName(match.type)}
      glyph={<ReferenceChipIcon name="lock" />}
      // A uuid says nothing of what it names, so its type goes before it; any
      // other id names its own type.
      label={shownId === refId ? refId : `${typeWords} ${shownId}`}
      note="no access"
      appearance="unreachable"
      className="ref-chip-refused"
      panelLabel="No access"
    >
      <div className="ref-chip-panel-note">You do not have access to this {typeWords}.</div>
    </ReferenceChip>
  )
}
