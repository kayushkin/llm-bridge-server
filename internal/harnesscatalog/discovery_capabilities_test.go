package harnesscatalog

import (
	"slices"
	"testing"

	"github.com/kayushkin/llm-bridge/msg"
)

// Startup discovery and the external activity watcher read these two lists.
// A harness missing from one never shows a person its sessions run outside the
// bridge: until 2026-12-10 Devin's wrapper answered both -discover and
// -changed-since and was on neither list.
func TestDiscoveryCapabilitiesNameEveryWrapperThatAnswersThem(t *testing.T) {
	discovers := HarnessesWithCapability(CapabilityDiscoverSessions)
	for _, want := range []msg.Harness{msg.HarnessClaudeCode, msg.HarnessCodex, msg.HarnessDevin, msg.HarnessHermes} {
		if !slices.Contains(discovers, want) {
			t.Errorf("%s missing from %s: %v", want, CapabilityDiscoverSessions, discovers)
		}
	}
	reportsChanges := HarnessesWithCapability(CapabilityReportChangedSessions)
	for _, want := range []msg.Harness{msg.HarnessClaudeCode, msg.HarnessCodex, msg.HarnessDevin} {
		if !slices.Contains(reportsChanges, want) {
			t.Errorf("%s missing from %s: %v", want, CapabilityReportChangedSessions, reportsChanges)
		}
	}
	// llm-bridge-hermes answers -discover but has no -changed-since mode.
	if slices.Contains(reportsChanges, msg.HarnessHermes) {
		t.Errorf("hermes cannot report changed sessions, but %s names it", CapabilityReportChangedSessions)
	}
	// A wrapper that can report changes must also discover, since the watcher
	// records a session it has never seen the way startup discovery does.
	for _, harness := range reportsChanges {
		if !slices.Contains(discovers, harness) {
			t.Errorf("%s reports changed sessions but cannot discover them", harness)
		}
	}
}

func TestHarnessesWithCapabilityKeepsTheCanonicalOrder(t *testing.T) {
	got := HarnessesWithCapability(CapabilityDiscoverSessions)
	position := map[msg.Harness]int{}
	for index, harness := range msg.AllHarnesses {
		position[harness] = index
	}
	if !slices.IsSortedFunc(got, func(a, b msg.Harness) int { return position[a] - position[b] }) {
		t.Errorf("not in msg.AllHarnesses order: %v", got)
	}
}
