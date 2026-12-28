// Package agentsummary builds the "agent task summary" the orchestrator is
// given: current/recent sessions, categorized, each joined to the summary of
// the task tied to it, then the sessions on each connected peer server in a
// group of their own. It is deliberately bounded and reports its own token
// estimate so we can see exactly how much context it would cost.
package agentsummary

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/bridgeclient"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/issuecards"
	"github.com/kayushkin/llm-bridge/msg"
)

// Category buckets a session into how the orchestrator should think about it.
type Category string

const (
	CatChat     Category = "chat"     // interactive, human-facing
	CatTask     Category = "task"     // autonomous background work
	CatSubagent Category = "subagent" // spawned by another session
	CatSystem   Category = "system"   // infra noise (renamer, conformance, ...)
	CatOther    Category = "other"
	// CatPeer is a group of sessions on another llm-bridge-server connected
	// to this one. Its ids are that server's.
	CatPeer Category = "peer"
)

// Categorize maps a session to a bucket using the real bridge taxonomy. The
// sweep uses it too: only a chat finishing wakes the orchestrator.
//
// Subagents (Task-tool children of another session) are treated as system/noise
// here on purpose: the orchestrator is a session MANAGER, not an agent manager
// — it monitors that top-level sessions exist and their status, and does not
// track the internal subagent work a session spawns. A subagent belongs to its
// parent session's work, not to the orchestrator's view.
func Categorize(s bridgeclient.Session) Category {
	switch s.Purpose {
	case "renamer", "conformance", "harness-watch", "healthcheck", "herald",
		"subagent", "workflow-subagent", "delegate":
		return CatSystem
	case "autoworker", "scheduled-task":
		return CatTask
	case "chat":
		return CatChat
	}
	switch s.Type {
	case "system", "herald":
		return CatSystem
	case "interactive":
		return CatChat
	case "autonomous":
		return CatTask
	}
	return CatOther
}

// isActive says whether the session is at work or waits on a person.
func isActive(state string) bool {
	return isWorking(state) || msg.SessionState(state).IsBlockedOnUser()
}

// Options tune selection so the UI can experiment live.
type Options struct {
	WindowHours   int  // include finished sessions updated within this window
	IncludeSystem bool // include the infra-noise category
	PerCategory   int  // cap rows per category
}

// DefaultWindowHours is how far back a finished session still counts, when
// Options names no window.
const DefaultWindowHours = 6

// WindowStart is the earliest update a finished session may have and still be
// listed: the sessions a caller must read for Assemble to see what it shows.
func (o Options) WindowStart(now time.Time) time.Time {
	return now.Add(-time.Duration(o.withDefaults().WindowHours) * time.Hour)
}

func (o Options) withDefaults() Options {
	if o.WindowHours == 0 {
		o.WindowHours = DefaultWindowHours
	}
	if o.PerCategory == 0 {
		o.PerCategory = 15
	}
	return o
}

type TaskRef struct {
	CardID  string `json:"card_id"`
	ItemID  string `json:"item_id"` // noteboard item id (for revisions / deep link)
	Title   string `json:"title"`
	Status  string `json:"status"`
	Summary string `json:"summary"`
}

type SessionRow struct {
	SessionID string   `json:"session_id"`
	Name      string   `json:"name"`
	State     string   `json:"state"`
	Harness   string   `json:"harness"`
	Model     string   `json:"model"`
	Purpose   string   `json:"purpose"`
	Origin    string   `json:"origin"`
	Category  Category `json:"category"`
	Active    bool     `json:"active"`
	UpdatedAt string   `json:"updated_at"`
	Task      *TaskRef `json:"task,omitempty"`
	// PeerConnectionID and ServerName are set on a session on a connected
	// server: this bridge's id for the connection, and that server's name.
	// SessionID is then that server's id, which means nothing here.
	PeerConnectionID string `json:"peer_connection_id,omitempty"`
	ServerName       string `json:"server_name,omitempty"`
	// Brief is the chat's brief from llm-bridge-server with its open loose
	// ends; nil for a session that is not a chat or that no turn has briefed.
	Brief *msg.SessionBriefView `json:"brief,omitempty"`
	// Remarks are the orchestrator's own open remarks on the session.
	Remarks []Remark `json:"remarks,omitempty"`
}

// Remark is one open remark the orchestrator left on a session.
type Remark struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// BriefReader reads chat briefs from llm-bridge-server.
type BriefReader interface {
	SessionBriefs(ctx context.Context, sessionIDs []string) ([]msg.SessionBriefView, error)
}

// recentTurnChangesShown is how many of a chat's latest turn changes the
// summary lists.
const recentTurnChangesShown = 3

type Group struct {
	Category Category     `json:"category"`
	Rows     []SessionRow `json:"rows"`
	Tokens   int          `json:"tokens"` // estimated tokens this group's rendered text costs
	// PeerConnectionID and ServerName name the connected server a CatPeer
	// group's sessions are on, and Error why they could not be read.
	PeerConnectionID string `json:"peer_connection_id,omitempty"`
	ServerName       string `json:"server_name,omitempty"`
	Error            string `json:"error,omitempty"`
}

type Summary struct {
	GeneratedAt   time.Time      `json:"generated_at"`
	Groups        []Group        `json:"groups"`
	FilteredOut   map[string]int `json:"filtered_out"` // category -> excluded count
	Counts        map[string]int `json:"counts"`       // category -> included count
	TokenEstimate int            `json:"token_estimate"`
	// PeerConnectionsError is why this bridge's peer connections could not
	// be listed; the summary then has no peer groups.
	PeerConnectionsError string `json:"peer_connections_error,omitempty"`
	// BriefsError says the chat briefs could not be read; the chats are then
	// listed without them.
	BriefsError string `json:"briefs_error,omitempty"`
	// CardsError says how many sessions' kanban cards could not be read,
	// with the first failure; those sessions are listed without cards.
	CardsError string `json:"cards_error,omitempty"`
	Rendered   string `json:"rendered"` // the exact text the orchestrator would receive
}

// CardFetcher fetches the cards tied to a session (injected for testability).
type CardFetcher interface {
	CardsForSession(ctx context.Context, sessionID string) ([]issuecards.Card, error)
}

// PeerServer is what one connected server answered for its sessions.
type PeerServer struct {
	// ConnectionID is this bridge's id for the connection.
	ConnectionID string
	// ServerName is the name the server reported for itself, or the
	// connection's label while it has reported none.
	ServerName string
	Sessions   []bridgeclient.Session
	// Err is why its sessions could not be read.
	Err error
}

// Peers is every live peer connection's sessions, or why the connections
// could not be listed.
type Peers struct {
	Servers []PeerServer
	Err     error
}

// PeerReader reads the bridge's peer connections and the sessions on the
// server at the other end of one (bridgeclient.Client).
type PeerReader interface {
	PeerConnections(ctx context.Context) ([]msg.PeerConnectionView, error)
	PeerSessions(ctx context.Context, connectionID string) ([]bridgeclient.Session, error)
}

// ReadPeers reads the sessions on every connected server. A removed connection is left out; one that holds no access
// there, or whose sessions could not be read, is kept with its error, so the
// reader sees a server it is missing rather than nothing.
func ReadPeers(ctx context.Context, reader PeerReader) Peers {
	views, err := reader.PeerConnections(ctx)
	if err != nil {
		return Peers{Err: err}
	}
	var peers Peers
	for _, view := range views {
		if view.Connection.RemovedAt != nil {
			continue
		}
		// The bridge's own rule (msg.PeerConnectionView): show the name the
		// server reports, and the label typed at connection only while it
		// reports none.
		server := PeerServer{ConnectionID: view.Connection.ID, ServerName: view.OtherServerName}
		if server.ServerName == "" {
			server.ServerName = view.Connection.DisplayName
		}
		if view.AccessHeld == nil {
			server.Err = fmt.Errorf("this server holds no access on %s", server.ServerName)
		} else {
			server.Sessions, server.Err = reader.PeerSessions(ctx, view.Connection.ID)
		}
		peers.Servers = append(peers.Servers, server)
	}
	return peers
}

// Assemble selects the current/recent sessions, joins each to its task card,
// adds a group per connected server, and produces the bounded summary plus a
// token estimate. A peer's sessions are never joined to cards: kanban links
// a card to this server's session ids, and a peer's ids are its own.
//
// Each chat also carries its brief (read from briefs, which may be nil) and
// the orchestrator's open remarks on it (remarks, by session id).
func Assemble(ctx context.Context, sessions []bridgeclient.Session, peers Peers, cards CardFetcher, briefs BriefReader, remarks map[string][]Remark, now time.Time, opts Options) Summary {
	cutoff := opts.WindowStart(now)
	opts = opts.withDefaults()

	filtered := map[string]int{}
	selected := map[Category][]bridgeclient.Session{}
	for _, s := range sessions {
		cat := Categorize(s)
		if !opts.inWindow(s, cat, cutoff) {
			filtered[string(cat)]++
			continue
		}
		selected[cat] = append(selected[cat], s)
	}

	order := []Category{CatChat, CatTask, CatSubagent, CatOther, CatSystem}

	// Select + cap per category first, then fetch cards for exactly the
	// surviving sessions — in parallel, so the join doesn't serialize dozens of
	// HTTP round trips.
	capped := map[Category][]bridgeclient.Session{}
	var toFetch []string
	for _, cat := range order {
		list := opts.capped(selected[cat], filtered, string(cat))
		if len(list) == 0 {
			continue
		}
		capped[cat] = list
		for _, s := range list {
			toFetch = append(toFetch, s.SessionID)
		}
	}
	cardMap, cardsError := fetchCards(ctx, cards, toFetch)
	briefBySession, briefsError := readBriefs(ctx, briefs, capped[CatChat])

	counts := map[string]int{}
	var groups []Group
	for _, cat := range order {
		list := capped[cat]
		if len(list) == 0 {
			continue
		}
		var rows []SessionRow
		for _, s := range list {
			row := buildRow(s, cat, cardMap[s.SessionID])
			if cat == CatChat {
				row.Brief = briefBySession[s.SessionID]
			}
			row.Remarks = remarks[s.SessionID]
			rows = append(rows, row)
		}
		counts[string(cat)] = len(rows)
		g := Group{Category: cat, Rows: rows}
		g.Tokens = estTokens(renderGroup(g))
		groups = append(groups, g)
	}

	for _, peer := range peers.Servers {
		g := opts.peerGroup(peer, cutoff, filtered)
		counts[string(CatPeer)+":"+peer.ConnectionID] = len(g.Rows)
		groups = append(groups, g)
	}

	sum := Summary{
		GeneratedAt: now,
		Groups:      groups,
		FilteredOut: filtered,
		Counts:      counts,
	}
	if peers.Err != nil {
		sum.PeerConnectionsError = peers.Err.Error()
	}
	if briefsError != nil {
		sum.BriefsError = briefsError.Error()
	}
	if cardsError != nil {
		sum.CardsError = cardsError.Error()
	}
	sum.Rendered = render(sum)
	sum.TokenEstimate = estTokens(sum.Rendered)
	return sum
}

// inWindow says whether a session of category cat belongs in the summary:
// not a system session unless those are asked for, and running or updated
// since cutoff.
func (opts Options) inWindow(s bridgeclient.Session, cat Category, cutoff time.Time) bool {
	if cat == CatSystem && !opts.IncludeSystem {
		return false
	}
	return isActive(s.State) || parseTime(s.UpdatedAt).After(cutoff)
}

// capped sorts list active first, then newest, and keeps the first
// PerCategory, counting the rest under filteredKey.
func (opts Options) capped(list []bridgeclient.Session, filtered map[string]int, filteredKey string) []bridgeclient.Session {
	if len(list) == 0 {
		return nil
	}
	sortActiveThenNewest(list)
	if len(list) > opts.PerCategory {
		filtered[filteredKey] += len(list) - opts.PerCategory
		list = list[:opts.PerCategory]
	}
	return list
}

// readBriefs reads the briefs of the chats, by session id. briefs may be nil.
func readBriefs(ctx context.Context, briefs BriefReader, chats []bridgeclient.Session) (map[string]*msg.SessionBriefView, error) {
	briefBySession := map[string]*msg.SessionBriefView{}
	if briefs == nil || len(chats) == 0 {
		return briefBySession, nil
	}
	chatIDs := make([]string, 0, len(chats))
	for _, s := range chats {
		chatIDs = append(chatIDs, s.SessionID)
	}
	views, err := briefs.SessionBriefs(ctx, chatIDs)
	for i := range views {
		if views[i].Brief != nil {
			briefBySession[views[i].Brief.SessionID] = &views[i]
		}
	}
	return briefBySession, err
}

// peerGroup is the group of one connected server's sessions, counting those
// left out under "peer:<connection id>" in filtered.
func (opts Options) peerGroup(peer PeerServer, cutoff time.Time, filtered map[string]int) Group {
	key := string(CatPeer) + ":" + peer.ConnectionID
	g := Group{Category: CatPeer, PeerConnectionID: peer.ConnectionID, ServerName: peer.ServerName}
	if peer.Err != nil {
		g.Error = peer.Err.Error()
	}
	var list []bridgeclient.Session
	for _, s := range peer.Sessions {
		if !opts.inWindow(s, Categorize(s), cutoff) {
			filtered[key]++
			continue
		}
		list = append(list, s)
	}
	for _, s := range opts.capped(list, filtered, key) {
		row := buildRow(s, Categorize(s), nil)
		row.PeerConnectionID = peer.ConnectionID
		row.ServerName = peer.ServerName
		g.Rows = append(g.Rows, row)
	}
	g.Tokens = estTokens(renderGroup(g))
	return g
}

// fetchCards fetches cards for the given session IDs concurrently (bounded
// pool). A session with no card yields no entry. Failed fetches yield no
// entry either, and the error says how many failed and how the first one
// did, so the part can say its cards are missing rather than look as if no
// session had any.
func fetchCards(ctx context.Context, cards CardFetcher, ids []string) (map[string][]issuecards.Card, error) {
	out := map[string][]issuecards.Card{}
	if cards == nil || len(ids) == 0 {
		return out, nil
	}
	const workers = 12
	type res struct {
		id  string
		cs  []issuecards.Card
		err error
	}
	jobs := make(chan string)
	results := make(chan res)
	done := make(chan struct{})
	for i := 0; i < workers; i++ {
		go func() {
			for id := range jobs {
				cs, err := cards.CardsForSession(ctx, id)
				results <- res{id, cs, err}
			}
		}()
	}
	go func() {
		for _, id := range ids {
			jobs <- id
		}
		close(jobs)
	}()
	failed := 0
	var firstFailure error
	go func() {
		for i := 0; i < len(ids); i++ {
			r := <-results
			if r.err != nil {
				failed++
				if firstFailure == nil {
					firstFailure = r.err
				}
				continue
			}
			if len(r.cs) > 0 {
				out[r.id] = r.cs
			}
		}
		close(done)
	}()
	<-done
	if failed > 0 {
		return out, fmt.Errorf("%d of %d sessions' cards could not be read; the first: %w", failed, len(ids), firstFailure)
	}
	return out, nil
}

// sortActiveThenNewest puts the active sessions first, then the most recently
// updated.
func sortActiveThenNewest(list []bridgeclient.Session) {
	sort.SliceStable(list, func(i, j int) bool {
		ai, aj := isActive(list[i].State), isActive(list[j].State)
		if ai != aj {
			return ai
		}
		return list[i].UpdatedAt > list[j].UpdatedAt
	})
}

func buildRow(s bridgeclient.Session, cat Category, cs []issuecards.Card) SessionRow {
	row := SessionRow{
		SessionID: s.SessionID,
		Name:      trim(s.DisplayName, 70),
		State:     s.State,
		Harness:   s.Harness,
		Model:     s.Info.Model,
		Purpose:   s.Purpose,
		Origin:    s.Origin,
		Category:  cat,
		Active:    isActive(s.State),
		UpdatedAt: s.UpdatedAt,
	}
	if len(cs) == 0 {
		return row // fail soft: a session with no card just shows bare metadata
	}
	c := cs[0]
	row.Task = &TaskRef{
		CardID:  c.CardID,
		ItemID:  c.Item.ID,
		Title:   trim(c.Item.Title, 90),
		Status:  c.Item.Status,
		Summary: summarize(c.Item.Body, 200),
	}
	return row
}

// --- rendering (this text IS what the orchestrator receives) ---

var catLabel = map[Category]string{
	CatChat: "CHATS (interactive)", CatTask: "TASKS (autonomous)",
	CatSubagent: "SUBAGENTS", CatOther: "OTHER", CatSystem: "SYSTEM",
}

func render(s Summary) string {
	var b strings.Builder
	for _, g := range s.Groups {
		b.WriteString(renderGroup(g))
	}
	if s.BriefsError != "" {
		fmt.Fprintf(&b, "## CHAT BRIEFS: could not read them, so the chats above are listed without them: %s\n", s.BriefsError)
	}
	if s.CardsError != "" {
		fmt.Fprintf(&b, "## KANBAN CARDS: some could not be read, so those sessions are listed without them: %s\n", s.CardsError)
	}
	if s.PeerConnectionsError != "" {
		fmt.Fprintf(&b, "## PEER SERVERS: could not list the connections: %s\n", s.PeerConnectionsError)
	}
	return b.String()
}

// renderGroup writes a peer group's sessions as [<server> session:<id>], never
// as the bare [session:<id>] a local one gets, so its ids are never read as
// this server's.
func renderGroup(g Group) string {
	var b strings.Builder
	if g.Category == CatPeer {
		fmt.Fprintf(&b, "## PEER SERVER %s, connection %s; these session ids are %s's, not this server's (%d)\n", g.ServerName, g.PeerConnectionID, g.ServerName, len(g.Rows))
		if g.Error != "" {
			fmt.Fprintf(&b, "- could not read its sessions: %s\n", g.Error)
		}
	} else {
		fmt.Fprintf(&b, "## %s (%d)\n", catLabel[g.Category], len(g.Rows))
	}
	for _, r := range g.Rows {
		model := r.Model
		if model == "" {
			model = r.Harness
		}
		sessionTag := "session:" + r.SessionID
		if r.ServerName != "" {
			sessionTag = r.ServerName + " " + sessionTag
		}
		fmt.Fprintf(&b, "- [%s] %s (%s) [%s]\n", r.State, r.Name, model, sessionTag)
		renderBrief(&b, r.Brief)
		for _, remark := range r.Remarks {
			fmt.Fprintf(&b, "    your remark [%s]: %s\n", remark.ID, trim(remark.Text, 300))
		}
		if r.Task != nil {
			fmt.Fprintf(&b, "    task: %s [%s] [task:%s]\n", r.Task.Title, r.Task.Status, r.Task.CardID)
			if r.Task.Summary != "" {
				fmt.Fprintf(&b, "    %s\n", r.Task.Summary)
			}
		}
	}
	return b.String()
}

// renderBrief writes a chat's brief under its row: the goal, the current step,
// the latest turn changes, and each open loose end with its id.
func renderBrief(b *strings.Builder, view *msg.SessionBriefView) {
	if view == nil || view.Brief == nil {
		return
	}
	fmt.Fprintf(b, "    goal: %s\n", trim(view.Brief.OverallGoal, 300))
	if view.Brief.CurrentStep != "" {
		fmt.Fprintf(b, "    now: %s\n", trim(view.Brief.CurrentStep, 300))
	}
	var changes []msg.SessionBriefRevision
	for i := len(view.Revisions) - 1; i >= 0 && len(changes) < recentTurnChangesShown; i-- {
		if view.Revisions[i].TurnChange != "" || view.Revisions[i].GoalChanged {
			changes = append(changes, view.Revisions[i])
		}
	}
	for i := len(changes) - 1; i >= 0; i-- {
		change := changes[i]
		parts := []string{}
		if change.GoalChanged {
			parts = append(parts, "goal changed to: "+change.OverallGoal)
		}
		if change.TurnChange != "" {
			parts = append(parts, change.TurnChange)
		}
		text := strings.Join(parts, "; ")
		fmt.Fprintf(b, "    changed %s: %s\n", change.CreatedAt.UTC().Format("01-02 15:04Z"), trim(text, 300))
	}
	for _, looseEnd := range view.LooseEnds {
		if looseEnd.State != msg.LooseEndOpen {
			continue
		}
		fmt.Fprintf(b, "    loose end [%s] (%s, %s): %s\n", looseEnd.ID, looseEnd.Kind, looseEnd.CreatedAt.UTC().Format("01-02 15:04Z"), trim(looseEnd.Text, 300))
	}
}

// --- helpers ---

func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

func trim(s string, n int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if len(s) > n {
		return s[:n-1] + "…"
	}
	return s
}

// summarize collapses a markdown card body to a single short line.
func summarize(body string, n int) string {
	body = strings.ReplaceAll(body, "*", "")
	fields := strings.Fields(body)
	one := strings.Join(fields, " ")
	return trim(one, n)
}

// estTokens is the standard rough heuristic: ~4 chars/token for English.
func estTokens(s string) int { return (len(s) + 3) / 4 }
