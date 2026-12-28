package orchestratorstore

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
	"github.com/kayushkin/llm-bridge/msg"
)

func newTestStore(t *testing.T) (*Store, *sql.DB) {
	t.Helper()
	module, err := Module()
	if err != nil {
		t.Fatal(err)
	}
	db := postgrestest.NewDatabase(t, module).Open(module, postgresstorage.ScanTimestampsInUTC)
	return New(db), db
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func mustExec(t *testing.T, db *sql.DB, query string, arguments ...any) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), query, arguments...); err != nil {
		t.Fatal(err)
	}
}

func TestTheWeekStartsOnMondayInUTC(t *testing.T) {
	pacific := time.FixedZone("UTC-8", -8*60*60)
	// Sunday 20:00 at UTC-8 is Monday 04:00 UTC: the new week.
	sundayEvening := time.Date(2026, 12, 13, 20, 0, 0, 0, pacific)
	if got, want := WeekStartOf(sundayEvening), time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("WeekStartOf(%v) = %v, want %v", sundayEvening, got, want)
	}
	if got, want := WeekStartOf(time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)), time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("a Monday at midnight is its own week's start: got %v", got)
	}
}

func TestAModuleWithNoStateStartsWithAutonomousModeOffAndTheInitialLimit(t *testing.T) {
	store, _ := newTestStore(t)
	settings, err := store.Settings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if settings.Enabled || settings.WeekLimitUSD != InitialWeekLimitUSD {
		t.Fatalf("settings = %+v, want autonomous mode off and %v", settings, InitialWeekLimitUSD)
	}
	sweptAt, err := store.SweptAt(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(sweptAt) > time.Minute {
		t.Fatalf("the sweep clock starts now, not at %v", sweptAt)
	}
}

func TestUpdateSettingsChangesOnlyWhatItIsGivenAndRefusesANegativeLimit(t *testing.T) {
	ctx := context.Background()
	store, _ := newTestStore(t)
	enabled := true
	if _, err := store.UpdateSettings(ctx, &enabled, nil); err != nil {
		t.Fatal(err)
	}
	zero := 0.0
	settings, err := store.UpdateSettings(ctx, nil, &zero)
	if err != nil {
		t.Fatal(err)
	}
	if !settings.Enabled || settings.WeekLimitUSD != 0 {
		t.Fatalf("settings = %+v, want enabled with no limit", settings)
	}
	negative := -1.0
	if _, err := store.UpdateSettings(ctx, nil, &negative); err == nil {
		t.Fatal("a limit below zero was taken")
	}
}

func TestRolloverStartsTheHomeSessionShareFromItsLastReadingAndKeepsTheLimit(t *testing.T) {
	ctx := context.Background()
	store, db := newTestStore(t)
	if _, err := store.ReplaceHomeSession(ctx, "br_home", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordHomeSessionSpend(ctx, "br_home", 9.99, time.Now()); err != nil {
		t.Fatal(err)
	}
	// Pin the week to last week, as if the 9.99 had been read then.
	mustExec(t, db, `UPDATE state SET week_start = $1, spent_outside_home_session_usd = 3`, WeekStartOf(time.Now()).AddDate(0, 0, -7))
	if err := store.RecordHomeSessionSpend(ctx, "br_home", 12.49, time.Now()); err != nil {
		t.Fatal(err)
	}
	week, err := store.Week(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !week.Start.Equal(WeekStartOf(time.Now())) {
		t.Fatalf("the week did not roll over: %v", week.Start)
	}
	if want := 12.49 - 9.99; !near(week.SpentUSD, want) {
		t.Fatalf("spent = %v, want %v: only what the session spent since its last reading of last week", week.SpentUSD, want)
	}
	settings, err := store.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if settings.WeekLimitUSD != InitialWeekLimitUSD {
		t.Fatalf("limit = %v: a rollover must not touch it", settings.WeekLimitUSD)
	}
}

func TestReplacingTheHomeSessionKeepsWhatTheOldOneSpentThisWeek(t *testing.T) {
	ctx := context.Background()
	store, _ := newTestStore(t)
	if _, err := store.ReplaceHomeSession(ctx, "br_first", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordHomeSessionSpend(ctx, "br_first", 4, time.Now()); err != nil {
		t.Fatal(err)
	}
	second, err := store.ReplaceHomeSession(ctx, "br_second", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if second.ReplacedSessionID != "br_first" {
		t.Fatalf("replaced = %q, want br_first", second.ReplacedSessionID)
	}
	if err := store.RecordHomeSessionSpend(ctx, "br_second", 1.5, time.Now()); err != nil {
		t.Fatal(err)
	}
	week, err := store.Week(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !near(week.SpentUSD, 5.5) {
		t.Fatalf("spent = %v, want 5.5: the first session's 4 and the second's 1.5", week.SpentUSD)
	}
	if err := store.RecordHomeSessionSpend(ctx, "br_first", 9, time.Now()); err == nil {
		t.Fatal("a reading for the replaced session went into the new one's counter")
	}
}

func TestTheCeilingIsWhereTheWeeksLimitRunsOut(t *testing.T) {
	ctx := context.Background()
	store, db := newTestStore(t)
	if _, err := store.HomeSessionCeilingUSD(ctx); !errors.Is(err, ErrNoHomeSession) {
		t.Fatalf("a ceiling with no home session: err = %v", err)
	}
	limit := 50.0
	if _, err := store.UpdateSettings(ctx, nil, &limit); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReplaceHomeSession(ctx, "br_home", time.Now()); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `UPDATE state SET spent_outside_home_session_usd = 20`)
	mustExec(t, db, `UPDATE home_session SET spend_at_week_start_usd = 100, last_spend_usd = 110`)
	ceiling, err := store.HomeSessionCeilingUSD(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !near(ceiling, 130) {
		t.Fatalf("ceiling = %v, want 130: 100 at the week's start plus the 30 the limit leaves after 20 spent elsewhere", ceiling)
	}
	mustExec(t, db, `UPDATE state SET spent_outside_home_session_usd = 45`)
	mustExec(t, db, `UPDATE home_session SET last_spend_usd = 106`)
	if ceiling, _ = store.HomeSessionCeilingUSD(ctx); !near(ceiling, 106) {
		t.Fatalf("ceiling = %v, want 106, the last reading, which the server reads as reached", ceiling)
	}
	// A session from before the move into code, created this week, counts.
	mustExec(t, db, `INSERT INTO sweep_sessions_before_code (session_id, created_at, last_spend_usd) VALUES ('br_sweep', now(), 2)`)
	week, err := store.Week(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !near(week.SpentUSD, 45+6+2) {
		t.Fatalf("spent = %v, want 53 with the sweep session's 2", week.SpentUSD)
	}
	if _, err := store.ReplaceHomeSession(ctx, "br_fresh", time.Now()); err != nil {
		t.Fatal(err)
	}
	if ceiling, _ = store.HomeSessionCeilingUSD(ctx); ceiling != SmallestCeilingUSD {
		t.Fatalf("a fresh session in a spent week got %v, want SmallestCeilingUSD, since 0 means none", ceiling)
	}
	zero := 0.0
	if _, err := store.UpdateSettings(ctx, nil, &zero); err != nil {
		t.Fatal(err)
	}
	if ceiling, _ = store.HomeSessionCeilingUSD(ctx); ceiling != 0 {
		t.Fatalf("ceiling with no limit = %v, want 0, none", ceiling)
	}
}

func TestResetWeekCountsTheHomeSessionFromItsLastReading(t *testing.T) {
	ctx := context.Background()
	store, _ := newTestStore(t)
	if _, err := store.ReplaceHomeSession(ctx, "br_home", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordHomeSessionSpend(ctx, "br_home", 7, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ResetWeek(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordHomeSessionSpend(ctx, "br_home", 8, time.Now()); err != nil {
		t.Fatal(err)
	}
	week, err := store.Week(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !near(week.SpentUSD, 1) {
		t.Fatalf("spent after the reset = %v, want 1", week.SpentUSD)
	}
}

func TestASweepReplacesTheSessionStatesAndMovesTheClock(t *testing.T) {
	ctx := context.Background()
	store, _ := newTestStore(t)
	sweptAt := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	if err := store.RecordSweep(ctx, map[string]string{"br_a": "idle", "br_b": "running"}, sweptAt); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordSweep(ctx, map[string]string{"br_a": "completed"}, sweptAt.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	states, err := store.SessionStates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 1 || states["br_a"] != "completed" {
		t.Fatalf("states = %v, want only br_a completed", states)
	}
	got, err := store.SweptAt(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Equal(sweptAt.Add(time.Hour)) {
		t.Fatalf("swept at %v, want %v", got, sweptAt.Add(time.Hour))
	}
}

func finding(key, sessionID string) LeftoverFinding {
	return LeftoverFinding{Key: key, Kind: "branch_not_merged", RepoPath: "/repos/example", RepoStoreID: 7, Branch: "feature", Text: "feature is not merged", SessionID: sessionID}
}

func TestTheSameProblemFoundTwiceIsOneLeftover(t *testing.T) {
	ctx := context.Background()
	store, _ := newTestStore(t)
	now := time.Now()
	first, err := store.ApplyLeftoverFindings(ctx, []LeftoverFinding{finding("example/feature", "br_a")}, map[string]bool{"br_a": true}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Opened) != 1 || first.Opened[0].ID != "leftover_000001" {
		t.Fatalf("opened = %+v, want leftover_000001", first.Opened)
	}
	second, err := store.ApplyLeftoverFindings(ctx, []LeftoverFinding{finding("example/feature", "br_b")}, map[string]bool{"br_b": true}, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Opened) != 0 || len(second.Cleared) != 0 {
		t.Fatalf("second sweep = %+v, want nothing opened or cleared", second)
	}
	leftovers, err := store.Leftovers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(leftovers) != 1 || len(leftovers[0].LeftBySessionIDs) != 2 || leftovers[0].LeftBySessionIDs[1] != "br_b" {
		t.Fatalf("leftovers = %+v, want one left by br_a then br_b", leftovers)
	}
	toCheck, err := store.LeftoverSessionsToCheck(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(toCheck) != 2 {
		t.Fatalf("sessions to check = %v, want br_a and br_b", toCheck)
	}
}

func TestALeftoverClearsOnlyWhenItsSessionWasCheckedAndItIsGone(t *testing.T) {
	ctx := context.Background()
	store, _ := newTestStore(t)
	now := time.Now()
	if _, err := store.ApplyLeftoverFindings(ctx, []LeftoverFinding{finding("example/feature", "br_a")}, map[string]bool{"br_a": true}, now); err != nil {
		t.Fatal(err)
	}
	unread, err := store.ApplyLeftoverFindings(ctx, nil, map[string]bool{}, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(unread.Cleared) != 0 {
		t.Fatal("a leftover whose session was not read was cleared: not knowing is not clearing")
	}
	checked, err := store.ApplyLeftoverFindings(ctx, nil, map[string]bool{"br_a": true}, now.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(checked.Cleared) != 1 {
		t.Fatalf("cleared = %+v, want the leftover", checked.Cleared)
	}
	again, err := store.ApplyLeftoverFindings(ctx, []LeftoverFinding{finding("example/feature", "br_c")}, map[string]bool{"br_c": true}, now.Add(3*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Opened) != 1 || again.Opened[0].ID != "leftover_000002" {
		t.Fatalf("a problem back after clearing is a new leftover: %+v", again.Opened)
	}
}

func TestADismissedLeftoverNeedsAReasonAndIsDismissedOnce(t *testing.T) {
	ctx := context.Background()
	store, _ := newTestStore(t)
	now := time.Now()
	if _, err := store.ApplyLeftoverFindings(ctx, []LeftoverFinding{finding("example/feature", "br_a")}, map[string]bool{"br_a": true}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DismissLeftover(ctx, "leftover_000001", " ", now); err == nil {
		t.Fatal("a dismissal with no reason was taken")
	}
	dismissed, err := store.DismissLeftover(ctx, "leftover_000001", "kept on purpose", now)
	if err != nil {
		t.Fatal(err)
	}
	if dismissed.State != LeftoverDismissed || dismissed.DismissedBecause != "kept on purpose" {
		t.Fatalf("dismissed = %+v", dismissed)
	}
	if _, err := store.DismissLeftover(ctx, "leftover_000001", "again", now); !errors.Is(err, ErrLeftoverNotOpen) {
		t.Fatalf("a second dismissal: err = %v, want ErrLeftoverNotOpen", err)
	}
	if _, err := store.DismissLeftover(ctx, "leftover_000099", "no such", now); !errors.Is(err, ErrUnknownLeftover) {
		t.Fatalf("an unknown leftover: err = %v, want ErrUnknownLeftover", err)
	}
	if err := store.MarkLeftoversRaised(ctx, []string{"leftover_000001"}, now); err != nil {
		t.Fatal(err)
	}
	open, err := store.Leftovers(ctx, LeftoverOpen)
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 0 {
		t.Fatalf("open = %+v, want none", open)
	}
	if _, err := store.Leftovers(ctx, "opened"); err == nil {
		t.Fatal("a state that does not exist was taken")
	}
}

func TestReceiptsAreKeptAndTheNewestAnswered(t *testing.T) {
	ctx := context.Background()
	store, _ := newTestStore(t)
	for i := range RecentSweepReceiptsShown + 2 {
		if err := store.RecordSweepReceipt(ctx, SweepReceipt{At: time.Unix(int64(i), 0).UTC(), RecheckedSessions: i}); err != nil {
			t.Fatal(err)
		}
	}
	receipts, err := store.SweepReceipts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(receipts) != RecentSweepReceiptsShown || receipts[0].RecheckedSessions != 2 || receipts[len(receipts)-1].RecheckedSessions != RecentSweepReceiptsShown+1 {
		t.Fatalf("got %d receipts from %d to %d", len(receipts), receipts[0].RecheckedSessions, receipts[len(receipts)-1].RecheckedSessions)
	}
	if got := (SweepReceipt{FinishedSessionIDs: []string{"br_a"}}).Summary(); got != "checked 1 finished chat(s) and 0 session(s) behind open leftovers; nothing new left behind" {
		t.Fatalf("summary = %q", got)
	}
}

func TestRemarksOpenAndClose(t *testing.T) {
	ctx := context.Background()
	store, _ := newTestStore(t)
	now := time.Now()
	if _, err := store.AddRemark(ctx, "br_a", " ", now); err == nil {
		t.Fatal("a remark with no text was taken")
	}
	remark, err := store.AddRemark(ctx, "br_a", "duplicates br_b", now)
	if err != nil {
		t.Fatal(err)
	}
	if remark.ID != "remark_000001" || !remark.Open() {
		t.Fatalf("remark = %+v", remark)
	}
	if _, err := store.AddRemark(ctx, "br_c", "waiting on a reply", now); err != nil {
		t.Fatal(err)
	}
	closed, err := store.CloseRemark(ctx, remark.ID, "merged", now)
	if err != nil {
		t.Fatal(err)
	}
	if closed.Open() || closed.ClosedBecause != "merged" {
		t.Fatalf("closed = %+v", closed)
	}
	if _, err := store.CloseRemark(ctx, remark.ID, "again", now); !errors.Is(err, ErrRemarkClosed) {
		t.Fatalf("closing twice: err = %v", err)
	}
	if _, err := store.CloseRemark(ctx, "remark_000099", "", now); !errors.Is(err, ErrUnknownRemark) {
		t.Fatalf("closing an unknown remark: err = %v", err)
	}
	open, err := store.Remarks(ctx, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || open[0].SessionID != "br_c" {
		t.Fatalf("open = %+v, want only br_c's", open)
	}
	onA, err := store.Remarks(ctx, []string{"br_a"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(onA) != 1 || onA[0].ID != remark.ID {
		t.Fatalf("on br_a with closed ones = %+v", onA)
	}
}

func TestAContextPartIsRecordedOnlyWhenItChanged(t *testing.T) {
	ctx := context.Background()
	store, _ := newTestStore(t)
	now := time.Now()
	first, appended, err := store.RecordContextPart(ctx, "agents", "Agents", "one", 1, true, "turn", now)
	if err != nil || !appended {
		t.Fatalf("first record: appended %v, err %v", appended, err)
	}
	same, appended, err := store.RecordContextPart(ctx, "agents", "Agents", "one", 1, true, "turn", now.Add(time.Second))
	if err != nil || appended || same.ID != first.ID {
		t.Fatalf("unchanged record: appended %v, id %s, err %v", appended, same.ID, err)
	}
	second, appended, err := store.RecordContextPart(ctx, "agents", "Agents", "two", 1, true, "turn", now.Add(2*time.Second))
	if err != nil || !appended {
		t.Fatalf("changed record: appended %v, err %v", appended, err)
	}
	if _, _, err := store.RecordContextPart(ctx, "tasks", "Tasks", "todo", 1, true, "turn", now); err != nil {
		t.Fatal(err)
	}
	current, err := store.CurrentContextParts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(current) != 2 || current[0].Part != "agents" || current[0].VersionCount != 2 || current[0].Latest.Content != "two" {
		t.Fatalf("current = %+v", current)
	}
	history, err := store.ContextPartHistory(ctx, "agents", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 1 || history[0].ID != second.ID {
		t.Fatalf("history = %+v, want only the newest", history)
	}
	if _, err := store.ContextPartVersionByID(ctx, "agents", first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ContextPartVersionByID(ctx, "tasks", first.ID); !errors.Is(err, ErrUnknownContextPartVersion) {
		t.Fatalf("a version of another part: err = %v", err)
	}
}

func TestInputReadingsAndTheDeliveryCursorAreReadModifyWritten(t *testing.T) {
	ctx := context.Background()
	store, _ := newTestStore(t)
	at := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	for range 2 {
		if err := store.UpdateInputReading(ctx, "sweep", func(reading InputReading) InputReading {
			reading.ConsecutiveFailures++
			reading.LastAttemptAt = at
			return reading
		}); err != nil {
			t.Fatal(err)
		}
	}
	readings, err := store.InputReadings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := readings["sweep"]; got.ConsecutiveFailures != 2 || !got.LastAttemptAt.Equal(at) || !got.LastSuccessAt.IsZero() {
		t.Fatalf("sweep reading = %+v", got)
	}
	before, err := store.LastDelivered(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if before.SessionID != "" {
		t.Fatalf("delivered before any delivery = %+v", before)
	}
	if err := store.AdvanceDelivered(ctx, func(previous Delivered) (Delivered, error) {
		return Delivered{SessionID: "br_home", DeliveredAt: at, Parts: map[string]string{"agents": "a"}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	after, err := store.LastDelivered(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if after.SessionID != "br_home" || after.Parts["agents"] != "a" {
		t.Fatalf("delivered = %+v", after)
	}
}

// writeStateDirectory writes a made-up state directory in the standalone
// orchestratord's layout.
func writeStateDirectory(t *testing.T) string {
	t.Helper()
	directory := t.TempDir()
	files := map[string]string{
		"state.json": `{
  "session_state": {"br_a": "idle", "br_b": "completed"},
  "swept_at": "2026-12-09T10:00:00Z",
  "settings": {"enabled": true, "week_limit_usd": 150},
  "week": {"start": "2026-12-07T00:00:00Z", "spent_outside_home_session_usd": 1.5},
  "home_session": {"session_id": "br_home", "created_at": "2026-11-01T00:00:00Z", "replaced_session_id": "br_older", "spend_at_week_start_usd": 100, "last_spend_usd": 110, "last_spend_read_at": "2026-12-09T09:00:00Z"},
  "sweeps": [{"session_id": "br_sweep", "created_at": "2026-12-06T00:00:00Z", "last_spend_usd": 0.4, "last_spend_read_at": "2026-12-06T01:00:00Z", "report": "found nothing", "reported_at": "2026-12-06T00:30:00Z"}],
  "remarks": [
    {"id": "remark_000002", "session_id": "br_a", "text": "duplicates br_b", "created_at": "2026-12-08T00:00:00Z", "closed_at": "0001-01-01T00:00:00Z"},
    {"id": "remark_000004", "session_id": "br_b", "text": "done elsewhere", "created_at": "2026-12-08T01:00:00Z", "closed_at": "2026-12-08T02:00:00Z", "closed_because": "merged"}
  ],
  "next_remark_number": 5,
  "leftovers": [
    {"id": "leftover_000003", "key": "example/feature", "kind": "branch_not_merged", "repo_path": "/repos/example", "repo_store_id": 7, "branch": "feature", "text": "feature is not merged", "left_by_session_ids": ["br_a", "br_b"], "first_seen_at": "2026-12-08T00:00:00Z", "last_seen_at": "2026-12-09T00:00:00Z", "state": "open", "raised_at": "2026-12-08T00:01:00Z"},
    {"id": "leftover_000001", "key": "example/dirty", "kind": "dirty_worktree", "repo_path": "/repos/example", "repo_store_id": 7, "worktree": "/repos/example-wt", "text": "dirty", "left_by_session_ids": ["br_b"], "first_seen_at": "2026-12-01T00:00:00Z", "last_seen_at": "2026-12-02T00:00:00Z", "state": "cleared", "cleared_at": "2026-12-03T00:00:00Z"}
  ],
  "next_leftover_number": 3,
  "sweep_receipts": [{"at": "2026-12-09T10:00:00Z", "finished_session_ids": ["br_b"], "rechecked_sessions": 1, "skipped_unregistered_repos": 0, "opened_leftover_ids": ["leftover_000003"]}]
}`,
		"input-health.json":           `[{"name": "sweep", "last_attempt_at": "2026-12-09T10:00:00Z", "last_success_at": "2026-12-09T10:00:00Z", "consecutive_failures": 0, "last_result": "nothing new"}]`,
		"home-session-delivered.json": `{"session_id": "br_home", "delivered_at": "2026-12-09T10:05:00Z", "parts": {"agents": "a", "tasks": "t"}}`,
		"runs.jsonl":                  `{"id": "run-1", "at": "2026-10-01T00:00:00Z", "trigger": "user", "model": "m", "message": "hi", "reply": "hello", "injected_tokens": 1, "input_tokens": 2, "output_tokens": 3, "cache_read_tokens": 4, "cache_create_tokens": 5, "cost_usd": 0.25, "duration_ms": 6, "pinged": false}` + "\n",
		"convo.jsonl":                 `{"id": "c-1", "role": "user", "content": "hi", "tokens": 1, "at": "2026-10-01T00:00:00Z"}` + "\n",
		"context/agents.jsonl": `{"id": "1-1", "part": "agents", "title": "Agents", "timestamp": "2026-12-08T00:00:00Z", "content": "one", "tokens": 1, "ran_orchestrator": true, "note": "run"}` + "\n" +
			`{"id": "2-2", "part": "agents", "title": "Agents", "timestamp": "2026-12-09T00:00:00Z", "content": "two", "tokens": 1, "ran_orchestrator": false, "note": "turn"}` + "\n",
	}
	for name, content := range files {
		path := filepath.Join(directory, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return directory
}

func TestTheImportKeepsEveryIdAndNumbersOnFromTheHighestHandedOut(t *testing.T) {
	ctx := context.Background()
	store, db := newTestStore(t)
	counts, err := ImportStateDirectory(ctx, db, writeStateDirectory(t))
	if err != nil {
		t.Fatal(err)
	}
	if counts.HomeSessionID != "br_home" || counts.Remarks != 2 || counts.Leftovers != 2 || counts.ContextPartVersions["agents"] != 2 || counts.OneShotRuns != 1 || counts.OneShotConversation != 1 || !counts.Delivered {
		t.Fatalf("counts = %+v", counts)
	}
	home, ok, err := store.HomeSession(ctx)
	if err != nil || !ok || home.SessionID != "br_home" || home.ReplacedSessionID != "br_older" || home.LastSpendUSD != 110 {
		t.Fatalf("home session = %+v, %v, %v", home, ok, err)
	}
	settings, err := store.Settings(ctx)
	if err != nil || !settings.Enabled || settings.WeekLimitUSD != 150 {
		t.Fatalf("settings = %+v, %v", settings, err)
	}
	open, err := store.Leftovers(ctx, LeftoverOpen)
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || open[0].ID != "leftover_000003" || len(open[0].LeftBySessionIDs) != 2 || open[0].RaisedAt.IsZero() {
		t.Fatalf("open leftovers = %+v", open)
	}
	remarks, err := store.Remarks(ctx, nil, false)
	if err != nil || len(remarks) != 1 || remarks[0].ID != "remark_000002" {
		t.Fatalf("open remarks = %+v, %v", remarks, err)
	}
	next, err := store.AddRemark(ctx, "br_a", "new", time.Now())
	if err != nil || next.ID != "remark_000006" {
		t.Fatalf("the next remark is %q, want remark_000006 after next_remark_number 5: %v", next.ID, err)
	}
	opened, err := store.ApplyLeftoverFindings(ctx, []LeftoverFinding{finding("example/other", "br_c")}, map[string]bool{"br_c": true}, time.Now())
	if err != nil || len(opened.Opened) != 1 || opened.Opened[0].ID != "leftover_000004" {
		t.Fatalf("the next leftover is %+v, want leftover_000004: %v", opened.Opened, err)
	}
	history, err := store.ContextPartHistory(ctx, "agents", 0)
	if err != nil || len(history) != 2 || history[0].ID != "2-2" || !history[1].RanOrchestrator {
		t.Fatalf("agents history = %+v, %v", history, err)
	}
	runs, err := store.RecentOneShotRuns(ctx, 10)
	if err != nil || len(runs) != 1 || runs[0].ID != "run-1" {
		t.Fatalf("runs = %+v, %v", runs, err)
	}
	windows, err := store.OneShotCostWindows(ctx, time.Now(), WeekStartOf(time.Now()))
	if err != nil || windows["lifetime"].Runs != 1 || !near(windows["lifetime"].CostUSD, 0.25) || windows["last_24h"].Runs != 0 {
		t.Fatalf("windows = %+v, %v", windows, err)
	}
	if _, err := ImportStateDirectory(ctx, db, writeStateDirectory(t)); err == nil {
		t.Fatal("a second import into a module that holds rows was taken")
	}
}

func TestTheImportRefusesAFieldItDoesNotKnow(t *testing.T) {
	ctx := context.Background()
	_, db := newTestStore(t)
	directory := writeStateDirectory(t)
	if err := os.WriteFile(filepath.Join(directory, "input-health.json"), []byte(`[{"name": "sweep", "consecutive_failures": 0, "colour": "red"}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ImportStateDirectory(ctx, db, directory); err == nil {
		t.Fatal("an unknown field was dropped in silence")
	}
	var held int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM state`).Scan(&held); err != nil {
		t.Fatal(err)
	}
	if held != 0 {
		t.Fatal("a refused import left rows behind")
	}
}

// A machine that dips and is busy again within half an hour is in one spell;
// after that it is in a new one.
func TestABusyMachineKeepsOneSpellUntilItHasBeenCalmAWhile(t *testing.T) {
	ctx := context.Background()
	store, _ := newTestStore(t)
	const calmFor = 30 * time.Minute
	began := time.Date(2026, 12, 27, 18, 0, 0, 0, time.UTC)
	desk := func(because string) []BusyMachine {
		return []BusyMachine{{MachineID: "m_desk", MachineName: "desk", Busy: msg.MachineBusy{Resource: msg.MachineResourceCPU, Because: because}}}
	}
	look := func(busy []BusyMachine, at time.Time) []MachineBusySpell {
		t.Helper()
		spells, err := store.RecordBusyMachines(ctx, busy, calmFor, at)
		if err != nil {
			t.Fatal(err)
		}
		return spells
	}
	first := look(desk("91%"), began)
	if len(first) != 1 || first[0].ID != "machine_busy_spell_000001" || !first[0].RaisedAt.IsZero() {
		t.Fatalf("first look: %+v", first)
	}
	if err := store.NoteMachineBusySpellNotRaised(ctx, first[0].ID, "no session runs there"); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkMachineBusySpellRaised(ctx, first[0].ID, "message-1", began.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	look(nil, began.Add(10*time.Minute))
	again := look(desk("97%"), began.Add(25*time.Minute))
	if len(again) != 1 || again[0].ID != first[0].ID || again[0].Because != "97%" || !again[0].StartedAt.Equal(began) ||
		again[0].RaisedMessageID != "message-1" || again[0].NotRaisedBecause != "" {
		t.Fatalf("busy again within half an hour: %+v", again)
	}
	look(nil, began.Add(55*time.Minute))
	later := look(desk("88%"), began.Add(60*time.Minute))
	if len(later) != 1 || later[0].ID == first[0].ID || !later[0].RaisedAt.IsZero() {
		t.Fatalf("busy after a long calm: %+v", later)
	}
	spells, err := store.MachineBusySpells(ctx, 10)
	if err != nil || len(spells) != 2 || spells[0].ID != later[0].ID || !spells[1].EndedAt.Equal(began.Add(25*time.Minute)) || !spells[0].EndedAt.IsZero() {
		t.Fatalf("spells: %+v %v", spells, err)
	}
	if err := store.NoteMachineBusySpellNotRaised(ctx, "machine_busy_spell_000099", "x"); err == nil {
		t.Error("a spell that does not exist was updated")
	}
}
