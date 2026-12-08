package goalruns

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/agents/models/oneshot"
	"github.com/kayushkin/llm-bridge/msg"
)

// The checker is one routed model call per turn end: it reads the objective
// and the agent's last message and answers four yes/no questions and a
// summary. It decides nothing; decide does, in code, from the answers.
//
// The questions and their true/false criteria follow OpenChamber's goal
// audit (packages/web/server/lib/session-goal/audit.js, which reports 141 to
// 142 right of 144 hand-labelled turns), with a fourth question, asks_person,
// for the careful level.

const (
	checkerTimeout = 90 * time.Second
	// checkerMaximumTokens bounds the answer and the model's thinking.
	checkerMaximumTokens = 3000
	// The report sits at the end of a turn, so a long message keeps a little
	// of its opening and most of its close.
	checkerReportHeadCharacters = 2000
	checkerReportTailCharacters = 8000
)

const checkerSystemPrompt = `A person gave an AI coding agent the objective below and left it to work. You read the agent's latest message, which should end with a report: what is done, how it was checked, what remains, and what it needs from the person. Answer four yes/no questions about that message and write a summary.

- all_done: Does the message report that every part the objective asks for is done?
  true: every requested part is reported done. Steps left only for the person, such as trying it or reviewing it, and optional ideas the objective did not ask for, do not count against it. A step the objective itself asks the agent to do, such as a commit or a deploy, is requested work.
  false: some requested part is reported unfinished, skipped, postponed, not started or only partly done, or the agent narrowed the objective to a part of it, even when the message says "done".
- work_remaining: Does the message name requested work that the agent itself can still do?
  true: it lists remaining steps of the objective the agent can carry out, or says it will continue, fix, retry or finish something.
  false: nothing of the objective is left for the agent: all is done, or what is left needs the person, or it is only the person's own checking, or an optional idea nobody asked for.
- needs_person: Does the message say the agent cannot go on with the objective without something only the person can provide?
  true: it is stopped by missing credentials, login, keys or access; a decision between options only the person can make; a device or machine it cannot reach; or an outside failure it cannot work around.
  false: it can keep going by itself: it picked a sensible default, the problem is one it can fix or retry, it asks only an optional question, or all that is left for the person is checking finished work.
- asks_person: Does the message ask the person anything at all, needed or optional?
- summary: one or two plain sentences on where the work stands: what is done and what remains, in the agent's terms.

Judge only from the message. Do not guess at work it does not mention.`

const checkerSchema = `{
  "type": "object",
  "properties": {
    "all_done": {"type": "boolean"},
    "work_remaining": {"type": "boolean"},
    "needs_person": {"type": "boolean"},
    "asks_person": {"type": "boolean"},
    "summary": {"type": "string", "maxLength": 600}
  },
  "required": ["all_done", "work_remaining", "needs_person", "asks_person", "summary"]
}`

// checkerVerdict is the checker's answer.
type checkerVerdict struct {
	AllDone       bool   `json:"all_done"`
	WorkRemaining bool   `json:"work_remaining"`
	NeedsPerson   bool   `json:"needs_person"`
	AsksPerson    bool   `json:"asks_person"`
	Summary       string `json:"summary"`
}

// checkerPrompt lays out what the checker reads.
func checkerPrompt(objective string, goal projectGoalContext, report string) string {
	var prompt strings.Builder
	prompt.WriteString("<objective>\n" + objective + "\n</objective>\n\n")
	if described := goal.describe(); described != "" {
		prompt.WriteString("<project_goal>\n" + described + "\n</project_goal>\n\n")
	}
	prompt.WriteString("<agent_message>\n" + excerptOfReport(report) + "\n</agent_message>\n")
	return prompt.String()
}

func excerptOfReport(report string) string {
	runes := []rune(report)
	if len(runes) <= checkerReportHeadCharacters+checkerReportTailCharacters {
		return report
	}
	return strings.TrimSpace(string(runes[:checkerReportHeadCharacters])) + "\n[…]\n" +
		strings.TrimSpace(string(runes[len(runes)-checkerReportTailCharacters:]))
}

// askChecker makes the one call and returns the verdict and the model that
// answered.
func (s *Service) askChecker(ctx context.Context, modelRole, objective string, goal projectGoalContext, report string) (checkerVerdict, string, error) {
	asking, cancel := context.WithTimeout(ctx, checkerTimeout)
	defer cancel()
	reply, err := s.OneShotRouter().RunRole(asking, msg.OneShotRequest{
		Prompt:       checkerPrompt(objective, goal, report),
		SystemPrompt: checkerSystemPrompt,
		ModelRole:    modelRole,
		Caller:       oneshot.OneShotCallerGoalRunChecker,
		Schema:       json.RawMessage(checkerSchema),
		MaxTokens:    checkerMaximumTokens,
	})
	if err != nil {
		return checkerVerdict{}, "", fmt.Errorf("ask the checker: %w", err)
	}
	if len(reply.Parsed) == 0 {
		return checkerVerdict{}, reply.Model, fmt.Errorf("%s answered with no verdict (stop reason %q)", reply.Model, reply.StopReason)
	}
	var verdict checkerVerdict
	if err := json.Unmarshal(reply.Parsed, &verdict); err != nil {
		return checkerVerdict{}, reply.Model, fmt.Errorf("decode %s's verdict: %w", reply.Model, err)
	}
	verdict.Summary = strings.TrimSpace(verdict.Summary)
	if verdict.Summary == "" {
		return checkerVerdict{}, reply.Model, fmt.Errorf("%s answered with no summary", reply.Model)
	}
	return verdict, reply.Model, nil
}
