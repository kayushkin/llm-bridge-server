package slatiming

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/timeaccounting"
)

const (
	testBoard     = "board-one"
	testRequester = "principal_000060"
	testAgent     = "principal_000051"
	testZone      = "America/Chicago"
)

func yes() *bool { value := true; return &value }
func no() *bool  { value := false; return &value }

func seconds(duration time.Duration) *int64 {
	value := int64(duration.Seconds())
	return &value
}

// testDefinition promises priority 1 a first response in one working hour
// and a resolution in eight, and priority 2 a resolution in sixteen and no
// first response. Every pause rule is on and a reopened ticket resumes.
func testDefinition(calendar model.SLACalendar) model.SLAPolicyDefinition {
	return model.SLAPolicyDefinition{
		Calendar: calendar,
		Targets: []model.SLAPriorityTarget{
			{PriorityValue: 1, FirstResponseSeconds: seconds(time.Hour), ResolutionSeconds: seconds(8 * time.Hour)},
			{PriorityValue: 2, ResolutionSeconds: seconds(16 * time.Hour)},
		},
		FirstResponseEvidence: []model.SLAResponseEvidence{
			{EventKind: model.EventNoteAdded, NoteVisibility: model.NoteVisibilityRequester},
			{EventKind: "email_sent"},
		},
		Rules: model.SLARules{
			PauseResolutionWhileWaitingOnRequester: yes(), PauseResolutionWhileCardHeld: yes(),
			ArrivingMailEndsRequesterWait: yes(), ArrivingMailReopensResolved: yes(),
			Reopen: model.SLAReopenResume,
		},
	}
}

// ticket builds the events of one ticket. Each event is a second apart in
// recording order, as a log would have them.
type ticket struct {
	t      *testing.T
	events []model.CardEvent
}

func (k *ticket) add(wallClock string, event model.CardEvent) string {
	event.ID = fmt.Sprintf("event-%03d", len(k.events)+1)
	event.OccurredAt = at(k.t, testZone, wallClock)
	event.RecordedAt = event.OccurredAt
	if event.ClockState == "" {
		event.ClockState = model.ClockRunning
	}
	k.events = append(k.events, event)
	return event.ID
}

// moved puts the card in a column whose lifecycle state is given; an empty
// state is a column nobody classified.
func (k *ticket) moved(wallClock string, lifecycle model.TicketLifecycleState) string {
	return k.add(wallClock, model.CardEvent{BoardID: testBoard, Kind: "column_changed", ToColumnID: "column-" + string(lifecycle), LifecycleState: lifecycle, Actor: testAgent})
}

func (k *ticket) created(wallClock string, lifecycle model.TicketLifecycleState) string {
	return k.add(wallClock, model.CardEvent{BoardID: testBoard, Kind: model.EventCardAttached, ToColumnID: "column-" + string(lifecycle), LifecycleState: lifecycle})
}

func (k *ticket) note(wallClock, actor string, visibility model.NoteVisibility) string {
	detail, _ := json.Marshal(model.NoteAddedEventDetail{Visibility: visibility})
	return k.add(wallClock, model.CardEvent{BoardID: testBoard, Kind: model.EventNoteAdded, Actor: actor, Detail: detail})
}

func (k *ticket) mail(wallClock string) string {
	return k.add(wallClock, model.CardEvent{Kind: model.EventEmailReceived, Actor: testRequester})
}

func (k *ticket) held(wallClock string) string {
	return k.add(wallClock, model.CardEvent{Kind: model.EventCardHeld, ClockState: model.ClockPaused, Actor: testAgent})
}

func (k *ticket) unheld(wallClock string) string {
	return k.add(wallClock, model.CardEvent{Kind: model.EventCardUnheld, Actor: testAgent})
}

// standing reads the ticket at now, as a priority 1 ticket on the weekday
// nine-to-five calendar unless change says otherwise.
func (k *ticket) standing(startedAt, now string, change func(*Input)) Result {
	k.t.Helper()
	definition := testDefinition(weekdaysNineToFive(testZone))
	priority := 1
	in := Input{
		Definition: definition, BoardID: testBoard, Events: k.events,
		StartedAt: at(k.t, testZone, startedAt), RequesterPrincipalID: testRequester,
		PriorityValue: &priority, Now: at(k.t, testZone, now),
	}
	if change != nil {
		change(&in)
	}
	if err := in.Definition.Validate(); err != nil {
		k.t.Fatalf("the test's definition is not valid: %v", err)
	}
	in.Calendar = compiled(k.t, in.Definition.Calendar)
	return Compute(in)
}

func wantMilestone(t *testing.T, what string, got model.SLAMilestone, state model.SLAMilestoneState, counted time.Duration, dueAt string) {
	t.Helper()
	if got.State != state {
		t.Errorf("%s: state %s, want %s", what, got.State, state)
	}
	if got.CountedSeconds != counted.Seconds() {
		t.Errorf("%s: counted %v, want %v", what, time.Duration(got.CountedSeconds*float64(time.Second)), counted)
	}
	switch {
	case dueAt == "" && got.DueAt != nil:
		t.Errorf("%s: due at %s, want no deadline", what, got.DueAt.In(at(t, testZone, "2026-06-01 00:00").Location()))
	case dueAt != "" && got.DueAt == nil:
		t.Errorf("%s: no deadline, want %s", what, dueAt)
	case dueAt != "" && !got.DueAt.Equal(at(t, testZone, dueAt)):
		t.Errorf("%s: due at %s, want %s", what, got.DueAt.In(at(t, testZone, dueAt).Location()), dueAt)
	}
}

// 2026-06-01 is a Monday; the calendar works 09:00 to 17:00 on weekdays.

func TestFirstResponseIsTheFirstEventThePolicyCountsThatIsNotTheRequesters(t *testing.T) {
	k := &ticket{t: t}
	k.created("2026-06-01 10:00", model.TicketLifecycleNew)
	k.note("2026-06-01 10:05", testAgent, model.NoteVisibilityInternal)      // not for the requester
	k.note("2026-06-01 10:10", testRequester, model.NoteVisibilityRequester) // the requester's own
	k.add("2026-06-01 10:15", model.CardEvent{BoardID: testBoard, Kind: "agent_dispatched", Actor: testAgent})
	answer := k.note("2026-06-01 10:40", testAgent, model.NoteVisibilityRequester)
	k.note("2026-06-01 10:50", testAgent, model.NoteVisibilityRequester)

	before := k.standing("2026-06-01 10:00", "2026-06-01 10:30", nil)
	wantMilestone(t, "before any answer", before.FirstResponse, model.SLAMilestoneRunning, 30*time.Minute, "2026-06-01 11:00")
	if before.FirstResponse.ReachedAt != nil || *before.FirstResponse.RemainingSeconds != 1800 {
		t.Errorf("before any answer: reached %v, remaining %v", before.FirstResponse.ReachedAt, *before.FirstResponse.RemainingSeconds)
	}

	after := k.standing("2026-06-01 10:00", "2026-06-01 16:00", nil)
	wantMilestone(t, "answered in time", after.FirstResponse, model.SLAMilestoneMet, 40*time.Minute, "2026-06-01 11:00")
	if after.FirstResponse.ReachedByEventID != answer || !after.FirstResponse.ReachedAt.Equal(at(t, testZone, "2026-06-01 10:40")) {
		t.Errorf("answered in time: reached by %s at %v, want %s", after.FirstResponse.ReachedByEventID, after.FirstResponse.ReachedAt, answer)
	}

	// An event kind the policy names with no visibility counts whoever it
	// is for.
	sent := &ticket{t: t}
	sent.created("2026-06-01 10:00", model.TicketLifecycleNew)
	sent.add("2026-06-01 12:00", model.CardEvent{Kind: "email_sent", Actor: testAgent})
	late := sent.standing("2026-06-01 10:00", "2026-06-01 16:00", nil)
	wantMilestone(t, "answered late", late.FirstResponse, model.SLAMilestoneMissed, 2*time.Hour, "2026-06-01 11:00")
	if *late.FirstResponse.RemainingSeconds != -3600 {
		t.Errorf("answered late: remaining %v, want an hour over", *late.FirstResponse.RemainingSeconds)
	}

	// Nobody answers.
	silent := &ticket{t: t}
	silent.created("2026-06-01 16:30", model.TicketLifecycleNew)
	wantMilestone(t, "unanswered overnight, still inside the target", silent.standing("2026-06-01 16:30", "2026-06-02 08:00", nil).FirstResponse,
		model.SLAMilestoneRunning, 30*time.Minute, "2026-06-02 09:30")
	wantMilestone(t, "unanswered past the deadline", silent.standing("2026-06-01 16:30", "2026-06-02 11:30", nil).FirstResponse,
		model.SLAMilestoneOverdue, 3*time.Hour, "2026-06-02 09:30")

	// A note with no stated visibility is internal.
	bare := &ticket{t: t}
	bare.created("2026-06-01 10:00", model.TicketLifecycleNew)
	bare.add("2026-06-01 10:20", model.CardEvent{BoardID: testBoard, Kind: model.EventNoteAdded, Actor: testAgent})
	if reached := bare.standing("2026-06-01 10:00", "2026-06-01 10:30", nil).FirstResponse.ReachedAt; reached != nil {
		t.Errorf("a note with no visibility was read as written for the requester")
	}
}

func TestTheFirstResponseClockNeverPauses(t *testing.T) {
	k := &ticket{t: t}
	k.created("2026-06-01 10:00", model.TicketLifecycleNew)
	k.held("2026-06-01 10:10")
	k.moved("2026-06-01 10:20", model.TicketLifecycleWaitingOnRequester)
	result := k.standing("2026-06-01 10:00", "2026-06-01 12:00", nil)
	wantMilestone(t, "first response while held and waiting", result.FirstResponse, model.SLAMilestoneOverdue, 2*time.Hour, "2026-06-01 11:00")
	wantMilestone(t, "resolution while held and waiting", result.Resolution, model.SLAMilestonePaused, 10*time.Minute, "")
}

func TestATicketWithNoTargetHasNoDeadline(t *testing.T) {
	k := &ticket{t: t}
	k.created("2026-06-01 10:00", model.TicketLifecycleNew)
	k.note("2026-06-01 10:30", testAgent, model.NoteVisibilityRequester)
	k.moved("2026-06-01 12:00", model.TicketLifecycleResolved)

	for name, test := range map[string]struct {
		change                    func(*Input)
		firstResponse, resolution model.SLANoTargetReason
	}{
		"a card nobody ranked": {func(in *Input) { in.PriorityValue = nil },
			model.SLANoTargetCardUnranked, model.SLANoTargetCardUnranked},
		"a card whose content cannot be read": {func(in *Input) { in.PriorityValue, in.NoPriorityReason = nil, model.SLANoTargetCardContentMissing },
			model.SLANoTargetCardContentMissing, model.SLANoTargetCardContentMissing},
		"a priority the policy does not list": {func(in *Input) { priority := 7; in.PriorityValue = &priority },
			model.SLANoTargetPriorityNotInPolicy, model.SLANoTargetPriorityNotInPolicy},
		"a priority promised only a resolution": {func(in *Input) { priority := 2; in.PriorityValue = &priority },
			model.SLANoTargetMilestoneNotPromised, ""},
	} {
		result := k.standing("2026-06-01 10:00", "2026-06-03 10:00", test.change)
		first := result.FirstResponse
		if first.State != model.SLAMilestoneNoTarget || first.NoTargetReason != test.firstResponse || first.DueAt != nil || first.TargetSeconds != nil || first.RemainingSeconds != nil {
			t.Errorf("%s: first response %+v", name, first)
		}
		// What happened is still reported, with no verdict on it.
		if first.ReachedAt == nil || first.CountedSeconds != 1800 {
			t.Errorf("%s: the first response's own facts are missing: %+v", name, first)
		}
		resolution := result.Resolution
		if test.resolution == "" {
			wantMilestone(t, name, resolution, model.SLAMilestoneMet, 2*time.Hour, "2026-06-03 10:00")
			continue
		}
		if resolution.State != model.SLAMilestoneNoTarget || resolution.NoTargetReason != test.resolution || resolution.DueAt != nil || resolution.TargetSeconds != nil {
			t.Errorf("%s: resolution %+v", name, resolution)
		}
		if resolution.ReachedAt == nil || resolution.CountedSeconds != 7200 {
			t.Errorf("%s: the resolution's own facts are missing: %+v", name, resolution)
		}
	}
}

func TestResolutionEvidencePredatesImport(t *testing.T) {
	k := &ticket{t: t}
	start := "2026-06-01 10:00"
	k.mail(start)
	source := k.add("2026-06-01 11:00", model.CardEvent{Kind: model.EventEmailSent})
	k.created("2026-06-03 10:00", model.TicketLifecycleNew)
	move := k.add("2026-06-03 11:00", model.CardEvent{Kind: model.EventCardMoved, BoardID: testBoard, ToColumnID: "done", LifecycleState: model.TicketLifecycleResolved})
	k.add("2026-06-03 11:01", model.CardEvent{Kind: model.EventNoteAdded})
	detail := fmt.Sprintf(`{"source_event_id":%q,"move_event_id":%q}`, source, move)
	k.add("2026-06-01 11:00", model.CardEvent{BoardID: testBoard, Kind: "resolution_evidence", ClockState: model.ClockStopped, Detail: json.RawMessage(detail)})
	k.events[5].RecordedAt = at(t, testZone, "2026-06-03 11:02")
	now := "2026-06-04 12:00"
	result := k.standing(start, now, nil)
	wantMilestone(t, "import", result.Resolution, model.SLAMilestoneMet, time.Hour, "2026-06-02 10:00")
	if result.Resolution.ReachedByEventID != source || result.ReopenCount != 0 {
		t.Errorf("unexpected resolution: %+v", result)
	}
	summary, timeline := timeaccounting.Compute(timeaccounting.Input{Now: at(t, testZone, now), Events: k.events})
	if summary.ClockState != model.ClockStopped || summary.ElapsedSeconds != 3600 || summary.BudgetClockSeconds != 3600 || len(timeline) != len(k.events) {
		t.Errorf("operational timing: %+v", summary)
	}
	k.mail("2026-06-04 11:00")
	reopened := k.standing(start, now, nil)
	if reopened.ReopenCount != 1 || reopened.Resolution.ReachedAt != nil {
		t.Errorf("new mail did not reopen the ticket: %+v", reopened)
	}
}

func TestResolutionRunsUntilTheTicketIsResolved(t *testing.T) {
	k := &ticket{t: t}
	k.created("2026-06-01 10:00", model.TicketLifecycleNew)
	k.moved("2026-06-01 11:00", model.TicketLifecycleOpen)
	wantMilestone(t, "open", k.standing("2026-06-01 10:00", "2026-06-01 15:00", nil).Resolution, model.SLAMilestoneRunning, 5*time.Hour, "2026-06-02 10:00")
	wantMilestone(t, "open past the deadline", k.standing("2026-06-01 10:00", "2026-06-02 12:00", nil).Resolution, model.SLAMilestoneOverdue, 10*time.Hour, "2026-06-02 10:00")

	resolvedBy := k.moved("2026-06-02 09:30", model.TicketLifecycleResolved)
	k.moved("2026-06-04 09:30", model.TicketLifecycleClosed)
	result := k.standing("2026-06-01 10:00", "2026-06-05 12:00", nil)
	wantMilestone(t, "resolved in time", result.Resolution, model.SLAMilestoneMet, 7*time.Hour+30*time.Minute, "2026-06-02 10:00")
	if result.Resolution.ReachedByEventID != resolvedBy || result.ReopenCount != 0 || len(result.EvidenceGaps) != 0 {
		t.Errorf("resolved in time: reached by %s, reopened %d, gaps %v", result.Resolution.ReachedByEventID, result.ReopenCount, result.EvidenceGaps)
	}

	late := &ticket{t: t}
	late.created("2026-06-01 10:00", model.TicketLifecycleOpen)
	late.moved("2026-06-02 14:00", model.TicketLifecycleClosed)
	wantMilestone(t, "closed late", late.standing("2026-06-01 10:00", "2026-06-05 12:00", nil).Resolution, model.SLAMilestoneMissed, 12*time.Hour, "2026-06-02 10:00")
}

func TestResolutionPausesWhileWaitingOnTheRequesterOnlyWhenTheRuleSaysSo(t *testing.T) {
	k := &ticket{t: t}
	k.created("2026-06-01 10:00", model.TicketLifecycleOpen)
	k.moved("2026-06-01 12:00", model.TicketLifecycleWaitingOnRequester)

	waiting := k.standing("2026-06-01 10:00", "2026-06-03 12:00", nil).Resolution
	wantMilestone(t, "waiting on the requester", waiting, model.SLAMilestonePaused, 2*time.Hour, "")
	if waiting.PausedSince == nil || !waiting.PausedSince.Equal(at(t, testZone, "2026-06-01 12:00")) || !reflect.DeepEqual(waiting.PauseReasons, []model.SLAPauseReason{model.SLAPausedWaitingOnRequester}) {
		t.Errorf("waiting on the requester: paused since %v for %v", waiting.PausedSince, waiting.PauseReasons)
	}
	if *waiting.RemainingSeconds != (6 * time.Hour).Seconds() {
		t.Errorf("waiting on the requester: remaining %v, want six hours", *waiting.RemainingSeconds)
	}

	notPaused := k.standing("2026-06-01 10:00", "2026-06-03 12:00", func(in *Input) {
		in.Definition.Rules.PauseResolutionWhileWaitingOnRequester, in.Definition.Rules.ArrivingMailEndsRequesterWait = no(), no()
	}).Resolution
	wantMilestone(t, "waiting, with the rule off", notPaused, model.SLAMilestoneOverdue, 18*time.Hour, "2026-06-02 10:00")

	// Moved back: the deadline is pushed out by the working time waited.
	k.moved("2026-06-02 15:00", model.TicketLifecycleOpen)
	wantMilestone(t, "back from waiting", k.standing("2026-06-01 10:00", "2026-06-02 16:00", nil).Resolution, model.SLAMilestoneRunning, 3*time.Hour, "2026-06-03 13:00")
}

func TestArrivingMailEndsARequesterWaitWhenTheRuleSaysSo(t *testing.T) {
	k := &ticket{t: t}
	k.created("2026-06-01 10:00", model.TicketLifecycleOpen)
	k.moved("2026-06-01 12:00", model.TicketLifecycleWaitingOnRequester)
	k.mail("2026-06-02 09:00")

	wantMilestone(t, "mail ended the wait", k.standing("2026-06-01 10:00", "2026-06-02 10:00", nil).Resolution, model.SLAMilestoneRunning, 3*time.Hour, "2026-06-02 15:00")
	wantMilestone(t, "mail with the rule off", k.standing("2026-06-01 10:00", "2026-06-02 10:00", func(in *Input) {
		in.Definition.Rules.ArrivingMailEndsRequesterWait = no()
	}).Resolution, model.SLAMilestonePaused, 2*time.Hour, "")

	// Mail that does not run the board's clock is not the requester writing
	// back: an automatic reply, a bounce.
	quiet := &ticket{t: t}
	quiet.created("2026-06-01 10:00", model.TicketLifecycleOpen)
	quiet.moved("2026-06-01 12:00", model.TicketLifecycleWaitingOnRequester)
	quiet.add("2026-06-02 09:00", model.CardEvent{Kind: model.EventEmailReceived, ClockState: model.ClockPaused})
	wantMilestone(t, "mail that leaves the clock paused", quiet.standing("2026-06-01 10:00", "2026-06-02 10:00", nil).Resolution, model.SLAMilestonePaused, 2*time.Hour, "")

	// Asked again after the mail: a new wait, which the earlier mail does
	// not end.
	k.moved("2026-06-02 10:00", model.TicketLifecycleOpen)
	k.moved("2026-06-02 11:00", model.TicketLifecycleWaitingOnRequester)
	wantMilestone(t, "a second wait", k.standing("2026-06-01 10:00", "2026-06-03 10:00", nil).Resolution, model.SLAMilestonePaused, 4*time.Hour, "")
}

func TestResolutionPausesWhileAPersonHoldsTheCardOnlyWhenTheRuleSaysSo(t *testing.T) {
	k := &ticket{t: t}
	k.created("2026-06-01 10:00", model.TicketLifecycleOpen)
	k.held("2026-06-01 11:00")

	held := k.standing("2026-06-01 10:00", "2026-06-03 12:00", nil).Resolution
	wantMilestone(t, "held", held, model.SLAMilestonePaused, time.Hour, "")
	if !reflect.DeepEqual(held.PauseReasons, []model.SLAPauseReason{model.SLAPausedCardHeld}) {
		t.Errorf("held: pause reasons %v", held.PauseReasons)
	}
	wantMilestone(t, "held, with the rule off", k.standing("2026-06-01 10:00", "2026-06-01 13:00", func(in *Input) {
		in.Definition.Rules.PauseResolutionWhileCardHeld = no()
	}).Resolution, model.SLAMilestoneRunning, 3*time.Hour, "2026-06-02 10:00")

	// Held and waiting at once: both reasons, one pause from the first.
	k.moved("2026-06-01 12:00", model.TicketLifecycleWaitingOnRequester)
	both := k.standing("2026-06-01 10:00", "2026-06-01 13:00", nil).Resolution
	if !both.PausedSince.Equal(at(t, testZone, "2026-06-01 11:00")) || len(both.PauseReasons) != 2 {
		t.Errorf("held and waiting: paused since %v for %v", both.PausedSince, both.PauseReasons)
	}
	// One of the two ending does not start the clock.
	k.unheld("2026-06-01 14:00")
	wantMilestone(t, "unheld but still waiting", k.standing("2026-06-01 10:00", "2026-06-01 15:00", nil).Resolution, model.SLAMilestonePaused, time.Hour, "")
	k.moved("2026-06-01 16:00", model.TicketLifecycleOpen)
	wantMilestone(t, "running again", k.standing("2026-06-01 10:00", "2026-06-01 16:30", nil).Resolution, model.SLAMilestoneRunning, 90*time.Minute, "2026-06-02 15:00")

	// A ticket resolved while held is resolved.
	done := &ticket{t: t}
	done.created("2026-06-01 10:00", model.TicketLifecycleOpen)
	done.held("2026-06-01 11:00")
	done.moved("2026-06-01 12:00", model.TicketLifecycleResolved)
	wantMilestone(t, "resolved while held", done.standing("2026-06-01 10:00", "2026-06-01 13:00", nil).Resolution, model.SLAMilestoneMet, time.Hour, "2026-06-02 10:00")
}

func TestAPauseDoesNotUndoADeadlineAlreadyPassed(t *testing.T) {
	k := &ticket{t: t}
	k.created("2026-06-01 10:00", model.TicketLifecycleOpen)
	k.moved("2026-06-02 12:00", model.TicketLifecycleWaitingOnRequester) // two hours after the deadline
	wantMilestone(t, "paused after the deadline", k.standing("2026-06-01 10:00", "2026-06-03 12:00", nil).Resolution, model.SLAMilestoneOverdue, 10*time.Hour, "2026-06-02 10:00")
	k.moved("2026-06-03 09:00", model.TicketLifecycleOpen)
	k.moved("2026-06-03 10:00", model.TicketLifecycleResolved)
	wantMilestone(t, "resolved after the deadline", k.standing("2026-06-01 10:00", "2026-06-03 12:00", nil).Resolution, model.SLAMilestoneMissed, 11*time.Hour, "2026-06-02 10:00")
}

func TestAReopenedTicketResumesItsClock(t *testing.T) {
	k := &ticket{t: t}
	k.created("2026-06-01 10:00", model.TicketLifecycleOpen)
	k.moved("2026-06-01 12:00", model.TicketLifecycleResolved)
	wantMilestone(t, "resolved", k.standing("2026-06-01 10:00", "2026-06-02 16:00", nil).Resolution, model.SLAMilestoneMet, 2*time.Hour, "2026-06-02 10:00")

	// Mail reopens it a working day later. The time it stood resolved does
	// not count, and the deadline moves out by that much.
	k.mail("2026-06-02 12:00")
	reopened := k.standing("2026-06-01 10:00", "2026-06-02 14:00", nil)
	wantMilestone(t, "reopened by mail", reopened.Resolution, model.SLAMilestoneRunning, 4*time.Hour, "2026-06-03 10:00")
	if reopened.ReopenCount != 1 || reopened.Resolution.ReachedAt != nil || reopened.Resolution.Cycle != 1 || len(reopened.EarlierResolutionCycles) != 0 {
		t.Errorf("reopened by mail: %+v", reopened)
	}
	wantMilestone(t, "mail, with the rule off", k.standing("2026-06-01 10:00", "2026-06-02 14:00", func(in *Input) {
		in.Definition.Rules.ArrivingMailReopensResolved = no()
	}).Resolution, model.SLAMilestoneMet, 2*time.Hour, "2026-06-02 10:00")

	// Resolved again, then reopened by being moved, then closed: judged
	// once, on all the time counted.
	k.moved("2026-06-02 15:00", model.TicketLifecycleResolved)
	k.moved("2026-06-03 09:00", model.TicketLifecycleOpen)
	k.moved("2026-06-03 13:00", model.TicketLifecycleClosed)
	final := k.standing("2026-06-01 10:00", "2026-06-05 14:00", nil)
	wantMilestone(t, "closed after two reopens", final.Resolution, model.SLAMilestoneMissed, 9*time.Hour, "2026-06-03 12:00")
	if final.ReopenCount != 2 {
		t.Errorf("closed after two reopens: reopen count %d", final.ReopenCount)
	}

	// Mail does not reopen a closed ticket.
	k.mail("2026-06-04 10:00")
	if after := k.standing("2026-06-01 10:00", "2026-06-05 14:00", nil); after.ReopenCount != 2 || after.Resolution.State != model.SLAMilestoneMissed {
		t.Errorf("mail on a closed ticket: %+v", after)
	}
	// Moving it does.
	k.moved("2026-06-04 11:00", model.TicketLifecycleOpen)
	if after := k.standing("2026-06-01 10:00", "2026-06-05 14:00", nil); after.ReopenCount != 3 || after.Resolution.State != model.SLAMilestoneOverdue {
		t.Errorf("a closed ticket moved back to open: %+v", after)
	}
}

func TestAReopenedTicketRestartsItsClockWhenThePolicySaysSo(t *testing.T) {
	restart := func(in *Input) { in.Definition.Rules.Reopen = model.SLAReopenRestart }
	k := &ticket{t: t}
	k.created("2026-06-01 10:00", model.TicketLifecycleOpen)
	firstResolution := k.moved("2026-06-01 12:00", model.TicketLifecycleResolved)
	reopening := k.mail("2026-06-02 12:00")

	result := k.standing("2026-06-01 10:00", "2026-06-02 14:00", restart)
	wantMilestone(t, "the second cycle", result.Resolution, model.SLAMilestoneRunning, 2*time.Hour, "2026-06-03 12:00")
	if result.Resolution.Cycle != 2 || !result.Resolution.StartedAt.Equal(at(t, testZone, "2026-06-02 12:00")) || result.ReopenCount != 1 {
		t.Errorf("the second cycle: %+v, reopened %d", result.Resolution, result.ReopenCount)
	}
	if len(result.EarlierResolutionCycles) != 1 {
		t.Fatalf("earlier cycles: %+v", result.EarlierResolutionCycles)
	}
	wantMilestone(t, "the first cycle", result.EarlierResolutionCycles[0], model.SLAMilestoneMet, 2*time.Hour, "2026-06-02 10:00")
	if earlier := result.EarlierResolutionCycles[0]; earlier.Cycle != 1 || earlier.ReachedByEventID != firstResolution {
		t.Errorf("the first cycle: %+v", earlier)
	}
	_ = reopening

	// A first cycle that was missed stays missed whatever the second does.
	late := &ticket{t: t}
	late.created("2026-06-01 10:00", model.TicketLifecycleOpen)
	late.moved("2026-06-02 12:00", model.TicketLifecycleResolved)
	late.moved("2026-06-03 09:00", model.TicketLifecycleOpen)
	late.moved("2026-06-03 10:00", model.TicketLifecycleResolved)
	both := late.standing("2026-06-01 10:00", "2026-06-05 14:00", restart)
	wantMilestone(t, "a missed first cycle", both.EarlierResolutionCycles[0], model.SLAMilestoneMissed, 10*time.Hour, "2026-06-02 10:00")
	wantMilestone(t, "a second cycle met", both.Resolution, model.SLAMilestoneMet, time.Hour, "2026-06-03 17:00")
}

func TestAnEventThatReachedTheLogLateIsReadWhereItHappened(t *testing.T) {
	k := &ticket{t: t}
	k.created("2026-06-01 10:00", model.TicketLifecycleOpen)
	k.moved("2026-06-01 15:00", model.TicketLifecycleResolved)
	inOrder := k.standing("2026-06-01 10:00", "2026-06-02 16:00", nil)

	// The requester was answered at 10:30, and the log learned it the next
	// day: the event is last in the log and dated where it happened.
	lateID := k.note("2026-06-01 10:30", testAgent, model.NoteVisibilityRequester)
	k.events[len(k.events)-1].RecordedAt = at(t, testZone, "2026-06-02 11:00")
	withLate := k.standing("2026-06-01 10:00", "2026-06-02 16:00", nil)
	wantMilestone(t, "a late first response", withLate.FirstResponse, model.SLAMilestoneMet, 30*time.Minute, "2026-06-01 11:00")
	if withLate.FirstResponse.ReachedByEventID != lateID {
		t.Errorf("a late first response: reached by %s", withLate.FirstResponse.ReachedByEventID)
	}
	if !reflect.DeepEqual(withLate.Resolution, inOrder.Resolution) {
		t.Errorf("a late note moved the resolution: %+v, was %+v", withLate.Resolution, inOrder.Resolution)
	}

	// A late wait: the card was waiting on the requester from 11:00 to
	// 13:00, recorded afterwards. The resolution is re-read with it.
	k.moved("2026-06-01 11:00", model.TicketLifecycleWaitingOnRequester)
	k.moved("2026-06-01 13:00", model.TicketLifecycleOpen)
	for index := len(k.events) - 2; index < len(k.events); index++ {
		k.events[index].RecordedAt = at(t, testZone, "2026-06-02 12:00")
	}
	wantMilestone(t, "a late wait", k.standing("2026-06-01 10:00", "2026-06-02 16:00", nil).Resolution, model.SLAMilestoneMet, 3*time.Hour, "2026-06-02 12:00")

	// The order the events are handed over in changes nothing.
	want := k.standing("2026-06-01 10:00", "2026-06-02 16:00", nil)
	reversed := &ticket{t: t}
	for index := len(k.events) - 1; index >= 0; index-- {
		reversed.events = append(reversed.events, k.events[index])
	}
	if got := reversed.standing("2026-06-01 10:00", "2026-06-02 16:00", nil); !reflect.DeepEqual(got, want) {
		t.Errorf("the same events in another order read differently:\n got %+v\nwant %+v", got, want)
	}
}

func TestAnEventSaidTwiceIsReadOnce(t *testing.T) {
	once := &ticket{t: t}
	once.created("2026-06-01 10:00", model.TicketLifecycleOpen)
	once.note("2026-06-01 10:30", testAgent, model.NoteVisibilityRequester)
	once.moved("2026-06-01 11:00", model.TicketLifecycleWaitingOnRequester)
	once.mail("2026-06-01 13:00")
	once.moved("2026-06-01 15:00", model.TicketLifecycleResolved)
	once.mail("2026-06-02 09:00")
	want := once.standing("2026-06-01 10:00", "2026-06-02 16:00", nil)

	// Every event delivered twice: the same things at the same times under
	// new ids, as a retried delivery or a second reader would write them.
	twice := &ticket{t: t}
	twice.created("2026-06-01 10:00", model.TicketLifecycleOpen)
	twice.created("2026-06-01 10:00", model.TicketLifecycleOpen)
	firstAnswer := twice.note("2026-06-01 10:30", testAgent, model.NoteVisibilityRequester)
	twice.note("2026-06-01 10:30", testAgent, model.NoteVisibilityRequester)
	firstWait := twice.moved("2026-06-01 11:00", model.TicketLifecycleWaitingOnRequester)
	twice.moved("2026-06-01 11:00", model.TicketLifecycleWaitingOnRequester)
	twice.mail("2026-06-01 13:00")
	twice.mail("2026-06-01 13:00")
	firstResolution := twice.moved("2026-06-01 15:00", model.TicketLifecycleResolved)
	twice.moved("2026-06-01 15:00", model.TicketLifecycleResolved)
	twice.mail("2026-06-02 09:00")
	twice.mail("2026-06-02 09:00")
	got := twice.standing("2026-06-01 10:00", "2026-06-02 16:00", nil)

	if got.FirstResponse.ReachedByEventID != firstAnswer {
		t.Errorf("the first response is credited to %s, want the first of the two, %s", got.FirstResponse.ReachedByEventID, firstAnswer)
	}
	_, _ = firstWait, firstResolution
	// Ids aside, the two readings agree.
	got.FirstResponse.ReachedByEventID, want.FirstResponse.ReachedByEventID = "", ""
	if !reflect.DeepEqual(got, want) {
		t.Errorf("events said twice read differently:\n got %+v\nwant %+v", got, want)
	}
	if got.ReopenCount != 1 || got.Resolution.CountedSeconds != (10*time.Hour).Seconds() {
		t.Errorf("events said twice: reopened %d, counted %v", got.ReopenCount, got.Resolution.CountedSeconds)
	}
}

func TestWhatTheLogDoesNotSayIsReportedAsAGap(t *testing.T) {
	// A board whose columns nobody classified: the clock runs and the gap
	// is named, and no resolution is invented.
	bare := &ticket{t: t}
	bare.created("2026-06-01 10:00", "")
	bare.moved("2026-06-01 12:00", "")
	result := bare.standing("2026-06-01 10:00", "2026-06-01 14:00", nil)
	wantMilestone(t, "no column classified", result.Resolution, model.SLAMilestoneRunning, 4*time.Hour, "2026-06-02 10:00")
	if len(result.EvidenceGaps) != 2 || result.EvidenceGaps[0].Kind != model.SLAGapColumnNotClassified || result.EvidenceGaps[0].EventID != "event-002" ||
		result.EvidenceGaps[1].Kind != model.SLAGapLifecycleNeverStated {
		t.Errorf("no column classified: gaps %+v", result.EvidenceGaps)
	}

	// A move into a column nobody classified leaves the ticket where the
	// last event that did say put it.
	k := &ticket{t: t}
	k.created("2026-06-01 10:00", model.TicketLifecycleOpen)
	k.moved("2026-06-01 11:00", model.TicketLifecycleWaitingOnRequester)
	unclassified := k.moved("2026-06-01 12:00", "")
	result = k.standing("2026-06-01 10:00", "2026-06-01 14:00", nil)
	wantMilestone(t, "moved somewhere unclassified", result.Resolution, model.SLAMilestonePaused, time.Hour, "")
	if len(result.EvidenceGaps) != 1 || result.EvidenceGaps[0] != (model.SLAEvidenceGap{Kind: model.SLAGapColumnNotClassified, EventID: unclassified}) {
		t.Errorf("moved somewhere unclassified: gaps %+v", result.EvidenceGaps)
	}

	// Another board's columns say nothing about this board's ticket.
	other := &ticket{t: t}
	other.created("2026-06-01 10:00", model.TicketLifecycleOpen)
	other.add("2026-06-01 11:00", model.CardEvent{BoardID: "board-two", Kind: "column_changed", ToColumnID: "column-done", LifecycleState: model.TicketLifecycleClosed})
	result = other.standing("2026-06-01 10:00", "2026-06-01 14:00", nil)
	wantMilestone(t, "closed on another board", result.Resolution, model.SLAMilestoneRunning, 4*time.Hour, "2026-06-02 10:00")
	if len(result.EvidenceGaps) != 0 {
		t.Errorf("closed on another board: gaps %+v", result.EvidenceGaps)
	}
}

func TestWhatHappenedBeforeTheStartOnlySaysWhereTheTicketStood(t *testing.T) {
	// The card was on the board, held and waiting, before it became a
	// ticket at 12:00.
	k := &ticket{t: t}
	k.created("2026-06-01 09:00", model.TicketLifecycleOpen)
	k.note("2026-06-01 09:30", testAgent, model.NoteVisibilityRequester)
	k.held("2026-06-01 10:00")
	result := k.standing("2026-06-01 12:00", "2026-06-01 14:00", nil)
	wantMilestone(t, "an answer from before the start", result.FirstResponse, model.SLAMilestoneOverdue, 2*time.Hour, "2026-06-01 13:00")
	wantMilestone(t, "held since before the start", result.Resolution, model.SLAMilestonePaused, 0, "")
	if !result.Resolution.PausedSince.Equal(at(t, testZone, "2026-06-01 12:00")) {
		t.Errorf("held since before the start: paused since %v, want the start", result.Resolution.PausedSince)
	}

	// The event the start was read from is the request, not an answer and
	// not later mail.
	mailed := &ticket{t: t}
	request := mailed.mail("2026-06-01 10:00")
	mailed.created("2026-06-01 10:00", model.TicketLifecycleResolved)
	result = mailed.standing("2026-06-01 10:00", "2026-06-01 14:00", func(in *Input) { in.StartEventID = request })
	if result.ReopenCount != 0 || result.Resolution.State != model.SLAMilestoneMet {
		t.Errorf("the request itself reopened the ticket: %+v", result)
	}
}

func TestEventsAfterTheInstantOfReadingAreNotRead(t *testing.T) {
	k := &ticket{t: t}
	k.created("2026-06-01 10:00", model.TicketLifecycleOpen)
	k.note("2026-06-01 10:30", testAgent, model.NoteVisibilityRequester)
	k.moved("2026-06-01 12:00", model.TicketLifecycleResolved)
	result := k.standing("2026-06-01 10:00", "2026-06-01 10:15", nil)
	wantMilestone(t, "first response read early", result.FirstResponse, model.SLAMilestoneRunning, 15*time.Minute, "2026-06-01 11:00")
	wantMilestone(t, "resolution read early", result.Resolution, model.SLAMilestoneRunning, 15*time.Minute, "2026-06-02 10:00")
}

func TestADeadlineCrossesADaylightSavingChangeByTheWallClock(t *testing.T) {
	// Opened on the Friday before clocks go forward, with six working hours
	// left: an hour that day, then five on the Monday, which ends at 14:00
	// by the wall clock of the new offset.
	k := &ticket{t: t}
	k.created("2026-03-06 14:00", model.TicketLifecycleOpen)
	spring := k.standing("2026-03-06 14:00", "2026-03-09 12:00", nil).Resolution
	wantMilestone(t, "over the spring change", spring, model.SLAMilestoneRunning, 6*time.Hour, "2026-03-09 14:00")
	if spring.DueAt.UTC().Hour() != 19 {
		t.Errorf("over the spring change: 14:00 in Chicago on 2026-03-09 is 19:00 UTC, the deadline is %s", spring.DueAt.UTC())
	}

	// A pause across the autumn change: the wait is not counted, however
	// many real hours it lasted.
	autumn := &ticket{t: t}
	autumn.created("2026-10-30 14:00", model.TicketLifecycleOpen)
	autumn.moved("2026-10-30 16:00", model.TicketLifecycleWaitingOnRequester)
	autumn.moved("2026-11-02 10:00", model.TicketLifecycleOpen)
	wantMilestone(t, "over the autumn change", autumn.standing("2026-10-30 14:00", "2026-11-02 11:00", nil).Resolution, model.SLAMilestoneRunning, 3*time.Hour, "2026-11-02 16:00")
}

func TestATargetTheCalendarNeverCountsRunsWithNoDeadline(t *testing.T) {
	k := &ticket{t: t}
	k.created("2026-06-01 10:00", model.TicketLifecycleOpen)
	result := k.standing("2026-06-01 10:00", "2026-06-08 10:00", func(in *Input) {
		in.Definition.Calendar = model.SLACalendar{TZID: testZone, Week: []model.SLAWorkingDay{day("MO", "09:00", "09:01")}}
		in.Definition.Targets[0].ResolutionSeconds = seconds(1000 * time.Hour)
	})
	wantMilestone(t, "a target past the search limit", result.Resolution, model.SLAMilestoneRunning, time.Minute, "")
}

func TestAnEventThatWasReplacedIsNotRead(t *testing.T) {
	k := &ticket{t: t}
	k.created("2026-06-01 10:00", model.TicketLifecycleOpen)
	wrong := k.note("2026-06-01 10:20", testAgent, model.NoteVisibilityRequester)
	// The note is replaced by an event that is not an answer.
	k.add("2026-06-01 10:25", model.CardEvent{BoardID: testBoard, Kind: "note_withdrawn", Actor: testAgent, SupersedesEventID: wrong})
	if reached := k.standing("2026-06-01 10:00", "2026-06-01 10:30", nil).FirstResponse.ReachedAt; reached != nil {
		t.Errorf("an event that was replaced still answered the requester")
	}
}
