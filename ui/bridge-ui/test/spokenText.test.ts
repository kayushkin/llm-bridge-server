import { describe, expect, it } from 'vitest'
import { isEchoOf, spokenText } from '../src/voice/spokenText'

describe('spokenText', () => {
  it.each([
    ['## The **plan** for _today_', 'The plan for today'],
    ['- [x] Water the ~~old~~ plants', 'Water the old plants'],
    ['> 2. Quoted *and* numbered', 'Quoted and numbered'],
    ['Read [the guide](https://example.com/a/b?c=1) first.', 'Read the guide first.'],
    ['See https://www.example.com/a/b?c=1.', 'See example.com.'],
    ['Run `npm test`, then `foo_bar()`.', 'Run npm test, then foo bar.'],
    ['It is in `/srv/app/src/voice/client.ts`.', 'It is in client.ts.'],
    ['Edit ~/projects/garden/plan.md now', 'Edit plan.md now'],
    ['A and/or B, 24/7', 'A and/or B, 24/7'],
    ['Done 🎉 — it works ✅', 'Done, it works'],
    ['Paris → Rome, ~3 hours', 'Paris to Rome, about 3 hours'],
    ['2 * 3 * 4 is 24', '2 * 3 * 4 is 24'],
    ['**Bold that ends in another sentence.', 'Bold that ends in another sentence.'],
    ['snake_case_name stays one thing', 'snake case name stays one thing'],
    ['---', ''],
    ['✅', ''],
    ['<details> open', 'open'],
  ])('%j is said %j', (written, said) => {
    expect(spokenText(written)).toBe(said)
  })

  it.each([
    ['I moved scheduler_job_000076 to noon.', 'I moved scheduler job 76 to noon.'],
    ['Ask br_1700000000000000001 about it.', 'Ask that session about it.'],
    ['The todo (3f2504e0-4f89-41d3-9a0c-0305e82c3301) is open.', 'The todo is open.'],
    ['repo:garden-planner is at garden-planner@8487d32a.', 'garden planner is at a commit in garden planner.'],
    ['prediction_000012@server_01JDABCDEF came true.', 'prediction 12 came true.'],
    ['Press session_action_000012 to deploy.', 'Press the button to deploy.'],
    ['[prediction_000012](ref:prediction_000012) is due.', 'prediction 12 is due.'],
    ['Commit 06c07a0f fixes it.', 'Commit that commit fixes it.'.replace('that commit', 'that commit')],
    ['Room 1234567 is free.', 'Room 1234567 is free.'],
  ])('ids: %j is said %j', (written, said) => {
    expect(spokenText(written)).toBe(said)
  })
})

describe('isEchoOf', () => {
  const readOut = 'The weather in Paris is sunny today, with a light wind from the west.'

  it('knows its own words, even when one was misheard', () => {
    expect(isEchoOf('weather in Paris is sunny today', readOut)).toBe(true)
    expect(isEchoOf('whether in Paris is sunny today', readOut)).toBe(true)
  })

  it('leaves a person’s words alone', () => {
    expect(isEchoOf('what about the weather tomorrow in Rome', readOut)).toBe(false)
    // Too short to tell, so it is the person's.
    expect(isEchoOf('sunny today', readOut)).toBe(false)
  })
})
