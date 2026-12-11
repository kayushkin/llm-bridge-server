// What the orchestrator says when it refuses. It runs inside llm-bridge-server
// and answers the server's envelope, {"error":{"code","message"}}; the
// standalone orchestratord it replaced answered {"error":"…"}, and a host
// that still proxies to orchestratord shows that shape until it moves over.

/** The reason in a refusal's body, in either shape, or undefined when the
 *  body carries none. */
export function orchestratorRefusalText(body: unknown): string | undefined {
  if (body === null || typeof body !== 'object' || !('error' in body)) return undefined
  const error = (body as { error: unknown }).error
  if (typeof error === 'string') return error || undefined
  if (error !== null && typeof error === 'object' && 'message' in error) {
    const message = (error as { message: unknown }).message
    if (typeof message === 'string' && message !== '') return message
  }
  return undefined
}
