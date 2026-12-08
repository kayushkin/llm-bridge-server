package sessionreview

import (
	"math"
	"testing"
	"time"
)

func TestFisherExactMatchesKnownValues(t *testing.T) {
	cases := []struct {
		name                                               string
		beforeWith, beforeWithout, afterWith, afterWithout int
		wantCut, wantWorse                                 float64
	}{
		// Worked by hand from the hypergeometric distribution: 3 of 10
		// before, 0 of 10 after, margins 3 with and 17 without.
		{name: "three to none", beforeWith: 3, beforeWithout: 7, afterWith: 0, afterWithout: 10, wantCut: 0.10526, wantWorse: 1},
		// No change at all: both tails hold the middle.
		{name: "even", beforeWith: 5, beforeWithout: 5, afterWith: 5, afterWithout: 5, wantCut: 0.67186, wantWorse: 0.67186},
		// 18 of 100 before and 5 of 100 after, as a prompt fix that worked
		// might look; the cut tail is well under 0.05.
		{name: "eighteen to five", beforeWith: 18, beforeWithout: 82, afterWith: 5, afterWithout: 95, wantCut: 0.00320, wantWorse: 0.99930},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			cut, worse := fisherExactOneSided(testCase.beforeWith, testCase.beforeWithout, testCase.afterWith, testCase.afterWithout)
			if math.Abs(cut-testCase.wantCut) > 0.0005 || math.Abs(worse-testCase.wantWorse) > 0.0005 {
				t.Fatalf("p-values (cut %.5f, worse %.5f), want (%.5f, %.5f)", cut, worse, testCase.wantCut, testCase.wantWorse)
			}
		})
	}
}

func TestLaterCheckVerdicts(t *testing.T) {
	appliedAt := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	windows := func(beforeChats, beforeWith, afterChats, afterWith int) (LaterCheckWindowCount, LaterCheckWindowCount) {
		return LaterCheckWindowCount{Start: appliedAt.Add(-LaterCheckWindow), End: appliedAt, ChatsInWindow: beforeChats, ChatsWithFailure: beforeWith},
			LaterCheckWindowCount{Start: appliedAt, End: appliedAt.Add(LaterCheckWindow), ChatsInWindow: afterChats, ChatsWithFailure: afterWith}
	}
	afterBothWindows := appliedAt.Add(LaterCheckWindow + time.Hour)
	coveredFrom := appliedAt.Add(-LaterCheckWindow - time.Hour)
	cases := []struct {
		name          string
		fixKind       FixKind
		now           time.Time
		coverFound    bool
		earliestCover time.Time
		counts        [4]int
		wantVerdict   LaterCheckVerdict
		wantSucceeded bool
	}{
		{name: "after window still open", fixKind: FixCodeCheck, now: appliedAt.Add(24 * time.Hour), coverFound: true, earliestCover: coveredFrom,
			counts: [4]int{100, 18, 10, 0}, wantVerdict: LaterCheckTooEarly},
		{name: "reviews began inside the before window", fixKind: FixCodeCheck, now: afterBothWindows, coverFound: true, earliestCover: appliedAt.Add(-time.Hour),
			counts: [4]int{100, 18, 100, 5}, wantVerdict: LaterCheckNoBaseline},
		{name: "no reviews at all", fixKind: FixCodeCheck, now: afterBothWindows, coverFound: false,
			counts: [4]int{100, 18, 100, 5}, wantVerdict: LaterCheckNoBaseline},
		{name: "too few chats after", fixKind: FixCodeCheck, now: afterBothWindows, coverFound: true, earliestCover: coveredFrom,
			counts: [4]int{100, 18, 9, 0}, wantVerdict: LaterCheckTooFewChats},
		{name: "a clear cut", fixKind: FixCodeCheck, now: afterBothWindows, coverFound: true, earliestCover: coveredFrom,
			counts: [4]int{100, 18, 100, 5}, wantVerdict: LaterCheckCut, wantSucceeded: true},
		{name: "clearly worse", fixKind: FixPromptEdit, now: afterBothWindows, coverFound: true, earliestCover: coveredFrom,
			counts: [4]int{100, 5, 100, 18}, wantVerdict: LaterCheckWorse},
		{name: "no clear change is not a success for an edit", fixKind: FixPromptEdit, now: afterBothWindows, coverFound: true, earliestCover: coveredFrom,
			counts: [4]int{100, 10, 100, 9}, wantVerdict: LaterCheckNoClearChange},
		{name: "no clear change is a success for a removal", fixKind: FixPromptRemoval, now: afterBothWindows, coverFound: true, earliestCover: coveredFrom,
			counts: [4]int{100, 10, 100, 11}, wantVerdict: LaterCheckNoClearChange, wantSucceeded: true},
		{name: "a removal that made it worse failed", fixKind: FixPromptRemoval, now: afterBothWindows, coverFound: true, earliestCover: coveredFrom,
			counts: [4]int{100, 5, 100, 18}, wantVerdict: LaterCheckWorse},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			before, after := windows(testCase.counts[0], testCase.counts[1], testCase.counts[2], testCase.counts[3])
			check := decideLaterCheck(laterCheckInputs{fixKind: testCase.fixKind, appliedAt: appliedAt, now: testCase.now,
				earliestCover: testCase.earliestCover, coverFound: testCase.coverFound, before: before, after: after})
			if check.Verdict != testCase.wantVerdict || check.Succeeded != testCase.wantSucceeded {
				t.Fatalf("verdict %s succeeded %v, want %s %v (%s)", check.Verdict, check.Succeeded, testCase.wantVerdict, testCase.wantSucceeded, check.Explanation)
			}
			if check.Explanation == "" {
				t.Fatal("a later check always says why")
			}
		})
	}
}

func TestSplitChatsCapsFailuresAtTheChatsCounted(t *testing.T) {
	with, without := splitChats(LaterCheckWindowCount{ChatsInWindow: 4, ChatsWithFailure: 6})
	if with != 4 || without != 0 {
		t.Fatalf("split (%d, %d), want (4, 0)", with, without)
	}
}
