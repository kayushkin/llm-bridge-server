package changes

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestDiffListsOnlyTheLinesAddedAndRemovedInOrder(t *testing.T) {
	before := "## CHATS (2)\n- [running] alpha [session:a]\n- [idle] beta [session:b]\n- [idle] gamma [session:g]\n"
	after := "## CHATS (2)\n- [idle] alpha [session:a]\n- [idle] beta [session:b]\n- [running] delta [session:d]\n"
	got := Diff(before, after)
	want := []Line{
		{"-", "- [running] alpha [session:a]"},
		{"+", "- [idle] alpha [session:a]"},
		{"-", "- [idle] gamma [session:g]"},
		{"+", "- [running] delta [session:d]"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Diff = %v, want %v", got, want)
	}
	if got := Diff(before, before); len(got) != 0 {
		t.Fatalf("Diff of a part with itself = %v, want nothing", got)
	}
}

func TestDiffOfAMiddleTooLargeToPairStillListsEveryLine(t *testing.T) {
	var a, b []string
	for i := 0; i < 5000; i++ {
		a = append(a, "old "+strings.Repeat("x", i%7)+string(rune('a'+i%26)))
		b = append(b, "new "+strings.Repeat("y", i%5)+string(rune('a'+i%26)))
	}
	got := Diff(strings.Join(a, "\n"), strings.Join(b, "\n"))
	removed, added := 0, 0
	for _, line := range got {
		if line.Op == "-" {
			removed++
		} else {
			added++
		}
	}
	if removed != 5000 || added != 5000 {
		t.Fatalf("removed %d and added %d, want 5000 of each", removed, added)
	}
}

// sharedHead is a stretch of the agents part that stays put, as most of a
// real part does: without it a one-line edit of a two-line part is longer as
// a diff than whole, and is sent whole.
const sharedHead = "## CHATS\n- a session that did not change, on a line long enough to matter\n"

func parts(agents, tasks string) []Part {
	if agents != "" {
		agents = sharedHead + agents
	}
	return []Part{{Name: "agents", Title: "Agents", Content: agents}, {Name: "tasks", Title: "Tasks", Content: tasks}}
}

func TestTheFirstTakeIsWholeAndLaterTakesCarryOnlyChanges(t *testing.T) {
	cursor := NewCursor(&deliveredInMemory{})
	t0 := time.Date(2026, 10, 15, 2, 0, 0, 0, time.UTC)

	first, err := cursor.Take(context.Background(), "br_home", parts("a1\na2\n", "t1\n"), t0)
	if err != nil {
		t.Fatal(err)
	}
	if !first.Full || first.Parts[0].Status != StatusFull || first.Parts[0].Content != sharedHead+"a1\na2\n" || first.Parts[1].Status != StatusFull {
		t.Fatalf("first take = %+v, want every part whole", first)
	}

	second, err := cursor.Take(context.Background(), "br_home", parts("a1\na3\n", "t1\n"), t0.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if second.Full || !second.Since.Equal(t0) {
		t.Fatalf("second take full=%v since=%v, want a diff since %v", second.Full, second.Since, t0)
	}
	if got := second.Parts[0]; got.Status != StatusChanged || !reflect.DeepEqual(got.Lines, []Line{{"-", "a2"}, {"+", "a3"}}) {
		t.Fatalf("agents = %+v, want a2 removed and a3 added", got)
	}
	if got := second.Parts[1]; got.Status != StatusUnchanged || got.Lines != nil {
		t.Fatalf("tasks = %+v, want unchanged", got)
	}

	// A peek shows the same as a take would, and does not move the cursor.
	peeked, err := cursor.Peek(context.Background(), "br_home", parts("a1\na3\na4\n", "t1\n"), t0.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	taken, err := cursor.Take(context.Background(), "br_home", parts("a1\na3\na4\n", "t1\n"), t0.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(peeked, taken) {
		t.Fatalf("peek %+v and take %+v differ", peeked, taken)
	}
	if again, _ := cursor.Take(context.Background(), "br_home", parts("a1\na3\na4\n", "t1\n"), t0.Add(3*time.Minute)); again.Parts[0].Status != StatusUnchanged {
		t.Fatalf("after the take, agents = %+v, want unchanged", again.Parts[0])
	}
}

func TestANewHomeSessionStartsFromTheWholeOfEveryPart(t *testing.T) {
	cursor := NewCursor(&deliveredInMemory{})
	now := time.Now()
	if _, err := cursor.Take(context.Background(), "br_old", parts("a\n", "t\n"), now); err != nil {
		t.Fatal(err)
	}
	got, err := cursor.Take(context.Background(), "br_new", parts("a\n", "t\n"), now)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Full || got.Parts[0].Status != StatusFull || got.Parts[1].Status != StatusFull {
		t.Fatalf("first take for a new session = %+v, want every part whole", got)
	}
}

func TestAnUnreadablePartSaysSoAndKeepsItsCursor(t *testing.T) {
	cursor := NewCursor(&deliveredInMemory{})
	now := time.Now()
	if _, err := cursor.Take(context.Background(), "br_home", parts("a1\n", "t1\n"), now); err != nil {
		t.Fatal(err)
	}
	broken := parts("", "t1\n")
	broken[0].Err = errors.New("bridge sessions: status 502")
	got, err := cursor.Take(context.Background(), "br_home", broken, now)
	if err != nil {
		t.Fatal(err)
	}
	if got.Parts[0].Status != StatusUnreadable || !strings.Contains(got.Text(), "COULD NOT BE READ") || !strings.Contains(got.Text(), "status 502") {
		t.Fatalf("unreadable part = %+v\n%s", got.Parts[0], got.Text())
	}
	// When it can be read again, the diff is against what was last delivered.
	recovered, err := cursor.Take(context.Background(), "br_home", parts("a1\na2\n", "t1\n"), now)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(recovered.Parts[0].Lines, []Line{{"+", "a2"}}) {
		t.Fatalf("after recovery agents = %+v, want only a2 added", recovered.Parts[0])
	}
}

func TestTextShowsTheChangedLinesAndNamesTheUnchangedParts(t *testing.T) {
	changes, _ := Compute(Delivered{SessionID: "br_home", Parts: map[string]string{"agents": sharedHead + "a1\n", "tasks": "t1\n"}}, "br_home", parts("a2\n", "t1\n"), time.Now())
	text := changes.Text()
	for _, want := range []string{"what changed since the last turn", "agents (Agents): 1 lines added, 1 removed", "- a1\n", "+ a2\n", "tasks (Tasks): unchanged"} {
		if !strings.Contains(text, want) {
			t.Errorf("Text lacks %q:\n%s", want, text)
		}
	}
	quiet, _ := Compute(Delivered{SessionID: "br_home", Parts: map[string]string{"agents": sharedHead + "a\n", "tasks": "t\n"}}, "br_home", parts("a\n", "t\n"), time.Now())
	if !strings.Contains(quiet.Text(), "nothing changed since the last turn") {
		t.Errorf("quiet Text = %s", quiet.Text())
	}
}

// A part whose changes would run longer than the part itself is sent whole,
// so a delivery is never longer than the parts' own budgets.
func TestAPartRewrittenMoreThanEditedIsSentWhole(t *testing.T) {
	now := time.Date(2026, 12, 7, 20, 0, 0, 0, time.UTC)
	previous := Delivered{SessionID: "br_home", Parts: map[string]string{"agents": "a\nb\nc\nd\n"}}
	changes, _ := Compute(previous, "br_home", []Part{{Name: "agents", Title: "Agents", Content: "w\nx\ny\nz\n"}}, now)
	part := changes.Parts[0]
	if part.Status != StatusRewritten || part.Content != "w\nx\ny\nz\n" || len(part.Lines) != 0 {
		t.Fatalf("part = %+v, want it whole", part)
	}
	if text := changes.Text(); !strings.Contains(text, "here it is whole, 4 lines") || strings.Contains(text, "- a") {
		t.Errorf("text = %q", text)
	}
	small, _ := Compute(previous, "br_home", []Part{{Name: "agents", Title: "Agents", Content: "a\nb\nc\nD\n"}}, now)
	if small.Parts[0].Status != StatusChanged {
		t.Errorf("a one-line edit = %+v, want the lines", small.Parts[0])
	}
}

// deliveredInMemory keeps the cursor in memory for the tests.
type deliveredInMemory struct {
	delivered Delivered
}

func (d *deliveredInMemory) AdvanceDelivered(_ context.Context, advance func(previous Delivered) (Delivered, error)) error {
	next, err := advance(d.delivered)
	if err != nil {
		return err
	}
	d.delivered = next
	return nil
}

func (d *deliveredInMemory) LastDelivered(context.Context) (Delivered, error) {
	return d.delivered, nil
}
