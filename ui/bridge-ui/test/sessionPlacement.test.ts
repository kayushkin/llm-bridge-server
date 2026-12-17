import { describe, expect, it } from 'vitest'
import type { SessionPlacement } from '@kayushkin/llm-bridge-types'
import { placementHomeAway, placementTooltipLines, readSessionPlacementAnswer } from '../src/sessionPlacement'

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

describe('readSessionPlacementAnswer', () => {
  it('reads 204 as not recorded', async () => {
    expect(await readSessionPlacementAnswer(new Response(null, { status: 204 }))).toEqual({ state: 'not_recorded' })
  })

  it('reads the older 404 placement_not_recorded as not recorded', async () => {
    const res = new Response(JSON.stringify({ error: 'placement_not_recorded', message: 'session br_1 has no recorded placement' }), { status: 404 })
    expect(await readSessionPlacementAnswer(res)).toEqual({ state: 'not_recorded' })
  })

  it('fails on any other 404, naming its error', async () => {
    const res = new Response(JSON.stringify({ error: 'session_not_found' }), { status: 404 })
    await expect(readSessionPlacementAnswer(res)).rejects.toThrow('HTTP 404 session_not_found')
  })

  it('fails on a server error', async () => {
    await expect(readSessionPlacementAnswer(new Response('{}', { status: 500 }))).rejects.toThrow('HTTP 500')
  })

  it('reads 200 as the placement', async () => {
    expect(await readSessionPlacementAnswer(new Response(JSON.stringify(placedAtHome), { status: 200 }))).toEqual({ state: 'found', placement: placedAtHome })
  })
})
