import { describe, expect, it } from 'vitest'
import type { SessionPlacement } from '@kayushkin/llm-bridge-types'
import { placementHomeAway, placementTooltipLines } from '../src/sessionPlacement'

const placedAtHome: SessionPlacement = {
  session_id: 'br_1',
  instance_id: 'inst-cc-desktop',
  machine_id: 'm_desktop',
  machine_name: 'desktop',
  needs: [],
  decided_by: 'first_message',
  reason: 'a model read its first message: works on northwind-api; it works on northwind-api, whose home machine is desktop',
  candidates: [],
  decided_at: '2026-12-07T12:00:00Z',
  repositories: [{ repo_id: 7, name: 'northwind-api', home_machine_id: 'm_desktop', home_machine_name: 'desktop' }],
}

describe('placementHomeAway', () => {
  it('says nothing for a session running on its repository home', () => {
    expect(placementHomeAway(placedAtHome)).toBeNull()
    expect(placementTooltipLines(placedAtHome)).toEqual([`Placed: ${placedAtHome.reason}`])
  })

  it('names the repository and its home when the session runs elsewhere', () => {
    const away: SessionPlacement = { ...placedAtHome, machine_id: 'm_server', machine_name: 'server', away_from_home: true }
    expect(placementHomeAway(away)).toEqual({ repository: 'northwind-api', home: 'desktop' })
    expect(placementTooltipLines(away)[1]).toContain('northwind-api lives on desktop')
  })

  it('says nothing when the server marked it away but named no repository', () => {
    expect(placementHomeAway({ ...placedAtHome, repositories: [], away_from_home: true })).toBeNull()
  })
})
