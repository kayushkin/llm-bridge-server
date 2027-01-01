package briefs

import (
	"strings"
	"testing"
)

// The brief's model is told when another chat's agent wrote the turn's
// message, so the message is not read as the person wanting something new.
func TestTheBriefPromptSaysWhoStartedTheTurn(t *testing.T) {
	for writtenByASession, wanted := range map[bool]string{
		false: "## The message that started this turn (the person's, or an automated report)",
		true:  "## The message that started this turn (another chat's agent wrote it, not the person)",
	} {
		prompt := sessionBriefPrompt(nil, nil, "mend the gate", "the hinge has arrived", writtenByASession, []string{"Noted."})
		if !strings.Contains(prompt, wanted+"\n\nthe hinge has arrived") {
			t.Errorf("written by a session %t: the prompt leaves out %q:\n%s", writtenByASession, wanted, prompt)
		}
	}
}
