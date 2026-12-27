package sessionactions

import (
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

func TestTheReportTellsTheAgentHowItsButtonEnded(t *testing.T) {
	report := SessionActionReport(store.SessionAction{
		ActionID: "session_action_000039",
		Offer:    msg.SessionActionOffer{Label: "Save the Mac password", Type: msg.SessionActionRunCommand},
		State:    msg.SessionActionSucceeded,
		Output:   "saved as auth-store credential cred_1\n",
	}, nil)
	for _, want := range []string{"session_action_000039", `"Save the Mac password"`, "succeeded", "Output:\nsaved as auth-store credential cred_1", "not a new instruction"} {
		if !strings.Contains(report, want) {
			t.Errorf("report lacks %q:\n%s", want, report)
		}
	}

	failed := SessionActionReport(store.SessionAction{
		ActionID: "session_action_000040", Offer: msg.SessionActionOffer{Label: "Research", Type: msg.SessionActionBackgroundAgent},
		State: msg.SessionActionFailed, Error: "it ran longer than 1h", ResultSessionID: "br_child",
	}, nil)
	for _, want := range []string{"failed", "Error: it ran longer than 1h", "session br_child"} {
		if !strings.Contains(failed, want) {
			t.Errorf("report lacks %q:\n%s", want, failed)
		}
	}
	if strings.Contains(failed, "Output:") {
		t.Error("a report with no output has an Output section")
	}
}

func TestADeployIsNotReportedTwice(t *testing.T) {
	for _, state := range []msg.SessionActionState{msg.SessionActionSucceeded, msg.SessionActionFailed} {
		deploy := store.SessionAction{Offer: msg.SessionActionOffer{Type: msg.SessionActionDeploy}, State: state}
		if SessionActionReportsToItsSession(deploy) {
			t.Errorf("a %s deploy is reported; deploy-gate already reports it", state)
		}
	}
}

func TestAPressIsReportedWhenItFailsOrTheOfferAskedForItsSuccess(t *testing.T) {
	yes, no := true, false
	for _, c := range []struct {
		name          string
		reportSuccess *bool
		state         msg.SessionActionState
		want          bool
	}{
		{"success the offer asked for", &yes, msg.SessionActionSucceeded, true},
		{"success the offer did not ask for", &no, msg.SessionActionSucceeded, false},
		{"failure the offer did not ask for", &no, msg.SessionActionFailed, true},
		{"unseen end the offer did not ask for", &no, msg.SessionActionOutcomeUnknown, true},
		{"success of an action offered before the choice existed", nil, msg.SessionActionSucceeded, true},
	} {
		action := store.SessionAction{Offer: msg.SessionActionOffer{Type: msg.SessionActionModelCall, ReportSuccess: c.reportSuccess}, State: c.state}
		if got := SessionActionReportsToItsSession(action); got != c.want {
			t.Errorf("%s: reported %v, want %v", c.name, got, c.want)
		}
	}
}

func TestTheReportIsMarkedAsABridgeReport(t *testing.T) {
	report := SessionActionReport(store.SessionAction{ActionID: "session_action_000042", Offer: msg.SessionActionOffer{Label: "x"}, State: msg.SessionActionFailed}, nil)
	if !strings.HasPrefix(report, `<bridge-report kind="session-action">`) || !strings.HasSuffix(report, "</bridge-report>") {
		t.Errorf("the report is not one bridge-report block:\n%s", report)
	}
}

func TestASecretTypedIntoAButtonNeverReachesTheReport(t *testing.T) {
	const secret = "correct horse battery staple"
	inputs := []msg.SessionActionInput{{Name: "PASSWORD", Label: "p", Secret: true}}
	outcome := BlankSecretSessionActionInputs(SessionActionOutcome{Output: "echoed " + secret}, inputs, map[string]string{"PASSWORD": secret})
	report := SessionActionReport(store.SessionAction{ActionID: "session_action_000041", Offer: msg.SessionActionOffer{Label: "x", Inputs: inputs},
		State: msg.SessionActionSucceeded, Output: outcome.Output}, nil)
	if strings.Contains(report, secret) {
		t.Errorf("the report carries the secret:\n%s", report)
	}
}

func TestTheReportNamesOnlyTheButtonsAPersonCanStillPress(t *testing.T) {
	button := func(id, label string, state msg.SessionActionState, verdict msg.SessionActionReviewVerdict) store.SessionAction {
		action := store.SessionAction{ActionID: id, Offer: msg.SessionActionOffer{Label: label}, State: state}
		if verdict != "" {
			action.Review = &msg.SessionActionReview{Verdict: verdict}
		}
		return action
	}
	pressed := button("session_action_000001", "Merge", msg.SessionActionSucceeded, msg.SessionActionReviewApprove)
	report := SessionActionReport(pressed, PressableSessionActions([]store.SessionAction{
		pressed,
		button("session_action_000002", "Deploy by hand", msg.SessionActionOffered, msg.SessionActionReviewCaution),
		button("session_action_000003", "Wipe it", msg.SessionActionOffered, msg.SessionActionReviewReject),
		button("session_action_000004", "Old plan", msg.SessionActionWithdrawn, ""),
	}))
	if !strings.Contains(report, `still waiting in this chat: session_action_000002 ("Deploy by hand"). Withdraw`) {
		t.Errorf("the report does not name the one waiting button:\n%s", report)
	}
	for _, unwanted := range []string{"session_action_000003", "session_action_000004"} {
		if strings.Contains(report, unwanted) {
			t.Errorf("the report names %s, which nobody can press:\n%s", unwanted, report)
		}
	}
	if alone := SessionActionReport(pressed, nil); strings.Contains(alone, "still waiting") {
		t.Errorf("a report with no other button speaks of some:\n%s", alone)
	}
}
