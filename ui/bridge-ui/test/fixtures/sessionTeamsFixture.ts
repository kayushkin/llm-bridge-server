import type { SessionTeam, SessionTeamMember } from '@kayushkin/project-store-types'

// Made-up teams, in the shape `GET /session-teams` answers.

export function teamMember(sessionId: string, fields: Partial<SessionTeamMember> = {}): SessionTeamMember {
  return {
    session_id: sessionId,
    name: `Chat ${sessionId}`,
    is_chat: true,
    link: { lead_session_id: 'br_lead', basis: 'recruited', event_id: 7, words: 'This is the managing session', confidence: 0, decided_by: '', at: 1_790_000_000 },
    role: 'worker',
    doing_now: '',
    state: 'idle',
    working: false,
    waits_on_a_person: false,
    finished: false,
    finished_because: '',
    put_away: false,
    machine_name: 'laptop',
    spend_usd: 1,
    helpers: 0,
    helpers_working: 0,
    created_at: 1_790_000_000,
    updated_at: 1_790_000_000,
    ...fields,
  }
}

export function sessionTeam(members: SessionTeamMember[], lead: Partial<SessionTeamMember> = {}): SessionTeam {
  return {
    lead: teamMember('br_lead', { name: 'The lead', role: 'lead', link: { lead_session_id: '', basis: '', event_id: 0, words: '', confidence: 0, decided_by: '', at: 0 }, ...lead }),
    opening_request: 'Run a few chats for me tonight.',
    members,
  }
}
