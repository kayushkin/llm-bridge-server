package sessions

import (
	"strings"
	"testing"
)

// The prompt says whose words each message is, and gives the agent's reply
// only to a chat with no goal yet.
func TestTitlePromptSaysWhoWroteWhat(t *testing.T) {
	first := titlePrompt("look at this", TitleEvidence{opening: "look at this", reply: "The gate is stuck."})
	for _, wanted := range []string{"The chat has no title yet.", "The person's first message", "look at this", "The agent's reply", "The gate is stuck."} {
		if !strings.Contains(first, wanted) {
			t.Errorf("the first title's prompt leaves out %q:\n%s", wanted, first)
		}
	}
	later := titlePrompt("Garden gate", TitleEvidence{titled: true, goal: "Mend the garden gate.", opening: "You manage the garden work.", openedByASession: true,
		later: []string{"paint it green", "and oil the hinge"}})
	for _, wanted := range []string{`Current title: "Garden gate"`, "Goal: Mend the garden gate.", "which another chat's agent wrote", "What the person wrote since", "paint it green"} {
		if !strings.Contains(later, wanted) {
			t.Errorf("a later title's prompt leaves out %q:\n%s", wanted, later)
		}
	}
	if strings.Contains(later, "The person's first message") || strings.Contains(later, "The agent's reply") {
		t.Errorf("a later title's prompt names the wrong writer:\n%s", later)
	}
	if strings.Index(later, "paint it green") > strings.Index(later, "and oil the hinge") {
		t.Errorf("the person's messages are not oldest first:\n%s", later)
	}
}

func TestTitlePromptCutsLongMessages(t *testing.T) {
	prompt := titlePrompt("", TitleEvidence{opening: strings.Repeat("o", titleOpeningMessageMaximumRunes+50), later: []string{strings.Repeat("l", titleLaterMessageMaximumRunes+50)}})
	if got := strings.Count(prompt, "o"); got > titleOpeningMessageMaximumRunes+50 {
		t.Errorf("the opening message was given whole: %d characters", got)
	}
	if got := strings.Count(prompt, "l"); got > titleLaterMessageMaximumRunes+50 {
		t.Errorf("a later message was given whole: %d characters", got)
	}
}
