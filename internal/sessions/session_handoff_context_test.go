package sessions

import (
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

func TestCarriedContextSaysWhichFilesTheNewAgentHas(t *testing.T) {
	onServer := msg.SessionRunsOn{Harness: msg.HarnessClaudeCode, MachineID: "m_1", MachineName: "server", Model: "model-a"}
	onLaptop := msg.SessionRunsOn{Harness: msg.HarnessCodex, MachineID: "m_2", MachineName: "laptop", Model: "model-b"}
	onServerWithCodex := onLaptop
	onServerWithCodex.MachineID, onServerWithCodex.MachineName = "m_1", "server"
	for _, test := range []struct {
		name             string
		to               msg.SessionRunsOn
		matchingFolder   string
		says, doesNotSay string
	}{
		{"same machine", onServerWithCodex, "", "uncommitted changes included", "another machine"},
		{"another machine with a copy of the repository", onLaptop, "/home/user/repos/project", "laptop, in the folder /home/user/repos/project", "same machine"},
		{"another machine without one", onLaptop, "", "Files the chat worked on at server are not here", "which matches the one"},
	} {
		t.Run(test.name, func(t *testing.T) {
			text := writeCarriedContext(contextOfHandoff{session: &store.Session{SessionID: "br_1"}, from: onServer, to: test.to,
				fromWorkingDir: "/srv/project", toWorkingDir: test.matchingFolder, handedOffAt: time.Unix(1_800_000_000, 0)},
				&msg.SessionBrief{OverallGoal: "Ship the project", CurrentStep: "Tests"},
				[]carriedMessage{{from: "person", text: "Run the tests."}, {from: "agent", text: "They pass."}})
			for _, said := range []string{test.says, "Claude Code on server with the model model-a, in the folder /srv/project", "What the chat is for: Ship the project",
				"bridge-sessions show br_1", "<message from=\"person\">\nRun the tests.\n</message>"} {
				if !strings.Contains(text, said) {
					t.Errorf("does not say %q:\n%s", said, text)
				}
			}
			if strings.Contains(text, test.doesNotSay) {
				t.Errorf("says %q:\n%s", test.doesNotSay, text)
			}
		})
	}
}
