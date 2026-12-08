package goalruns

import (
	"fmt"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// outcome is what one check decides.
type outcome struct {
	decision msg.GoalRunDecision
	// needsPersonStreak is the run's streak after this check.
	needsPersonStreak int
	// decideAlone tells the agent, when it is sent back, to settle by itself
	// what it said it needed the person for.
	decideAlone bool
}

// decide turns a verdict into what the run does next. Needing the person is
// read first: a turn that waits on the person is not finished, whatever else
// it reports. Limits are not read here; limitReachedReason is, before
// anything is sent.
func decide(run msg.GoalRun, rules persistenceRules, verdict checkerVerdict) outcome {
	if verdict.NeedsPerson || (rules.stopsOnAnyQuestion && verdict.AsksPerson) {
		streak := run.NeedsPersonStreak + 1
		if streak >= rules.needsPersonStopsAfter {
			return outcome{decision: msg.GoalRunDecisionBlocked, needsPersonStreak: streak}
		}
		return outcome{decision: msg.GoalRunDecisionContinue, needsPersonStreak: streak, decideAlone: true}
	}
	if verdict.AllDone && !verdict.WorkRemaining {
		if rules.goesBeyond && !run.WentBeyond {
			return outcome{decision: msg.GoalRunDecisionGoBeyond}
		}
		return outcome{decision: msg.GoalRunDecisionComplete}
	}
	return outcome{decision: msg.GoalRunDecisionContinue}
}

// limitReachedReason says which limit stops the run from sending the agent
// back, or "" when none does. spentUSD counts from the run's start; time
// counts from its creation.
func limitReachedReason(run msg.GoalRun, spentUSD float64, now time.Time) string {
	if spentUSD >= run.MaximumCostUSD {
		return fmt.Sprintf("The run spent $%.2f of its $%.2f limit.", spentUSD, run.MaximumCostUSD)
	}
	if run.ContinuationsSent >= run.MaximumContinuations {
		return fmt.Sprintf("The run sent the agent back %d times, its limit.", run.ContinuationsSent)
	}
	if run.MaximumDurationMinutes > 0 && now.Sub(run.CreatedAt) >= time.Duration(run.MaximumDurationMinutes)*time.Minute {
		return fmt.Sprintf("The run has lasted %d minutes, its limit.", run.MaximumDurationMinutes)
	}
	return ""
}

// spendWarningFraction is the share of the spending limit past which the
// person is told, once.
const spendWarningFraction = 0.8
