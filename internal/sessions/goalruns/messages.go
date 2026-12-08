package goalruns

import (
	"fmt"
	"strings"

	"github.com/kayushkin/llm-bridge/msg"
)

// projectGoalContext is what a run says about the project goal it serves:
// its statement and what done means there. Empty for a run that serves none.
type projectGoalContext struct {
	id        string
	statement string
	doneWhen  string
}

func (goal projectGoalContext) describe() string {
	if goal.id == "" {
		return ""
	}
	text := fmt.Sprintf("It serves the project goal %s: %s", goal.id, goal.statement)
	if strings.TrimSpace(goal.doneWhen) != "" {
		text += "\nThat goal is done when: " + goal.doneWhen
	}
	return text
}

// workingRules is the part every message to the agent ends with: how to
// work at this level, when to stop, and how to report.
func workingRules(rules persistenceRules) string {
	return rules.mission + "\n\n" + stopRule + "\n\n" + reportInstructions
}

// firstMessage starts a run: the objective, the project goal it serves, and
// the rules.
func firstMessage(run msg.GoalRun, rules persistenceRules, goal projectGoalContext) string {
	parts := []string{
		fmt.Sprintf("This is a goal run (%s, persistence %s). The objective:", run.ID, run.Persistence),
		run.Objective,
	}
	if described := goal.describe(); described != "" {
		parts = append(parts, described)
	}
	parts = append(parts, workingRules(rules))
	return strings.Join(parts, "\n\n")
}

// continuationMessage sends the agent back to work. decideAlone is set when
// the agent said it needs the person but the run has not yet stopped for that.
func continuationMessage(run msg.GoalRun, rules persistenceRules, summary string, decideAlone bool) string {
	parts := []string{
		fmt.Sprintf("Goal run %s: the check found the objective not finished yet.", run.ID),
		"Where it stands, as the check read your report: " + summary,
	}
	if decideAlone {
		parts = append(parts, "You said you need the person. They are not here: pick the most sensible default for that, note it, and go on. If only they can unblock you, say exactly what you need under \"Needs from the person\".")
	}
	parts = append(parts, "Carry on with what remains. The objective, as a reminder:", run.Objective, workingRules(rules))
	return strings.Join(parts, "\n\n")
}

// beyondMessage is a push run's extra pass once the objective is met.
func beyondMessage(run msg.GoalRun, rules persistenceRules) string {
	return strings.Join([]string{
		fmt.Sprintf("Goal run %s: the check reads the objective as met. Make one more pass around it before you finish:", run.ID),
		"- run the tests and checks that cover your work, and fix what they find;\n- handle the edge cases the objective implies;\n- tidy your work and remove anything left over;\n- finish small follow-ups that sit inside the objective.\nDo not widen the objective.",
		"The objective, as a reminder:", run.Objective,
		workingRules(rules),
	}, "\n\n")
}

// resumeMessage puts the agent back to work after a pause, a block or a
// raised limit, with the person's note when they gave one.
func resumeMessage(run msg.GoalRun, rules persistenceRules, note string) string {
	parts := []string{fmt.Sprintf("Goal run %s: the person resumed the run.", run.ID)}
	if strings.TrimSpace(note) != "" {
		parts = append(parts, "Their note:", note)
	}
	parts = append(parts, "Carry on with what remains. The objective:", run.Objective, workingRules(rules))
	return strings.Join(parts, "\n\n")
}

// undoneMessage sends the agent back after the person read its report and
// said the objective is not done.
func undoneMessage(run msg.GoalRun, rules persistenceRules, note string, goal projectGoalContext) string {
	parts := []string{
		fmt.Sprintf("Goal run %s: the person read your report and says the objective is not done.", run.ID),
		"What they say is missing:", note,
		"The objective:", run.Objective,
	}
	if described := goal.describe(); described != "" {
		parts = append(parts, described)
	}
	parts = append(parts, workingRules(rules))
	return strings.Join(parts, "\n\n")
}
