/** One agent as the bridge's `GET /agents?expanded=true` sends it: grouped by
 *  the harness it runs on (`harness`, with that harness's `harness_emoji`). */
export interface ExpandedAgent {
  name: string
  harness: string
  harness_emoji?: string
  emoji?: string
  is_default?: boolean
}

/** The agents grouped by harness, each group in the order the server sent. */
export function agentsByHarness<T extends ExpandedAgent>(agents: T[]): Record<string, T[]> {
  const grouped: Record<string, T[]> = {}
  for (const agent of agents) {
    const group = grouped[agent.harness] ?? (grouped[agent.harness] = [])
    group.push(agent)
  }
  return grouped
}

/** The icon of a harness's group: its default agent's harness emoji, else the
 *  first agent's, else that agent's own emoji. */
export function harnessGroupIcon(agents: ExpandedAgent[]): string {
  const shown = agents.find(agent => agent.is_default) ?? agents[0]
  return shown?.harness_emoji || shown?.emoji || ''
}
