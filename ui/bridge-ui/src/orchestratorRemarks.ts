import { readErrorBody } from '@kayushkin/chat-core'
import type { OrchestratorRemark } from './chatBriefSections'
import { refusalSaysAlreadyClosed } from './closeOpenItems'
import type { FetchFn } from './types'

// The orchestrator's remark routes, through the host's orchestrator path: the read
// (GET /remarks) and the close (POST /remarks/{id}/close). The signals page's cards,
// the chat's answer tray and the bulk closes all go through these.

/** GET /remarks: every open remark, or only one chat's when `sessionId` is given.
 *  The orchestrator answers open remarks oldest first. */
export function remarksPath(orchestratorBasePath: string, sessionId?: string): string {
  return sessionId === undefined
    ? `${orchestratorBasePath}/remarks`
    : `${orchestratorBasePath}/remarks?session_id=${encodeURIComponent(sessionId)}`
}

/** Closes one remark, recording `because` with it. A remark someone already closed
 *  counts as closed (`refusalSaysAlreadyClosed`); any other refusal throws with the
 *  status and the orchestrator's words. */
export async function closeOrchestratorRemark(
  apiFetch: FetchFn,
  orchestratorBasePath: string,
  remark: OrchestratorRemark,
  because: string,
): Promise<void> {
  const response = await apiFetch(`${orchestratorBasePath}/remarks/${encodeURIComponent(remark.id)}/close`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ because }),
  })
  if (response.ok) return
  const body = await readErrorBody(response)
  if (refusalSaysAlreadyClosed({ kind: 'close_remark', remark }, { status: response.status, body })) return
  throw new Error(`closing remark ${remark.id} answered ${response.status}${body.trim() === '' ? '' : `: ${body.trim()}`}`)
}
