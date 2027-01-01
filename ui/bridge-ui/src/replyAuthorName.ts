/** The name the transcript shows on the agent's replies: the character the session
 *  speaks as, else the name of the harness that runs it, else its raw id, else
 *  "assistant" when the session reports no harness at all. A reply another harness wrote,
 *  before a handoff, has that harness's name beside the character's. */
export function replyAuthorName(reply: {
  personaName: string | undefined
  harness: string | undefined
  harnessLabel: string | undefined
  sessionHarness: string | undefined
}): string {
  const harnessName = reply.harnessLabel || reply.harness || 'assistant'
  if (!reply.personaName) return harnessName
  return reply.harness !== reply.sessionHarness ? `${reply.personaName} (${harnessName})` : reply.personaName
}
