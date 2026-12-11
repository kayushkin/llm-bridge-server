// Package changes works out what the orchestrator's home session has not yet
// been told. The context parts (agents, tasks) are recomputed at the start of
// every turn of the home session and compared, line by line, with the parts as
// that session last received them. The session gets the whole of every part on
// its first turn and only the lines that changed after that.
//
// What the session last received is the cursor, kept in one JSON file. Taking
// the changes advances it; peeking does not.
package changes

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Part is one context part as it stands now. A part that could not be read
// carries Err and no Content.
type Part struct {
	Name    string
	Title   string
	Content string
	Err     error
}

// The status of one part in a delivery.
const (
	StatusFull       = "full"       // the whole part: the session's first delivery, or a part it has never had
	StatusRewritten  = "rewritten"  // the whole part again, because its changes would have been longer than it
	StatusChanged    = "changed"    // only the lines added and removed
	StatusUnchanged  = "unchanged"  // nothing
	StatusUnreadable = "unreadable" // the part could not be read; the cursor for it stays where it was
)

// Line is one added ("+") or removed ("-") line.
type Line struct {
	Op   string `json:"op"`
	Text string `json:"text"`
}

// PartChange is what one part contributes to a delivery.
type PartChange struct {
	Part    string `json:"part"`
	Title   string `json:"title"`
	Status  string `json:"status"`
	Content string `json:"content,omitempty"` // StatusFull only
	Lines   []Line `json:"lines,omitempty"`   // StatusChanged only
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	Error   string `json:"error,omitempty"` // StatusUnreadable only
}

// Changes is one delivery to the home session.
type Changes struct {
	SessionID string `json:"session_id"`
	// Full is true on the first delivery to this session, when every part is
	// sent whole.
	Full bool `json:"full"`
	// Since is when the session last received the parts; zero when Full.
	Since time.Time    `json:"since,omitzero"`
	At    time.Time    `json:"at"`
	Parts []PartChange `json:"parts"`
}

// Delivered is the cursor: the parts as one session last received them.
type Delivered struct {
	SessionID   string            `json:"session_id"`
	DeliveredAt time.Time         `json:"delivered_at"`
	Parts       map[string]string `json:"parts"`
}

// Cursor keeps Delivered in a file.
type Cursor struct {
	path string
	mu   sync.Mutex
}

func OpenCursor(path string) *Cursor { return &Cursor{path: path} }

// Take works out the changes for sessionID and advances the cursor to parts.
func (c *Cursor) Take(sessionID string, parts []Part, now time.Time) (Changes, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	previous, err := c.read()
	if err != nil {
		return Changes{}, err
	}
	changes, next := Compute(previous, sessionID, parts, now)
	if err := c.write(next); err != nil {
		return Changes{}, err
	}
	return changes, nil
}

// Peek works out the changes for sessionID and leaves the cursor alone.
func (c *Cursor) Peek(sessionID string, parts []Part, now time.Time) (Changes, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	previous, err := c.read()
	if err != nil {
		return Changes{}, err
	}
	changes, _ := Compute(previous, sessionID, parts, now)
	return changes, nil
}

func (c *Cursor) read() (Delivered, error) {
	b, err := os.ReadFile(c.path)
	if os.IsNotExist(err) {
		return Delivered{}, nil
	}
	if err != nil {
		return Delivered{}, fmt.Errorf("read the delivered parts: %w", err)
	}
	var d Delivered
	if err := json.Unmarshal(b, &d); err != nil {
		return Delivered{}, fmt.Errorf("read the delivered parts at %s: %w", c.path, err)
	}
	return d, nil
}

func (c *Cursor) write(d Delivered) error {
	if err := os.MkdirAll(filepath.Dir(c.path), 0o755); err != nil {
		return err
	}
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	tmp := c.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, c.path)
}

// Compute compares parts with what sessionID last received. A cursor kept for
// another session counts as nothing received: a new home session starts from
// the whole of every part. It returns the changes and the cursor that taking
// them leaves, in which an unreadable part keeps its previous content.
func Compute(previous Delivered, sessionID string, parts []Part, now time.Time) (Changes, Delivered) {
	full := previous.SessionID != sessionID
	changes := Changes{SessionID: sessionID, Full: full, At: now}
	next := Delivered{SessionID: sessionID, DeliveredAt: now, Parts: map[string]string{}}
	if !full {
		changes.Since = previous.DeliveredAt
		for name, content := range previous.Parts {
			next.Parts[name] = content
		}
	}
	for _, part := range parts {
		change := PartChange{Part: part.Name, Title: part.Title}
		if part.Err != nil {
			change.Status = StatusUnreadable
			change.Error = part.Err.Error()
			changes.Parts = append(changes.Parts, change)
			continue
		}
		before, had := next.Parts[part.Name]
		switch {
		case !had:
			change.Status = StatusFull
			change.Content = part.Content
			change.Added = len(splitLines(part.Content))
		case before == part.Content:
			change.Status = StatusUnchanged
		default:
			lines := Diff(before, part.Content)
			// A part rewritten more than it was edited reads shorter whole,
			// and whole it is never longer than the part's own budget.
			if linesLength(lines) > len(part.Content) {
				change.Status = StatusRewritten
				change.Content = part.Content
				change.Added = len(splitLines(part.Content))
				break
			}
			change.Status = StatusChanged
			change.Lines = lines
			for _, line := range change.Lines {
				if line.Op == "+" {
					change.Added++
				} else {
					change.Removed++
				}
			}
		}
		next.Parts[part.Name] = part.Content
		changes.Parts = append(changes.Parts, change)
	}
	return changes, next
}

// largestComparison bounds the table the line diff builds, in cells. Past it
// the diff gives up on pairing lines and reports every old line of the
// differing middle removed and every new one added: still true, only longer.
const largestComparison = 16_000_000

// Diff lists the lines removed from before and added in after, in order, with
// the lines both share left out.
func Diff(before, after string) []Line {
	a, b := splitLines(before), splitLines(after)
	// The common head and tail are most of a part that changed a little.
	head := 0
	for head < len(a) && head < len(b) && a[head] == b[head] {
		head++
	}
	tail := 0
	for tail < len(a)-head && tail < len(b)-head && a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}
	a, b = a[head:len(a)-tail], b[head:len(b)-tail]

	var out []Line
	if len(a)*len(b) > largestComparison {
		for _, line := range a {
			out = append(out, Line{"-", line})
		}
		for _, line := range b {
			out = append(out, Line{"+", line})
		}
		return out
	}
	// longest[i][j] is the longest common subsequence of a[i:] and b[j:].
	width := len(b) + 1
	longest := make([]int32, (len(a)+1)*width)
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				longest[i*width+j] = longest[(i+1)*width+j+1] + 1
			} else {
				longest[i*width+j] = max(longest[(i+1)*width+j], longest[i*width+j+1])
			}
		}
	}
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			i++
			j++
		case longest[(i+1)*width+j] >= longest[i*width+j+1]:
			out = append(out, Line{"-", a[i]})
			i++
		default:
			out = append(out, Line{"+", b[j]})
			j++
		}
	}
	for ; i < len(a); i++ {
		out = append(out, Line{"-", a[i]})
	}
	for ; j < len(b); j++ {
		out = append(out, Line{"+", b[j]})
	}
	return out
}

// linesLength is how many bytes the lines take as Text writes them.
func linesLength(lines []Line) int {
	total := 0
	for _, line := range lines {
		total += len(line.Op) + 1 + len(line.Text) + 1
	}
	return total
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// Text renders the delivery as the home session reads it.
func (c Changes) Text() string {
	var b strings.Builder
	b.WriteString(c.Heading())
	b.WriteString("\n")
	for _, part := range c.Parts {
		fmt.Fprintf(&b, "\n### %s\n", part.summary())
		switch part.Status {
		case StatusFull, StatusRewritten:
			b.WriteString(part.Content)
			if !strings.HasSuffix(part.Content, "\n") {
				b.WriteString("\n")
			}
		case StatusChanged:
			for _, line := range part.Lines {
				fmt.Fprintf(&b, "%s %s\n", line.Op, line.Text)
			}
		}
	}
	return b.String()
}

// Heading says what kind of delivery this is.
func (c Changes) Heading() string {
	at := c.At.UTC().Format("2006-01-02 15:04Z")
	if c.Full {
		return fmt.Sprintf("## orchestratord context, %s: the whole of every part, because this is the first turn orchestratord has seen in home session %s. Later turns carry only the lines that changed.", at, c.SessionID)
	}
	changed := false
	for _, part := range c.Parts {
		changed = changed || part.Status != StatusUnchanged
	}
	if !changed {
		return fmt.Sprintf("## orchestratord context, %s: nothing changed since the last turn (%s).", at, c.Since.UTC().Format("2006-01-02 15:04Z"))
	}
	return fmt.Sprintf("## orchestratord context, %s: what changed since the last turn (%s). \"+\" is a line added, \"-\" a line removed; lines not shown are as they were.", at, c.Since.UTC().Format("2006-01-02 15:04Z"))
}

func (p PartChange) summary() string {
	switch p.Status {
	case StatusFull:
		return fmt.Sprintf("%s (%s): whole part, %d lines", p.Part, p.Title, p.Added)
	case StatusRewritten:
		return fmt.Sprintf("%s (%s): changed more than it stayed, so here it is whole, %d lines; it replaces what you had", p.Part, p.Title, p.Added)
	case StatusChanged:
		return fmt.Sprintf("%s (%s): %d lines added, %d removed", p.Part, p.Title, p.Added, p.Removed)
	case StatusUnreadable:
		return fmt.Sprintf("%s (%s): COULD NOT BE READ, so this turn does not know what changed in it: %s", p.Part, p.Title, p.Error)
	default:
		return fmt.Sprintf("%s (%s): unchanged", p.Part, p.Title)
	}
}
