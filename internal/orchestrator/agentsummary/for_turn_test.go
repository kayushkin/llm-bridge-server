package agentsummary

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

func chatRow(id, state string, question string) SessionRow {
	row := SessionRow{SessionID: id, Name: "chat " + id, State: state, Category: CatChat}
	if question != "" {
		row.Brief = &msg.SessionBriefView{
			Brief:     &msg.SessionBrief{SessionID: id, OverallGoal: "a goal", CurrentStep: "waiting on the person"},
			LooseEnds: []msg.LooseEnd{{ID: "loose_" + id, State: msg.LooseEndOpen, Text: question, CreatedAt: time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC)}},
		}
	}
	return row
}

// The chats with a question waiting on the person come first, whatever their
// state, and the goal and latest changes stay out of the turn.
func TestRenderForTurnPutsOpenQuestionsFirst(t *testing.T) {
	sum := Summary{Groups: []Group{
		{Category: CatChat, Rows: []SessionRow{
			chatRow("br_working", "tool_running", ""),
			chatRow("br_idle", "awaiting_user", ""),
			chatRow("br_asks", "awaiting_user", "Deploy now or wait for the review?"),
		}},
		{Category: CatTask, Rows: []SessionRow{{SessionID: "br_task_done", Name: "done task", State: "completed"}, {SessionID: "br_task_failed", Name: "failed task", State: "error"}}},
	}}
	text := sum.RenderForTurn(5000, "curl list")
	asks := strings.Index(text, "[session:br_asks]")
	working := strings.Index(text, "[session:br_working]")
	idle := strings.Index(text, "[session:br_idle]")
	if asks < 0 || working < 0 || idle < 0 || !(asks < working && working < idle) {
		t.Errorf("order wrong:\n%s", text)
	}
	if !strings.Contains(text, "    asks [loose_br_asks] (12-07 18:00Z): Deploy now or wait for the review?") {
		t.Errorf("the question is not quoted:\n%s", text)
	}
	if strings.Contains(text, "goal:") || strings.Contains(text, "a goal") {
		t.Errorf("the goal is in the turn's part:\n%s", text)
	}
	if !strings.Contains(text, "[session:br_task_failed]") || strings.Contains(text, "br_task_done") {
		t.Errorf("tasks: want the failed one and not the finished one:\n%s", text)
	}
	if strings.Contains(text, "NOT SHOWN") {
		t.Errorf("everything fit, yet the part says some was left out:\n%s", text)
	}
}

// Held to its budget, the part counts what it left out and names the call
// that lists it, rather than drop sessions in silence.
func TestRenderForTurnKeepsToItsBudgetAndCountsWhatItLeftOut(t *testing.T) {
	var rows []SessionRow
	for i := 0; i < 60; i++ {
		rows = append(rows, chatRow(fmt.Sprintf("br_%02d", i), "awaiting_user", "A question long enough to take some room in the part, number "+fmt.Sprint(i)))
	}
	sum := Summary{Groups: []Group{{Category: CatChat, Rows: rows}}}
	text := sum.RenderForTurn(3000, "curl -s list-them")
	if len(text) > 3000 {
		t.Errorf("part is %d bytes, over its budget of 3000", len(text))
	}
	if !strings.Contains(text, "## NOT SHOWN, to keep this part short: ") || !strings.Contains(text, "chat(s) with a question. List them: curl -s list-them") {
		t.Errorf("the part does not count what it left out:\n%s", text)
	}
}

// A peer server whose sessions could not be read says so.
func TestRenderForTurnShowsAPeerThatCouldNotBeRead(t *testing.T) {
	sum := Summary{Groups: []Group{{Category: CatPeer, ServerName: "laptop", PeerConnectionID: "peer_connection_000001", Error: "status 503: not connected"}}}
	text := sum.RenderForTurn(2000, "curl list")
	if !strings.Contains(text, "PEER SERVER laptop") || !strings.Contains(text, "could not read its sessions: status 503") {
		t.Errorf("text = %q", text)
	}
}
