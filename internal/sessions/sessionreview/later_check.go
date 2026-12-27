package sessionreview

import (
	"fmt"
	"math"
	"time"
)

// The later check: did the failure an applied proposal aimed at fall after
// the change? It compares the share of chats with that failure in the window
// before the change was applied and the window of the same length after, and
// is worked out at each read, so it needs no timer.

// LaterCheckWindow, the length of each of the two windows, is declared in
// review_run.go, out of the files the TypeScript types are read from.

const (
	// laterCheckMinimumChatsPerWindow is the fewest chats either window must
	// hold before a difference means anything.
	laterCheckMinimumChatsPerWindow = 10
	// laterCheckSignificance is the one-sided p-value under which a change
	// counts as a cut, or as worse.
	laterCheckSignificance = 0.05
)

// LaterCheckVerdict is what the later check concluded.
type LaterCheckVerdict string

const (
	// LaterCheckTooEarly: the window after the change has not ended.
	LaterCheckTooEarly LaterCheckVerdict = "too_early"
	// LaterCheckNoBaseline: turn reviews did not cover the whole window
	// before the change, so there is nothing fair to compare with.
	LaterCheckNoBaseline LaterCheckVerdict = "no_baseline"
	// LaterCheckTooFewChats: a window held too few chats to tell.
	LaterCheckTooFewChats LaterCheckVerdict = "too_few_chats"
	// LaterCheckCut: the failure fell, by more than chance would explain.
	LaterCheckCut LaterCheckVerdict = "cut"
	// LaterCheckWorse: the failure rose, by more than chance would explain.
	LaterCheckWorse LaterCheckVerdict = "worse"
	// LaterCheckNoClearChange: neither.
	LaterCheckNoClearChange LaterCheckVerdict = "no_clear_change"
)

// LaterCheck is the later check of one applied proposal.
type LaterCheck struct {
	WindowDays int                   `json:"window_days"`
	Before     LaterCheckWindowCount `json:"before"`
	After      LaterCheckWindowCount `json:"after"`
	// PValueCut and PValueWorse are the one-sided Fisher exact p-values that
	// the after share is lower, and higher, than the before share; absent
	// when the windows were not compared.
	PValueCut   *float64          `json:"p_value_cut,omitempty"`
	PValueWorse *float64          `json:"p_value_worse,omitempty"`
	Verdict     LaterCheckVerdict `json:"verdict"`
	// Succeeded is true when the change did what it was for: a cut, or for a
	// removal of prompt text, no rise.
	Succeeded   bool   `json:"succeeded"`
	Explanation string `json:"explanation"`
}

// LaterCheckWindowCount is one window's counts.
type LaterCheckWindowCount struct {
	Start            time.Time `json:"start"`
	End              time.Time `json:"end"`
	ChatsInWindow    int       `json:"chats_in_window"`
	ChatsWithFailure int       `json:"chats_with_failure"`
}

// laterCheckInputs is everything the verdict reads.
type laterCheckInputs struct {
	fixKind       FixKind
	appliedAt     time.Time
	now           time.Time
	earliestCover time.Time
	coverFound    bool
	before        LaterCheckWindowCount
	after         LaterCheckWindowCount
}

// decideLaterCheck turns the counts into a verdict. Split from the reads so
// the rules are testable without a database.
func decideLaterCheck(inputs laterCheckInputs) LaterCheck {
	check := LaterCheck{WindowDays: int(LaterCheckWindow / (24 * time.Hour)), Before: inputs.before, After: inputs.after}
	switch {
	case inputs.now.Before(inputs.after.End):
		check.Verdict = LaterCheckTooEarly
		check.Explanation = fmt.Sprintf("The window after the change ends %s; the counts so far are partial.", inputs.after.End.Format(time.RFC3339))
		return check
	case !inputs.coverFound || inputs.earliestCover.After(inputs.before.Start):
		check.Verdict = LaterCheckNoBaseline
		check.Explanation = "Turn reviews did not cover the whole window before the change, so there is no fair count to compare with."
		return check
	case inputs.before.ChatsInWindow < laterCheckMinimumChatsPerWindow || inputs.after.ChatsInWindow < laterCheckMinimumChatsPerWindow:
		check.Verdict = LaterCheckTooFewChats
		check.Explanation = fmt.Sprintf("Each window needs at least %d chats; these held %d and %d.",
			laterCheckMinimumChatsPerWindow, inputs.before.ChatsInWindow, inputs.after.ChatsInWindow)
		return check
	}
	beforeWith, beforeWithout := splitChats(inputs.before)
	afterWith, afterWithout := splitChats(inputs.after)
	pCut, pWorse := fisherExactOneSided(beforeWith, beforeWithout, afterWith, afterWithout)
	check.PValueCut, check.PValueWorse = &pCut, &pWorse
	switch {
	case pCut < laterCheckSignificance:
		check.Verdict = LaterCheckCut
	case pWorse < laterCheckSignificance:
		check.Verdict = LaterCheckWorse
	default:
		check.Verdict = LaterCheckNoClearChange
	}
	if inputs.fixKind == FixPromptRemoval {
		check.Succeeded = check.Verdict != LaterCheckWorse
	} else {
		check.Succeeded = check.Verdict == LaterCheckCut
	}
	check.Explanation = fmt.Sprintf("%d of %d chats had the failure before the change and %d of %d after.",
		inputs.before.ChatsWithFailure, inputs.before.ChatsInWindow, inputs.after.ChatsWithFailure, inputs.after.ChatsInWindow)
	return check
}

// splitChats answers the chats with and without the failure. A window can
// count more chats with the failure than chats with brief revisions when the
// brief pass was off for a while; the share is then capped at all of them.
func splitChats(window LaterCheckWindowCount) (int, int) {
	with := min(window.ChatsWithFailure, window.ChatsInWindow)
	return with, window.ChatsInWindow - with
}

// fisherExactOneSided answers the one-sided Fisher exact p-values for the 2×2
// table [beforeWith beforeWithout; afterWith afterWithout]: the chance of an
// after count of chats with the failure this low or lower (cut), and this high
// or higher (worse), given the margins.
func fisherExactOneSided(beforeWith, beforeWithout, afterWith, afterWithout int) (float64, float64) {
	afterTotal := afterWith + afterWithout
	withTotal := beforeWith + afterWith
	total := beforeWith + beforeWithout + afterTotal
	lowest := max(0, afterTotal-(total-withTotal))
	highest := min(withTotal, afterTotal)
	var pCut, pWorse float64
	for count := lowest; count <= highest; count++ {
		probability := math.Exp(logChoose(withTotal, count) + logChoose(total-withTotal, afterTotal-count) - logChoose(total, afterTotal))
		if count <= afterWith {
			pCut += probability
		}
		if count >= afterWith {
			pWorse += probability
		}
	}
	return math.Min(pCut, 1), math.Min(pWorse, 1)
}

func logChoose(n, k int) float64 {
	return logFactorial(n) - logFactorial(k) - logFactorial(n-k)
}

func logFactorial(n int) float64 {
	value, _ := math.Lgamma(float64(n) + 1)
	return value
}
