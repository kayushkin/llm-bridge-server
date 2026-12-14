package slatiming

import (
	"encoding/json"
	"sort"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
)

// Input is everything a ticket's standing on one board depends on.
type Input struct {
	// Definition is the revision that governs the ticket, and Calendar its
	// calendar, compiled.
	Definition model.SLAPolicyDefinition
	Calendar   *Calendar
	// BoardID is the board the ticket is judged on. Only that board's events
	// say what lifecycle state the ticket is in.
	BoardID string
	// Events are the card's events on that board's timeline: the board's own
	// and the card-wide ones.
	Events []model.CardEvent
	// StartedAt is when the requester's wait began. StartEventID is the event
	// it was read from, when it was read from one: that event is the request
	// itself and is never read as later mail.
	StartedAt    time.Time
	StartEventID string
	// RequesterPrincipalID is who asked. An event of theirs is never our
	// response.
	RequesterPrincipalID string
	// PriorityValue is the card's priority, nil when it has none or cannot
	// be read; NoPriorityReason then says which.
	PriorityValue    *int
	NoPriorityReason model.SLANoTargetReason
	// Now is the instant every clock is read at. Events after it are not
	// read.
	Now time.Time
}

// Result is how the ticket stands.
type Result struct {
	FirstResponse           model.SLAMilestone
	Resolution              model.SLAMilestone
	EarlierResolutionCycles []model.SLAMilestone
	ReopenCount             int
	EvidenceGaps            []model.SLAEvidenceGap
}

// targetClock counts working time against one target. It runs and stops, and
// remembers the deadline that stood the last time it started running.
type targetClock struct {
	calendar *Calendar
	// targetSeconds is nil when nothing is promised: the clock still counts.
	targetSeconds *int64
	// countedSeconds is the working time of the stretches already ended.
	countedSeconds float64
	// runningSince is the start of the stretch still open; nil while stopped.
	runningSince *time.Time
	// deadline is when the target runs out if the clock keeps running, or
	// when it did run out. Nil when nothing is promised, when the clock has
	// never run, or when the calendar never counts that much.
	deadline *time.Time
	// ranOut is set once a stretch has ended, or been read, after the
	// deadline. It never clears: time already spent is not given back.
	ranOut bool
}

func (c *targetClock) run(at time.Time) {
	if c.runningSince != nil {
		return
	}
	c.runningSince = &at
	if c.targetSeconds == nil || c.ranOut {
		return
	}
	remaining := float64(*c.targetSeconds) - c.countedSeconds
	if remaining < 0 {
		remaining = 0
	}
	c.deadline = nil
	if deadline, found := c.calendar.AddWorkingSeconds(at, remaining); found {
		c.deadline = &deadline
	}
}

func (c *targetClock) stop(at time.Time) {
	if c.runningSince == nil {
		return
	}
	c.countedSeconds += c.calendar.WorkingSecondsBetween(*c.runningSince, at)
	if c.deadline != nil && at.After(*c.deadline) {
		c.ranOut = true
	}
	c.runningSince = nil
}

// countedAt is the working time counted up to at.
func (c *targetClock) countedAt(at time.Time) float64 {
	if c.runningSince == nil {
		return c.countedSeconds
	}
	return c.countedSeconds + c.calendar.WorkingSecondsBetween(*c.runningSince, at)
}

// ranOutBy reports whether the target has run out by at.
func (c *targetClock) ranOutBy(at time.Time) bool {
	return c.ranOut || (c.runningSince != nil && c.deadline != nil && at.After(*c.deadline))
}

// cycle is one run of a milestone's clock, from its start to its being
// reached.
type cycle struct {
	kind      model.SLAMilestoneKind
	number    int
	startedAt time.Time
	clock     targetClock
	// reachedAt and reachedByEventID are set while the milestone stands
	// reached.
	reachedAt        *time.Time
	reachedByEventID string
	pausedSince      *time.Time
	pauseReasons     []model.SLAPauseReason
}

// milestone reads the cycle as it stands at now.
func (c *cycle) milestone(now time.Time, noTargetReason model.SLANoTargetReason) model.SLAMilestone {
	milestone := model.SLAMilestone{
		Kind: c.kind, Cycle: c.number, StartedAt: c.startedAt,
		ReachedAt: c.reachedAt, ReachedByEventID: c.reachedByEventID,
	}
	if c.reachedAt != nil {
		milestone.CountedSeconds = c.clock.countedSeconds
	} else {
		milestone.CountedSeconds = c.clock.countedAt(now)
	}
	if c.clock.targetSeconds == nil {
		milestone.State, milestone.NoTargetReason = model.SLAMilestoneNoTarget, noTargetReason
		return milestone
	}
	target := *c.clock.targetSeconds
	remaining := float64(target) - milestone.CountedSeconds
	milestone.TargetSeconds, milestone.RemainingSeconds = &target, &remaining
	milestone.DueAt = c.clock.deadline
	ranOut := c.clock.ranOutBy(now)
	switch {
	case c.reachedAt != nil && ranOut:
		milestone.State = model.SLAMilestoneMissed
	case c.reachedAt != nil:
		milestone.State = model.SLAMilestoneMet
	case ranOut:
		milestone.State = model.SLAMilestoneOverdue
	case c.pausedSince != nil:
		milestone.State = model.SLAMilestonePaused
		milestone.PausedSince, milestone.PauseReasons = c.pausedSince, c.pauseReasons
		// A stopped clock has no deadline until it runs again.
		milestone.DueAt = nil
	default:
		milestone.State = model.SLAMilestoneRunning
	}
	return milestone
}

// targetsOf reads what the definition promises a card of this priority, and
// for each milestone it promises nothing, why.
func targetsOf(in Input) (firstResponse *int64, firstResponseReason model.SLANoTargetReason, resolution *int64, resolutionReason model.SLANoTargetReason) {
	if in.PriorityValue == nil {
		reason := in.NoPriorityReason
		if reason == "" {
			reason = model.SLANoTargetCardUnranked
		}
		return nil, reason, nil, reason
	}
	target := in.Definition.TargetFor(*in.PriorityValue)
	if target == nil {
		return nil, model.SLANoTargetPriorityNotInPolicy, nil, model.SLANoTargetPriorityNotInPolicy
	}
	if firstResponse = target.FirstResponseSeconds; firstResponse == nil {
		firstResponseReason = model.SLANoTargetMilestoneNotPromised
	}
	if resolution = target.ResolutionSeconds; resolution == nil {
		resolutionReason = model.SLANoTargetMilestoneNotPromised
	}
	return firstResponse, firstResponseReason, resolution, resolutionReason
}

// answersTheRequester reports whether an event is one the definition counts
// as a response. An event of the requester's own is never one.
func answersTheRequester(event model.CardEvent, in Input) bool {
	if in.RequesterPrincipalID != "" && event.Actor == in.RequesterPrincipalID {
		return false
	}
	for _, evidence := range in.Definition.FirstResponseEvidence {
		if event.Kind != evidence.EventKind {
			continue
		}
		if evidence.NoteVisibility == "" {
			return true
		}
		// A note written before notes had a visibility is internal, as the
		// note itself reads.
		visibility := model.DefaultNoteVisibility
		var detail model.NoteAddedEventDetail
		if len(event.Detail) > 0 && json.Unmarshal(event.Detail, &detail) == nil && detail.Visibility != "" {
			visibility = detail.Visibility
		}
		if visibility == evidence.NoteVisibility {
			return true
		}
	}
	return false
}

// resolutionWalk is what the events have said so far about where the ticket
// stands.
type resolutionWalk struct {
	rules model.SLARules
	// lifecycle is the last state an event of this board gave; empty until
	// one does.
	lifecycle model.TicketLifecycleState
	// held is whether a person has the card on hold.
	held bool
	// mailEndedWait and mailReopened are mail having arrived since the
	// card was last put in a column. The next move clears both.
	mailEndedWait bool
	mailReopened  bool
}

func (w *resolutionWalk) resolved() bool {
	return w.lifecycle == model.TicketLifecycleClosed || (w.lifecycle == model.TicketLifecycleResolved && !w.mailReopened)
}

func (w *resolutionWalk) pauseReasons() []model.SLAPauseReason {
	var reasons []model.SLAPauseReason
	if w.lifecycle == model.TicketLifecycleWaitingOnRequester && *w.rules.PauseResolutionWhileWaitingOnRequester && !w.mailEndedWait {
		reasons = append(reasons, model.SLAPausedWaitingOnRequester)
	}
	if w.held && *w.rules.PauseResolutionWhileCardHeld {
		reasons = append(reasons, model.SLAPausedCardHeld)
	}
	return reasons
}

// Compute reads the events once, in the order they happened, and answers
// both milestones.
//
// The order is by when each thing happened, then by when it was recorded,
// then by id, so an event that reached the log late is read where it belongs
// and two readings of the same log agree. Nothing an event does to the walk
// depends on how many times it is said: the same lifecycle state stated twice
// running is one state, and two arrivals of mail end a wait once.
func Compute(in Input) Result {
	// An event another one replaced is not read: its replacement is.
	supersededBy := model.SupersededByEventID(in.Events)
	events := make([]model.CardEvent, 0, len(in.Events))
	for _, event := range in.Events {
		if _, replaced := supersededBy[event.ID]; !replaced && !event.OccurredAt.After(in.Now) {
			events = append(events, event)
		}
	}
	sort.SliceStable(events, func(i, j int) bool {
		if !events[i].OccurredAt.Equal(events[j].OccurredAt) {
			return events[i].OccurredAt.Before(events[j].OccurredAt)
		}
		if !events[i].RecordedAt.Equal(events[j].RecordedAt) {
			return events[i].RecordedAt.Before(events[j].RecordedAt)
		}
		return events[i].ID < events[j].ID
	})
	firstResponseTarget, firstResponseReason, resolutionTarget, resolutionReason := targetsOf(in)
	result := Result{}

	// The first response: one clock from the start, which never pauses, to
	// the first event that answers the requester.
	firstResponse := cycle{kind: model.SLAMilestoneFirstResponse, number: 1, startedAt: in.StartedAt,
		clock: targetClock{calendar: in.Calendar, targetSeconds: firstResponseTarget}}
	firstResponse.clock.run(in.StartedAt)
	for _, event := range events {
		if event.OccurredAt.Before(in.StartedAt) || event.ID == in.StartEventID || !answersTheRequester(event, in) {
			continue
		}
		at := event.OccurredAt
		firstResponse.clock.stop(at)
		firstResponse.reachedAt, firstResponse.reachedByEventID = &at, event.ID
		break
	}
	result.FirstResponse = firstResponse.milestone(in.Now, firstResponseReason)

	// The resolution: the clock runs while the ticket is neither resolved
	// nor paused by a rule.
	walk := resolutionWalk{rules: in.Definition.Rules}
	lifecycleStated := false
	newCycle := func(number int, at time.Time) *cycle {
		return &cycle{kind: model.SLAMilestoneResolution, number: number, startedAt: at,
			clock: targetClock{calendar: in.Calendar, targetSeconds: resolutionTarget}}
	}
	current := newCycle(1, in.StartedAt)
	// enter puts the current cycle in the state the walk now says, at at.
	enter := func(at time.Time, byEventID string) {
		switch reasons := walk.pauseReasons(); {
		case walk.resolved():
			current.clock.stop(at)
			current.reachedAt, current.reachedByEventID = &at, byEventID
			current.pausedSince, current.pauseReasons = nil, nil
		case len(reasons) > 0:
			current.clock.stop(at)
			if current.pausedSince == nil {
				current.pausedSince = &at
			}
			current.pauseReasons = reasons
		default:
			current.pausedSince, current.pauseReasons = nil, nil
			current.clock.run(at)
		}
	}
	sources := model.ResolutionSources(events)
	var pendingMove string
	started := false
	for _, event := range events {
		if move, ok := sources[event.ID]; ok && move.BoardID == in.BoardID {
			pendingMove = move.ID
			event.BoardID, event.ToColumnID, event.LifecycleState = move.BoardID, move.ToColumnID, move.LifecycleState
		} else if pendingMove != "" && event.BoardID == in.BoardID {
			// Importing the card after the answer is not a reopening.
			if event.ID == pendingMove {
				pendingMove = ""
				continue
			}
			if event.Kind == model.EventCardCreated || event.Kind == model.EventCardAttached {
				continue
			}
		}
		if !started && event.OccurredAt.After(in.StartedAt) {
			// Everything at or before the start only said where the ticket
			// stood when its wait began.
			enter(in.StartedAt, "")
			started = true
		}
		wasResolved := walk.resolved()
		switch {
		case event.BoardID == in.BoardID && event.ToColumnID != "" && event.LifecycleState != "":
			// A move says where the ticket stands from then on, so mail that
			// came before it no longer says otherwise: a ticket mail had
			// reopened and a person then puts in a resolved column again is
			// resolved again.
			lifecycleStated = true
			walk.lifecycle, walk.mailEndedWait, walk.mailReopened = event.LifecycleState, false, false
		case event.BoardID == in.BoardID && event.ToColumnID != "":
			if started {
				result.EvidenceGaps = append(result.EvidenceGaps, model.SLAEvidenceGap{Kind: model.SLAGapColumnNotClassified, EventID: event.ID})
			}
		case event.Kind == model.EventCardHeld:
			walk.held = true
		case event.Kind == model.EventCardUnheld:
			walk.held = false
		case event.Kind == model.EventEmailReceived && event.ClockState == model.ClockRunning && started && event.ID != in.StartEventID:
			if walk.lifecycle == model.TicketLifecycleWaitingOnRequester && *walk.rules.ArrivingMailEndsRequesterWait {
				walk.mailEndedWait = true
			}
			if walk.lifecycle == model.TicketLifecycleResolved && *walk.rules.ArrivingMailReopensResolved {
				walk.mailReopened = true
			}
		}
		if !started {
			continue
		}
		at := event.OccurredAt
		switch {
		case wasResolved && walk.resolved():
			// Still resolved: nothing moves.
		case wasResolved:
			result.ReopenCount++
			if walk.rules.Reopen == model.SLAReopenRestart {
				result.EarlierResolutionCycles = append(result.EarlierResolutionCycles, current.milestone(in.Now, resolutionReason))
				current = newCycle(current.number+1, at)
			} else {
				current.reachedAt, current.reachedByEventID = nil, ""
			}
			enter(at, event.ID)
		default:
			enter(at, event.ID)
		}
	}
	if !started {
		enter(in.StartedAt, "")
	}
	result.Resolution = current.milestone(in.Now, resolutionReason)
	if !lifecycleStated {
		result.EvidenceGaps = append(result.EvidenceGaps, model.SLAEvidenceGap{Kind: model.SLAGapLifecycleNeverStated})
	}
	return result
}
