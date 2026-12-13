package anthropic

import (
	"os"
	"strings"
	"testing"
	"time"
)

var testCredentials = &Credentials{SubscriptionType: "max", RateLimitTier: "default_claude_max_20x"}

// The endpoint's answer on 2026-12-12, trimmed: five_hour is null, the week is
// carried twice (seven_day and limits' weekly_all), and the Fable limit comes
// only in limits, as weekly_scoped.
func TestTheScopedWeeklyLimitIsReadFromTheLimitsList(t *testing.T) {
	body, err := os.ReadFile("testdata/oauth_usage_with_scoped_limit.json")
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := parseResponse(body, testCredentials, time.Unix(1797127983, 0))
	if err != nil {
		t.Fatalf("parseResponse: %v", err)
	}
	if len(snapshot.Windows) != 2 {
		t.Fatalf("windows = %v, want seven_day and weekly_scoped_fable only", snapshot.Windows)
	}
	week := snapshot.Windows[WindowSevenDay]
	if week == nil || week.UsedPercent != 62 || week.Scope != nil {
		t.Fatalf("seven_day = %+v, want 62%% covering the whole subscription", week)
	}
	if week.ResetsAt == nil || *week.ResetsAt != time.Date(2026, 12, 14, 20, 0, 0, 0, time.UTC).Unix() {
		t.Errorf("seven_day resets_at = %v", week.ResetsAt)
	}
	fable := snapshot.Windows["weekly_scoped_fable"]
	if fable == nil {
		t.Fatalf("no weekly_scoped_fable window in %v", snapshot.Windows)
	}
	if fable.UsedPercent != 44.3 {
		t.Errorf("Fable used_percent = %v, want percent_precise 44.3", fable.UsedPercent)
	}
	if fable.Scope == nil || fable.Scope.Kind != "weekly_scoped" || fable.Scope.ModelID != "" || fable.Scope.ModelLabel != "Fable" {
		t.Errorf("Fable scope = %+v", fable.Scope)
	}
	if fable.ResetsAt == nil {
		t.Error("Fable window lost its reset time")
	}
	if snapshot.PlanType != "max" || snapshot.Tier != "default_claude_max_20x" || snapshot.SnapshotAt != 1797127983 {
		t.Errorf("snapshot = %+v", snapshot)
	}
}

// A model id, once Anthropic sends one, names the window instead of the shown name.
func TestAScopedLimitWithAModelIDIsNamedByIt(t *testing.T) {
	body := `{"limits":[{"kind":"weekly_scoped","percent":10,"scope":{"model":{"id":"claude-fable-5-2","display_name":"Fable"},"surface":null}}]}`
	snapshot, err := parseResponse([]byte(body), testCredentials, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	window := snapshot.Windows["weekly_scoped_claude_fable_5_2"]
	if window == nil || window.Scope.ModelID != "claude-fable-5-2" {
		t.Fatalf("windows = %v", snapshot.Windows)
	}
}

// An account-wide kind this reader has no field for is kept under its own name.
func TestAnUnknownAccountWideLimitIsKept(t *testing.T) {
	body := `{"limits":[{"kind":"session_all","group":"session","percent":100,"scope":null}]}`
	snapshot, err := parseResponse([]byte(body), testCredentials, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if window := snapshot.Windows["session_all"]; window == nil || window.UsedPercent != 100 || window.Scope != nil {
		t.Fatalf("windows = %v", snapshot.Windows)
	}
}

func TestAnAnswerThisReaderCannotReadIsAnErrorThatNamesIt(t *testing.T) {
	for _, test := range []struct{ name, body, want string }{
		{"surface scope", `{"limits":[{"kind":"weekly_scoped","percent":5,"scope":{"model":null,"surface":{"id":"web"}}}]}`, `limits[0]: weekly_scoped is scoped to a surface`},
		{"empty scope", `{"limits":[{"kind":"weekly_scoped","percent":5,"scope":{"model":null,"surface":null}}]}`, `limits[0]: weekly_scoped has a scope naming neither`},
		{"no kind", `{"limits":[{"percent":5}]}`, `limits[0]: an entry with no kind`},
		{"no percent", `{"limits":[{"kind":"weekly_all"}]}`, `limits[0]: weekly_all has neither percent`},
		{"unreadable reset", `{"limits":[{"kind":"weekly_all","percent":5,"resets_at":"next Monday"}]}`, `resets_at "next Monday" is not an RFC 3339 time`},
		{"unreadable window reset", `{"five_hour":{"utilization":5,"resets_at":"soon"}}`, `five_hour: resets_at "soon"`},
		{"nameless model", `{"limits":[{"kind":"weekly_scoped","percent":5,"scope":{"model":{"id":null,"display_name":""}}}]}`, `neither an id nor a name`},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := parseResponse([]byte(test.body), testCredentials, time.Now())
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("err = %v, want one containing %q", err, test.want)
			}
		})
	}
}
