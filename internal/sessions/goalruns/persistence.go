package goalruns

import (
	"fmt"
	"strings"

	"github.com/kayushkin/llm-bridge/msg"
)

// persistenceRules is what one persistence level decides: how often the
// agent may be sent back, when its need for the person stops the run, and
// what the agent is told about working alone.
type persistenceRules struct {
	// continuations is the limit a run takes when its start names none.
	continuations int
	// needsPersonStopsAfter is how many checks in a row may find the agent
	// waiting on the person before the run stops for them.
	needsPersonStopsAfter int
	// stopsOnAnyQuestion stops the run for any question the agent asks the
	// person, needed or optional.
	stopsOnAnyQuestion bool
	// goesBeyond sends the agent one more pass once the objective is met.
	goesBeyond bool
	// mission is what the agent is told about how to work, with the
	// objective and with every message that sends it back.
	mission string
}

// The limits below are first guesses, not measured: change them once goal
// runs have a record of how many continuations real objectives take.
var persistenceRulesByLevel = map[msg.GoalRunPersistence]persistenceRules{
	msg.GoalRunCareful: {
		continuations:         3,
		needsPersonStopsAfter: 1,
		stopsOnAnyQuestion:    true,
		mission: strings.Join([]string{
			"Work through the objective.",
			"- When you meet a choice the objective does not settle, stop and ask the person, laying out the options and what you would pick.",
			"- When something fails, find the cause and try another way before you stop.",
			"- Check each part by running it.",
			"- Leave out irreversible or outward-facing steps the objective does not ask for: a deploy, a message to anyone, deleting anything.",
		}, "\n"),
	},
	msg.GoalRunSteady: {
		continuations:         10,
		needsPersonStopsAfter: 2,
		mission: strings.Join([]string{
			"Work through the whole objective in this run. The person is not reading progress updates.",
			"- When a step is finished, start the next one in the same run.",
			"- Settle small choices yourself with the most sensible default, and note each one.",
			"- Stop to ask only for what only the person can give: a product or design decision, credentials, access, a device you cannot reach.",
			"- When something fails, find the cause and try another way.",
			"- Check each part by running it, and fix what the check finds.",
			"- Leave out irreversible or outward-facing steps the objective does not ask for: a deploy, a message to anyone, deleting anything.",
		}, "\n"),
	},
	msg.GoalRunPush: {
		continuations:         30,
		needsPersonStopsAfter: 3,
		goesBeyond:            true,
		mission: strings.Join([]string{
			"Work through the whole objective in this run. The person is away.",
			"- When a step is finished, start the next one in the same run.",
			"- Decide everything you safely can with the best default, and list your decisions at the end.",
			"- When something blocks you, work around it. Stop only for what only the person can give: credentials, access, a device you cannot reach.",
			"- Check each part by running it, and fix what the check finds.",
			"- Leave out irreversible or outward-facing steps the objective does not ask for: a deploy, a message to anyone, deleting anything.",
		}, "\n"),
	},
}

// rulesOf reads a level's rules; an unknown level is an error, since the
// store holds only the three.
func rulesOf(persistence msg.GoalRunPersistence) (persistenceRules, error) {
	rules, known := persistenceRulesByLevel[persistence]
	if !known {
		return persistenceRules{}, fmt.Errorf("persistence %q is not one of %v", persistence, msg.GoalRunPersistences)
	}
	return rules, nil
}

// reportInstructions is how the agent ends a goal turn. Each line answers one
// question the checker asks, so the checker reads the agent's own words, and
// "nothing" is said out loud rather than left to be guessed.
const reportInstructions = `End your final message with these four lines:
- Done: what is finished.
- Verified: how you checked it (the command, test or file), or "not verified".
- Remaining: the parts of the objective you still have to do yourself, or "nothing".
- Needs from the person: what only the person can give before you can go on, or "nothing".
Steps the person takes after the work, such as trying it or reviewing it, are not remaining work unless the objective asks you to do them. Report what is true: unfinished work goes under Remaining.`

// stopRule tells the agent when to end its turn. It says nothing about the
// run sending it back: an agent told it will be continued stops after one step.
const stopRule = "Your final message is read by a check that decides whether the work is finished. Send it only when the whole objective is done and checked, or when you cannot go on without the person."
