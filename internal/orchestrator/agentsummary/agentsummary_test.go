package agentsummary

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/bridgeclient"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/issuecards"
	"github.com/kayushkin/llm-bridge/msg"
)

// The purpose/type/origin mixes seen finishing on 2026-09-28. Only the
// person-started chat is a chat: the sweep wakes the orchestrator on nothing else.
func TestCategorizeCallsOnlyAPersonStartedSessionAChat(t *testing.T) {
	cases := []struct {
		session bridgeclient.Session
		want    Category
	}{
		{bridgeclient.Session{Purpose: "chat", Type: "interactive", Origin: "frontend"}, CatChat},
		{bridgeclient.Session{Purpose: "autoworker", Type: "autonomous", Origin: "scheduler"}, CatTask},
		{bridgeclient.Session{Purpose: "oneshot", Type: "external", Origin: "discovery"}, CatOther},
		{bridgeclient.Session{Purpose: "discovered", Type: "external", Origin: "discovery"}, CatOther},
		{bridgeclient.Session{Purpose: "renamer", Type: "system", Origin: "llm-bridge-server"}, CatSystem},
		{bridgeclient.Session{Purpose: "subagent", Type: "system", Origin: "llm-bridge-claudecode"}, CatSystem},
		{bridgeclient.Session{Purpose: "delegate", Type: "autonomous", Origin: "bridge-agent"}, CatSystem},
		{bridgeclient.Session{Purpose: "herald", Type: "herald", Origin: "ask"}, CatSystem},
	}
	for _, c := range cases {
		if got := Categorize(c.session); got != c.want {
			t.Errorf("Categorize(%s/%s/%s) = %s, want %s", c.session.Purpose, c.session.Type, c.session.Origin, got, c.want)
		}
	}
}

type fakePeerReader struct {
	views    []msg.PeerConnectionView
	listErr  error
	sessions map[string][]bridgeclient.Session
	read     []string
}

func (f *fakePeerReader) PeerConnections(_ context.Context) ([]msg.PeerConnectionView, error) {
	return f.views, f.listErr
}

func (f *fakePeerReader) PeerSessions(_ context.Context, connectionID string) ([]bridgeclient.Session, error) {
	f.read = append(f.read, connectionID)
	sessions, ok := f.sessions[connectionID]
	if !ok {
		return nil, errors.New("status 502: peer socket is not connected")
	}
	return sessions, nil
}

// A removed connection is left out, a connection holding no access is kept
// with an error and never called, and a server is named as the bridge names
// it: its reported name, or the label typed at connection while it has none.
func TestReadPeersNamesEachLiveServerAndKeepsItsError(t *testing.T) {
	removedAt := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	access := &msg.PeerAccess{}
	reader := &fakePeerReader{
		views: []msg.PeerConnectionView{
			{Connection: msg.PeerConnection{ID: "peer_connection_000001", DisplayName: "typed label"}, OtherServerName: "laptop", AccessHeld: access},
			{Connection: msg.PeerConnection{ID: "peer_connection_000002", DisplayName: "desktop"}, AccessHeld: access},
			{Connection: msg.PeerConnection{ID: "peer_connection_000003", DisplayName: "gone", RemovedAt: &removedAt}, AccessHeld: access},
			{Connection: msg.PeerConnection{ID: "peer_connection_000004", DisplayName: "no-access"}},
		},
		sessions: map[string][]bridgeclient.Session{"peer_connection_000001": {{SessionID: "br_1"}}},
	}
	peers := ReadPeers(context.Background(), reader)
	if peers.Err != nil {
		t.Fatalf("Err = %v", peers.Err)
	}
	if len(peers.Servers) != 3 {
		t.Fatalf("servers = %+v, want the three not removed", peers.Servers)
	}
	if got := peers.Servers[0]; got.ServerName != "laptop" || got.Err != nil || len(got.Sessions) != 1 {
		t.Errorf("first server = %+v, want laptop with its one session", got)
	}
	if got := peers.Servers[1]; got.ServerName != "desktop" || got.Err == nil {
		t.Errorf("second server = %+v, want desktop, named by its label, with the read's error", got)
	}
	if got := peers.Servers[2]; got.ServerName != "no-access" || got.Err == nil || !strings.Contains(got.Err.Error(), "no access") {
		t.Errorf("third server = %+v, want an error saying it holds no access", got)
	}
	if strings.Join(reader.read, ",") != "peer_connection_000001,peer_connection_000002" {
		t.Errorf("read the sessions of %v, want only the two live connections holding access", reader.read)
	}

	reader = &fakePeerReader{listErr: errors.New("status 403: operator_route")}
	if peers := ReadPeers(context.Background(), reader); peers.Err == nil || len(peers.Servers) != 0 {
		t.Errorf("with the list refused, ReadPeers = %+v, want only the error", peers)
	}
}

type recordingCardFetcher struct{ asked []string }

func (f *recordingCardFetcher) CardsForSession(_ context.Context, sessionID string) ([]issuecards.Card, error) {
	f.asked = append(f.asked, sessionID)
	return nil, nil
}

// A peer's sessions get a group of their own, titled with the server's name,
// and each id is written with the server's name in front, so it is never read
// as this server's. Kanban is never asked about a peer's id: its links hold
// this server's ids, and the same br_ id may be a different session here.
func TestAssembleGroupsEachPeerServerAndMarksItsIds(t *testing.T) {
	now := time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)
	recent := now.Add(-time.Hour).Format(time.RFC3339)
	old := now.Add(-48 * time.Hour).Format(time.RFC3339)
	local := []bridgeclient.Session{{SessionID: "br_local", DisplayName: "local chat", Purpose: "chat", State: "idle", UpdatedAt: recent}}
	peers := Peers{Servers: []PeerServer{
		{ConnectionID: "peer_connection_000001", ServerName: "laptop", Sessions: []bridgeclient.Session{
			{SessionID: "br_far", DisplayName: "far chat", Purpose: "chat", State: "running", Harness: "codex", UpdatedAt: recent},
			{SessionID: "br_far_old", DisplayName: "old", Purpose: "chat", State: "idle", UpdatedAt: old},
			{SessionID: "br_far_renamer", Purpose: "renamer", State: "running", UpdatedAt: recent},
		}},
		{ConnectionID: "peer_connection_000002", ServerName: "desktop", Err: errors.New("status 502: peer socket is not connected")},
	}}
	cards := &recordingCardFetcher{}
	sum := Assemble(context.Background(), local, peers, cards, nil, nil, now, Options{})

	if strings.Join(cards.asked, ",") != "br_local" {
		t.Errorf("kanban was asked about %v, want only the local session", cards.asked)
	}
	if len(sum.Groups) != 3 {
		t.Fatalf("groups = %+v, want the local chats and one per peer", sum.Groups)
	}
	laptop := sum.Groups[1]
	if laptop.Category != CatPeer || laptop.PeerConnectionID != "peer_connection_000001" || laptop.ServerName != "laptop" {
		t.Errorf("second group = %+v, want laptop's", laptop)
	}
	if len(laptop.Rows) != 1 || laptop.Rows[0].SessionID != "br_far" || laptop.Rows[0].ServerName != "laptop" || laptop.Rows[0].PeerConnectionID != "peer_connection_000001" {
		t.Errorf("laptop rows = %+v, want only the recent non-system session, marked as laptop's", laptop.Rows)
	}
	if sum.FilteredOut["peer:peer_connection_000001"] != 2 || sum.Counts["peer:peer_connection_000001"] != 1 {
		t.Errorf("filtered %v, counts %v", sum.FilteredOut, sum.Counts)
	}
	if sum.Groups[0].Rows[0].ServerName != "" {
		t.Errorf("a local row carries server %q", sum.Groups[0].Rows[0].ServerName)
	}
	for _, want := range []string{
		"[session:br_local]",
		"## PEER SERVER laptop, connection peer_connection_000001; these session ids are laptop's, not this server's (1)",
		"- [running] far chat (codex) [laptop session:br_far]",
		"## PEER SERVER desktop, connection peer_connection_000002; these session ids are desktop's, not this server's (0)",
		"- could not read its sessions: status 502: peer socket is not connected",
	} {
		if !strings.Contains(sum.Rendered, want) {
			t.Errorf("rendered text lacks %q:\n%s", want, sum.Rendered)
		}
	}
	if strings.Contains(sum.Rendered, "[session:br_far]") {
		t.Errorf("a peer's id is rendered as a local one:\n%s", sum.Rendered)
	}

	sum = Assemble(context.Background(), local, Peers{Err: errors.New("status 401")}, nil, nil, nil, now, Options{})
	if sum.PeerConnectionsError != "status 401" || !strings.Contains(sum.Rendered, "## PEER SERVERS: could not list the connections: status 401") {
		t.Errorf("with the list failed: error %q, rendered:\n%s", sum.PeerConnectionsError, sum.Rendered)
	}
}

type fixedBriefReader struct {
	views []msg.SessionBriefView
	err   error
	asked []string
}

func (f *fixedBriefReader) SessionBriefs(_ context.Context, sessionIDs []string) ([]msg.SessionBriefView, error) {
	f.asked = append(f.asked, sessionIDs...)
	return f.views, f.err
}

// A chat's row carries its goal, its current step, its latest turn changes,
// its open loose ends and the orchestrator's remarks, each loose end and
// remark with its id so the orchestrator can name it. Only chats are asked
// about.
func TestAssembleWritesEachChatsBriefUnderItsRow(t *testing.T) {
	now := time.Date(2026, 11, 2, 20, 0, 0, 0, time.UTC)
	recent := now.Add(-time.Hour).Format(time.RFC3339)
	sessions := []bridgeclient.Session{
		{SessionID: "br_chat", DisplayName: "backup time", Type: "interactive", Purpose: "chat", State: "idle", UpdatedAt: recent},
		{SessionID: "autoworker-1", DisplayName: "worker", Type: "autonomous", Purpose: "autoworker", State: "running", UpdatedAt: recent},
	}
	briefs := &fixedBriefReader{views: []msg.SessionBriefView{{
		Brief: &msg.SessionBrief{SessionID: "br_chat", OverallGoal: "Run the nightly backup at 02:00", CurrentStep: "Waiting for the person to pick a disk"},
		Revisions: []msg.SessionBriefRevision{
			{CreatedAt: now.Add(-2 * time.Hour), TurnChange: "scheduler job 81 moved to 02:00"},
			{CreatedAt: now.Add(-time.Hour)},
		},
		LooseEnds: []msg.LooseEnd{{ID: "loose_01", Kind: msg.LooseEndDroppedProblem, State: msg.LooseEndOpen, Text: "the disk is at 91%", CreatedAt: now.Add(-time.Hour)}},
	}}}
	remarks := map[string][]Remark{"br_chat": {{ID: "remark_000001", Text: "same disk as todo 1234"}}}

	sum := Assemble(context.Background(), sessions, Peers{}, nil, briefs, remarks, now, Options{})

	if strings.Join(briefs.asked, ",") != "br_chat" {
		t.Errorf("briefs asked for %v, want only the chat", briefs.asked)
	}
	for _, want := range []string{
		"    goal: Run the nightly backup at 02:00\n",
		"    now: Waiting for the person to pick a disk\n",
		"    changed 11-02 18:00Z: scheduler job 81 moved to 02:00\n",
		"    loose end [loose_01] (dropped_problem, 11-02 19:00Z): the disk is at 91%\n",
		"    your remark [remark_000001]: same disk as todo 1234\n",
	} {
		if !strings.Contains(sum.Rendered, want) {
			t.Errorf("rendered summary lacks %q:\n%s", want, sum.Rendered)
		}
	}
}

// A brief read that fails is said in the summary, not dropped in silence.
func TestAssembleSaysWhenTheBriefsCouldNotBeRead(t *testing.T) {
	now := time.Date(2026, 11, 2, 20, 0, 0, 0, time.UTC)
	sessions := []bridgeclient.Session{{SessionID: "br_chat", Type: "interactive", Purpose: "chat", State: "idle", UpdatedAt: now.Format(time.RFC3339)}}
	sum := Assemble(context.Background(), sessions, Peers{}, nil, &fixedBriefReader{err: errors.New("status 403")}, nil, now, Options{})
	if !strings.Contains(sum.Rendered, "CHAT BRIEFS: could not read them") || !strings.Contains(sum.Rendered, "status 403") {
		t.Errorf("rendered summary does not report the failed read:\n%s", sum.Rendered)
	}
}

type failingCardFetcher struct{}

func (failingCardFetcher) CardsForSession(_ context.Context, sessionID string) ([]issuecards.Card, error) {
	return nil, errors.New("kanban cards for " + sessionID + ": status 404")
}

// A card lookup that fails is named in the part. Dropping it made every
// session look as if it had no card for days after the bridge renamed the
// kanban prefix.
func TestAssembleSaysWhenCardsCouldNotBeRead(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	recent := now.Add(-time.Hour).Format(time.RFC3339)
	local := []bridgeclient.Session{
		{SessionID: "br_one", DisplayName: "one", Purpose: "chat", State: "idle", UpdatedAt: recent},
		{SessionID: "br_two", DisplayName: "two", Purpose: "chat", State: "idle", UpdatedAt: recent},
	}
	sum := Assemble(context.Background(), local, Peers{}, failingCardFetcher{}, nil, nil, now, Options{})

	if !strings.HasPrefix(sum.CardsError, "2 of 2 sessions' cards could not be read; the first: kanban cards for br_") {
		t.Errorf("CardsError = %q, want the count and the first failure", sum.CardsError)
	}
	if !strings.Contains(sum.Rendered, "## KANBAN CARDS: some could not be read") {
		t.Errorf("rendered part does not say the cards are missing:\n%s", sum.Rendered)
	}
}

// Sessions with no card are not failures.
func TestAssembleSaysNothingWhenNoSessionHasACard(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	local := []bridgeclient.Session{{SessionID: "br_one", DisplayName: "one", Purpose: "chat", State: "idle", UpdatedAt: now.Add(-time.Hour).Format(time.RFC3339)}}
	sum := Assemble(context.Background(), local, Peers{}, &recordingCardFetcher{}, nil, nil, now, Options{})
	if sum.CardsError != "" || strings.Contains(sum.Rendered, "KANBAN CARDS") {
		t.Errorf("CardsError = %q with no failure", sum.CardsError)
	}
}
