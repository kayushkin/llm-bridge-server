package model

import (
	"fmt"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/boundedtext"
)

// Contractual SLA: a board's published promise to the people who write in,
// and how each ticket stands against it.
//
// This is a different thing from the board's operational timing (the budget
// clock, the priority ladder's budget_seconds and the board's business_hours,
// all in activity.go). Operational timing says how long work was ours to do,
// and pauses whenever anybody else has the ball. The SLA says what the
// requester was promised: it runs from when they wrote, on a published
// calendar, and pauses only for what its published rules name. The two are
// computed from the same event log and never from each other.
//
// Three kinds of record, none of them a copy of a card:
//
//   - a policy, one per board;
//   - its revisions, each an immutable definition: a calendar (zone, working
//     intervals, holidays), a target per priority, what counts as a first
//     response, and the pause and reopen rules;
//   - its publications: each time a revision was published or the policy
//     withdrawn. A ticket is governed by the publication in force when it
//     was opened on the board and keeps that revision for good, so a new
//     publication never moves a deadline that already exists.
//
// Nothing about a ticket's standing is stored. It is worked out at each read
// from the ticket, the card's events and the revision that governs it.

// ============================ The calendar ============================

// SLAEndOfDay is the one clock time an interval's end may name that a start
// may not: midnight at the end of the day.
const SLAEndOfDay = "24:00"

// SLAWorkingInterval is a stretch of one day's working time, by the wall
// clock of the calendar's zone: every instant whose local time on that date
// is at or after Start and before End. On the day clocks go forward an
// interval over the skipped hour is that much shorter, and on the day they go
// back one over the repeated hour is that much longer: the hours that
// actually existed are the hours counted.
type SLAWorkingInterval struct {
	// Start is HH:MM.
	Start string `json:"start"`
	// End is HH:MM after Start, or 24:00.
	End string `json:"end"`
}

// SLAWorkingDay is the working intervals of one day of the week. A day the
// calendar does not list has none.
type SLAWorkingDay struct {
	// Day is MO, TU, WE, TH, FR, SA or SU.
	Day       string               `json:"day"`
	Intervals []SLAWorkingInterval `json:"intervals"`
}

// SLAHoliday is a date, in the calendar's zone, on which no working time
// counts.
type SLAHoliday struct {
	// Date is YYYY-MM-DD.
	Date string `json:"date"`
	Name string `json:"name,omitempty"`
}

// SLACalendar is when SLA time counts.
type SLACalendar struct {
	// TZID is an IANA zone and is never defaulted: an offset is not a zone.
	TZID     string          `json:"tzid"`
	Week     []SLAWorkingDay `json:"week"`
	Holidays []SLAHoliday    `json:"holidays,omitempty"`
}

// MaximumSLAHolidayNameLength bounds a holiday's name.
const MaximumSLAHolidayNameLength = 200

// parseSLAClockTime reads HH:MM as minutes past midnight; 24:00 only where
// endOfDayAllowed.
func parseSLAClockTime(value string, endOfDayAllowed bool) (int, error) {
	if value == SLAEndOfDay {
		if endOfDayAllowed {
			return 24 * 60, nil
		}
		return 0, fmt.Errorf("%s is only an interval's end", SLAEndOfDay)
	}
	if len(value) != 5 {
		return 0, fmt.Errorf("time %q must be HH:MM", boundedtext.Value(value))
	}
	return ParseClockTime(value)
}

// SLAIntervalMinutes is an interval as minutes past midnight.
func (i SLAWorkingInterval) SLAIntervalMinutes() (start, end int, err error) {
	if start, err = parseSLAClockTime(i.Start, false); err != nil {
		return 0, 0, err
	}
	if end, err = parseSLAClockTime(i.End, true); err != nil {
		return 0, 0, err
	}
	if end <= start {
		return 0, 0, fmt.Errorf("an interval's end (%s) must be after its start (%s); working time that runs past midnight is two intervals, one on each day", i.End, i.Start)
	}
	return start, end, nil
}

// Weekday is the day of the week a working day's code names.
func (d SLAWorkingDay) Weekday() (time.Weekday, bool) {
	weekday, known := weekdayByCode[d.Day]
	return weekday, known
}

func (c *SLACalendar) Validate() error {
	if strings.TrimSpace(c.TZID) == "" {
		return fmt.Errorf("calendar.tzid is required: an IANA zone such as America/Chicago, never an offset")
	}
	if _, err := time.LoadLocation(c.TZID); err != nil || c.TZID == "Local" {
		return fmt.Errorf("calendar.tzid %q is not an IANA zone", boundedtext.Value(c.TZID))
	}
	if len(c.Week) == 0 {
		return fmt.Errorf("calendar.week is required: at least one day with a working interval")
	}
	seenDay := map[string]bool{}
	for _, day := range c.Week {
		if _, known := day.Weekday(); !known {
			return fmt.Errorf("calendar.week names day %q; use MO TU WE TH FR SA SU", boundedtext.Value(day.Day))
		}
		if seenDay[day.Day] {
			return fmt.Errorf("calendar.week lists %s twice", day.Day)
		}
		seenDay[day.Day] = true
		if len(day.Intervals) == 0 {
			return fmt.Errorf("calendar.week lists %s with no interval; leave a day out when nobody works it", day.Day)
		}
		previousEnd := -1
		for _, interval := range day.Intervals {
			start, end, err := interval.SLAIntervalMinutes()
			if err != nil {
				return fmt.Errorf("calendar.week %s: %w", day.Day, err)
			}
			if start < previousEnd {
				return fmt.Errorf("calendar.week %s: intervals must be in order and must not overlap (%s starts before the one ahead of it ends)", day.Day, interval.Start)
			}
			previousEnd = end
		}
	}
	if len(c.Holidays) > MaxHolidays {
		return fmt.Errorf("calendar.holidays has %d dates; a calendar takes at most %d", len(c.Holidays), MaxHolidays)
	}
	seenDate := map[string]bool{}
	for _, holiday := range c.Holidays {
		parsed, err := time.Parse(HolidayDateLayout, holiday.Date)
		if err != nil || parsed.Format(HolidayDateLayout) != holiday.Date {
			return fmt.Errorf("calendar.holidays: %q must be a date written YYYY-MM-DD, in the calendar's zone", boundedtext.Value(holiday.Date))
		}
		if seenDate[holiday.Date] {
			return fmt.Errorf("calendar.holidays lists %s twice", holiday.Date)
		}
		seenDate[holiday.Date] = true
		if len(holiday.Name) > MaximumSLAHolidayNameLength {
			return fmt.Errorf("calendar.holidays: the name of %s is over %d characters", holiday.Date, MaximumSLAHolidayNameLength)
		}
	}
	return nil
}

// ============================ Targets and rules ============================

// MaximumSLATargetSeconds bounds a target: ten years of seconds.
const MaximumSLATargetSeconds = 10 * 366 * 24 * 60 * 60

// SLAPriorityTarget is what the policy promises a ticket of one priority.
// Both are working seconds on the calendar. An absent one is no promise of
// that kind at this priority, never a default.
type SLAPriorityTarget struct {
	// PriorityValue is the card's stored priority: the number, not a board's
	// label for it.
	PriorityValue        int    `json:"priority_value"`
	FirstResponseSeconds *int64 `json:"first_response_seconds,omitempty"`
	ResolutionSeconds    *int64 `json:"resolution_seconds,omitempty"`
}

// SLAResponseEvidence names one kind of card event that counts as answering
// the requester. The log's kinds are open, so a policy says which of them are
// a response; nothing is assumed to be one.
type SLAResponseEvidence struct {
	EventKind EventKind `json:"event_kind"`
	// NoteVisibility narrows a note_added event to notes written for that
	// reader. It is allowed only with event_kind note_added.
	NoteVisibility NoteVisibility `json:"note_visibility,omitempty"`
}

// MaximumSLAEventKindLength bounds an event kind a policy names.
const MaximumSLAEventKindLength = 100

// slaArrivalEventKinds are work arriving, which is never an answer to it.
var slaArrivalEventKinds = map[EventKind]bool{
	EventCardCreated: true, EventCardAttached: true, EventEmailReceived: true,
}

// SLAReopenRule is what a resolved ticket coming back does to its resolution
// clock.
type SLAReopenRule string

const (
	// SLAReopenResume carries on the one clock: the time the ticket spent
	// resolved does not count, the earlier resolution no longer stands, and
	// the ticket is judged once, on all the time counted.
	SLAReopenResume SLAReopenRule = "resume"
	// SLAReopenRestart starts a new cycle with the whole target from the
	// moment of reopening. The earlier cycle keeps its own result.
	SLAReopenRestart SLAReopenRule = "restart"
)

// SLAReopenRules is the vocabulary.
var SLAReopenRules = []SLAReopenRule{SLAReopenResume, SLAReopenRestart}

// SLARules are the pause and reopen rules of the resolution clock. Every one
// must be stated; none has a default. The first-response clock never pauses.
type SLARules struct {
	// PauseResolutionWhileWaitingOnRequester stops the resolution clock while
	// the ticket sits in a column whose lifecycle state is
	// waiting_on_requester.
	PauseResolutionWhileWaitingOnRequester *bool `json:"pause_resolution_while_waiting_on_requester" tstype:"boolean,required"`
	// PauseResolutionWhileCardHeld stops it while a person has the card on
	// hold (card_held to card_unheld). A routing hold is not this, and never
	// pauses an SLA.
	PauseResolutionWhileCardHeld *bool `json:"pause_resolution_while_card_held" tstype:"boolean,required"`
	// ArrivingMailEndsRequesterWait ends a waiting_on_requester pause when
	// mail arrives on the card (an email_received event that runs the budget
	// clock), without waiting for someone to move the card.
	ArrivingMailEndsRequesterWait *bool `json:"arriving_mail_ends_requester_wait" tstype:"boolean,required"`
	// ArrivingMailReopensResolved reopens a ticket in a resolved column when
	// such mail arrives. A closed ticket is reopened only by being moved.
	ArrivingMailReopensResolved *bool `json:"arriving_mail_reopens_resolved" tstype:"boolean,required"`
	// Reopen is what reopening does to the resolution clock.
	Reopen SLAReopenRule `json:"reopen"`
}

func (r *SLARules) Validate() error {
	for name, stated := range map[string]*bool{
		"pause_resolution_while_waiting_on_requester": r.PauseResolutionWhileWaitingOnRequester,
		"pause_resolution_while_card_held":            r.PauseResolutionWhileCardHeld,
		"arriving_mail_ends_requester_wait":           r.ArrivingMailEndsRequesterWait,
		"arriving_mail_reopens_resolved":              r.ArrivingMailReopensResolved,
	} {
		if stated == nil {
			return fmt.Errorf("rules.%s is required: true or false, stated, because a pause nobody chose is a deadline nobody agreed", name)
		}
	}
	if !knownRoutingValue(r.Reopen, SLAReopenRules) {
		return fmt.Errorf("rules.reopen %q is not one of %v", boundedtext.Value(string(r.Reopen)), SLAReopenRules)
	}
	if *r.ArrivingMailEndsRequesterWait && !*r.PauseResolutionWhileWaitingOnRequester {
		return fmt.Errorf("rules.arriving_mail_ends_requester_wait is true, but the clock does not pause while waiting on the requester, so there is no wait for mail to end")
	}
	return nil
}

// SLAPolicyDefinition is everything one revision says.
type SLAPolicyDefinition struct {
	Calendar SLACalendar         `json:"calendar"`
	Targets  []SLAPriorityTarget `json:"targets"`
	// FirstResponseEvidence is required when any target promises a first
	// response.
	FirstResponseEvidence []SLAResponseEvidence `json:"first_response_evidence,omitempty"`
	Rules                 SLARules              `json:"rules"`
}

// MaximumSLATargets and MaximumSLAResponseEvidence bound a definition.
const (
	MaximumSLATargets          = 50
	MaximumSLAResponseEvidence = 20
)

func (d *SLAPolicyDefinition) Validate() error {
	if err := d.Calendar.Validate(); err != nil {
		return err
	}
	if len(d.Targets) == 0 {
		return fmt.Errorf("targets is required: at least one priority with a first-response or resolution target")
	}
	if len(d.Targets) > MaximumSLATargets {
		return fmt.Errorf("targets has %d entries; a policy takes at most %d", len(d.Targets), MaximumSLATargets)
	}
	seenPriority := map[int]bool{}
	promisesFirstResponse := false
	for _, target := range d.Targets {
		if target.PriorityValue <= UnsetPriorityValue {
			return fmt.Errorf("targets: priority_value must be positive, got %d; 0 is a card nobody has ranked, and an unranked ticket has no target", target.PriorityValue)
		}
		if seenPriority[target.PriorityValue] {
			return fmt.Errorf("targets lists priority_value %d twice", target.PriorityValue)
		}
		seenPriority[target.PriorityValue] = true
		if target.FirstResponseSeconds == nil && target.ResolutionSeconds == nil {
			return fmt.Errorf("targets: priority_value %d promises nothing; give first_response_seconds, resolution_seconds or both, or leave the priority out", target.PriorityValue)
		}
		for name, seconds := range map[string]*int64{"first_response_seconds": target.FirstResponseSeconds, "resolution_seconds": target.ResolutionSeconds} {
			if seconds != nil && (*seconds <= 0 || *seconds > MaximumSLATargetSeconds) {
				return fmt.Errorf("targets: %s of priority_value %d must be between 1 and %d working seconds; omit it for no target", name, target.PriorityValue, int64(MaximumSLATargetSeconds))
			}
		}
		promisesFirstResponse = promisesFirstResponse || target.FirstResponseSeconds != nil
	}
	if promisesFirstResponse && len(d.FirstResponseEvidence) == 0 {
		return fmt.Errorf("first_response_evidence is required when a target promises a first response: name the card events that count as answering the requester, such as {\"event_kind\":\"note_added\",\"note_visibility\":\"requester\"}")
	}
	if len(d.FirstResponseEvidence) > MaximumSLAResponseEvidence {
		return fmt.Errorf("first_response_evidence has %d entries; a policy takes at most %d", len(d.FirstResponseEvidence), MaximumSLAResponseEvidence)
	}
	seenEvidence := map[SLAResponseEvidence]bool{}
	for _, evidence := range d.FirstResponseEvidence {
		kind := string(evidence.EventKind)
		if strings.TrimSpace(kind) == "" || kind != strings.TrimSpace(kind) || len(kind) > MaximumSLAEventKindLength {
			return fmt.Errorf("first_response_evidence: event_kind %q must be a card event kind of at most %d characters", boundedtext.Value(kind), MaximumSLAEventKindLength)
		}
		if slaArrivalEventKinds[evidence.EventKind] {
			return fmt.Errorf("first_response_evidence: %s is work arriving, which is never an answer to it", kind)
		}
		if evidence.NoteVisibility != "" {
			if evidence.EventKind != EventNoteAdded {
				return fmt.Errorf("first_response_evidence: note_visibility is allowed only with event_kind %s", EventNoteAdded)
			}
			if !ValidNoteVisibility(evidence.NoteVisibility) {
				return fmt.Errorf("first_response_evidence: note_visibility %q is not one of %v", boundedtext.Value(string(evidence.NoteVisibility)), NoteVisibilities)
			}
		}
		if seenEvidence[evidence] {
			return fmt.Errorf("first_response_evidence lists %s twice", kind)
		}
		seenEvidence[evidence] = true
	}
	return d.Rules.Validate()
}

// TargetFor is the target of one priority, or nil when the policy has none
// for it.
func (d *SLAPolicyDefinition) TargetFor(priorityValue int) *SLAPriorityTarget {
	for index := range d.Targets {
		if d.Targets[index].PriorityValue == priorityValue {
			return &d.Targets[index]
		}
	}
	return nil
}

// ============================ Policy, revisions, publications ============================

// SLAPolicyRevision is one immutable version of a board's policy.
type SLAPolicyRevision struct {
	ID         string              `json:"id"`
	PolicyID   string              `json:"policy_id"`
	BoardID    string              `json:"board_id"`
	Revision   int64               `json:"revision"`
	Definition SLAPolicyDefinition `json:"definition"`
	Note       string              `json:"note,omitempty"`
	CreatedBy  string              `json:"created_by,omitempty"`
	CreatedAt  time.Time           `json:"created_at"`
}

// SLAPolicyPublication is one act on a policy: a revision published, or the
// policy withdrawn. They are never changed or removed, and their order is the
// policy's history. A ticket opened on the board is governed by the newest
// publication at or before the moment it was opened.
type SLAPolicyPublication struct {
	ID string `json:"id"`
	// Sequence orders every publication and is the version a publish or a
	// withdrawal must name (If-Match: "sla-publication-<sequence>").
	Sequence int64 `json:"sequence"`
	// RevisionID and Revision are absent on a withdrawal.
	RevisionID  string    `json:"revision_id,omitempty"`
	Revision    int64     `json:"revision,omitempty"`
	PublishedBy string    `json:"published_by"`
	Note        string    `json:"note,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// Withdrawn reports whether this publication took the policy out of force.
func (p SLAPolicyPublication) Withdrawn() bool { return p.RevisionID == "" }

// SLAPolicy is a board's policy and what it promises tickets opened now.
type SLAPolicy struct {
	ID        string    `json:"id"`
	BoardID   string    `json:"board_id"`
	CreatedBy string    `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	// LatestRevision is the highest revision number written.
	LatestRevision int64 `json:"latest_revision"`
	// PublishedRevision governs tickets opened now; absent when nothing was
	// ever published or the policy was withdrawn.
	PublishedRevision *SLAPolicyRevision `json:"published_revision,omitempty"`
	// LastPublication is the newest publication or withdrawal.
	LastPublication *SLAPolicyPublication `json:"last_publication,omitempty"`
	// PublicationSequence is LastPublication's sequence, 0 when there is none.
	PublicationSequence int64 `json:"publication_sequence"`
}

// BoardSLA is GET /boards/{id}/sla.
type BoardSLA struct {
	BoardID string `json:"board_id"`
	// Enabled is the server's switch. Off, nothing here is computed.
	Enabled bool `json:"enabled"`
	// Policy is absent for a board that never had a revision written.
	Policy *SLAPolicy `json:"policy,omitempty"`
	// GovernsNewTickets is Enabled with a revision published: a ticket opened
	// on the board now would get its targets.
	GovernsNewTickets bool `json:"governs_new_tickets"`
}

// MaximumSLANoteLength bounds the note on a revision or a publication.
const MaximumSLANoteLength = 2000

func validateSLANote(note string) error {
	if len(note) > MaximumSLANoteLength {
		return fmt.Errorf("note is %d bytes; at most %d", len(note), MaximumSLANoteLength)
	}
	return nil
}

// CreateSLAPolicyRevisionRequest is POST /boards/{id}/sla/revisions.
type CreateSLAPolicyRevisionRequest struct {
	Definition SLAPolicyDefinition `json:"definition"`
	Note       string              `json:"note,omitempty"`
}

func (r *CreateSLAPolicyRevisionRequest) Validate() error {
	if err := r.Definition.Validate(); err != nil {
		return err
	}
	return validateSLANote(r.Note)
}

// SLAPublicationChange is a person publishing a revision or withdrawing the
// policy: what POST /boards/{id}/sla/publish or /withdraw asks for.
//
//sumtype:decl
type SLAPublicationChange interface {
	Validate() error
	slaPublicationChange()
}

// PublishSLAPolicyRequest is POST /boards/{id}/sla/publish.
type PublishSLAPolicyRequest struct {
	Revision int64  `json:"revision"`
	Note     string `json:"note,omitempty"`
}

// WithdrawSLAPolicyRequest is POST /boards/{id}/sla/withdraw.
type WithdrawSLAPolicyRequest struct {
	Note string `json:"note,omitempty"`
}

func (*PublishSLAPolicyRequest) slaPublicationChange()  {}
func (*WithdrawSLAPolicyRequest) slaPublicationChange() {}

func (r *PublishSLAPolicyRequest) Validate() error {
	if r.Revision < 1 {
		return fmt.Errorf("revision is required: the number of the revision to publish")
	}
	return validateSLANote(r.Note)
}

func (r *WithdrawSLAPolicyRequest) Validate() error { return validateSLANote(r.Note) }

// ============================ A ticket's standing ============================

// SLAMilestoneKind is one of the two promises.
type SLAMilestoneKind string

const (
	SLAMilestoneFirstResponse SLAMilestoneKind = "first_response"
	SLAMilestoneResolution    SLAMilestoneKind = "resolution"
)

// SLAMilestoneKinds is the vocabulary.
var SLAMilestoneKinds = []SLAMilestoneKind{SLAMilestoneFirstResponse, SLAMilestoneResolution}

// SLAMilestoneState is how a ticket stands against one promise.
type SLAMilestoneState string

const (
	// SLAMilestoneNoTarget — the policy promises nothing of this kind to this
	// ticket. NoTargetReason says why. There is no deadline.
	SLAMilestoneNoTarget SLAMilestoneState = "no_target"
	// SLAMilestoneRunning — not reached yet, the clock is counting, and the
	// target has not run out.
	SLAMilestoneRunning SLAMilestoneState = "running"
	// SLAMilestonePaused — not reached yet and the clock is stopped by a
	// pause rule, with time still left.
	SLAMilestonePaused SLAMilestoneState = "paused"
	// SLAMilestoneOverdue — not reached, and the target has run out.
	SLAMilestoneOverdue SLAMilestoneState = "overdue"
	// SLAMilestoneMet — reached within the target.
	SLAMilestoneMet SLAMilestoneState = "met"
	// SLAMilestoneMissed — reached after the target ran out.
	SLAMilestoneMissed SLAMilestoneState = "missed"
)

// SLAMilestoneStates is the vocabulary.
var SLAMilestoneStates = []SLAMilestoneState{
	SLAMilestoneNoTarget, SLAMilestoneRunning, SLAMilestonePaused, SLAMilestoneOverdue, SLAMilestoneMet, SLAMilestoneMissed,
}

// SLANoTargetReason is why a milestone has no target.
type SLANoTargetReason string

const (
	// SLANoTargetCardUnranked — the card has no priority.
	SLANoTargetCardUnranked SLANoTargetReason = "card_unranked"
	// SLANoTargetPriorityNotInPolicy — the revision lists no target for the
	// card's priority.
	SLANoTargetPriorityNotInPolicy SLANoTargetReason = "priority_not_in_policy"
	// SLANoTargetMilestoneNotPromised — the revision's target for the card's
	// priority promises the other milestone only.
	SLANoTargetMilestoneNotPromised SLANoTargetReason = "milestone_not_promised"
	// SLANoTargetCardContentMissing — the card's content is gone, so its
	// priority is unknown.
	SLANoTargetCardContentMissing SLANoTargetReason = "card_content_missing"
)

// SLANoTargetReasons is the vocabulary.
var SLANoTargetReasons = []SLANoTargetReason{
	SLANoTargetCardUnranked, SLANoTargetPriorityNotInPolicy, SLANoTargetMilestoneNotPromised, SLANoTargetCardContentMissing,
}

// SLAPauseReason is which rule holds the resolution clock.
type SLAPauseReason string

const (
	SLAPausedWaitingOnRequester SLAPauseReason = "waiting_on_requester"
	SLAPausedCardHeld           SLAPauseReason = "card_held"
)

// SLAPauseReasons is the vocabulary.
var SLAPauseReasons = []SLAPauseReason{SLAPausedWaitingOnRequester, SLAPausedCardHeld}

// SLAMilestone is one promise and how the ticket stands against it.
type SLAMilestone struct {
	Kind  SLAMilestoneKind  `json:"kind"`
	State SLAMilestoneState `json:"state"`
	// NoTargetReason is set only in state no_target.
	NoTargetReason SLANoTargetReason `json:"no_target_reason,omitempty"`
	// Cycle is 1 for a first response, and for a resolution counts up by one
	// each time the ticket is reopened under the restart rule.
	Cycle int `json:"cycle"`
	// StartedAt is when this clock began: the ticket's start, or for a later
	// cycle the reopening.
	StartedAt time.Time `json:"started_at"`
	// TargetSeconds is the promise in working seconds; absent in no_target.
	TargetSeconds *int64 `json:"target_seconds,omitempty"`
	// CountedSeconds is the working time counted so far, or up to the moment
	// the milestone was reached.
	CountedSeconds float64 `json:"counted_seconds"`
	// RemainingSeconds is the target less the counted time, negative once it
	// has run out. Absent in no_target.
	RemainingSeconds *float64 `json:"remaining_seconds,omitempty"`
	// DueAt is the instant the target runs out, or ran out. It is absent in
	// no_target, and while the clock is paused, because a paused clock has no
	// deadline until it runs again. For a milestone met, it is the deadline
	// that stood when it was reached.
	DueAt *time.Time `json:"due_at,omitempty"`
	// ReachedAt and ReachedByEventID are when the milestone was reached and
	// the card event that is the evidence. They are filled in no_target too:
	// a ticket answered with no promise was still answered.
	ReachedAt        *time.Time `json:"reached_at,omitempty"`
	ReachedByEventID string     `json:"reached_by_event_id,omitempty"`
	// PausedSince and PauseReasons are set only in state paused.
	PausedSince  *time.Time       `json:"paused_since,omitempty"`
	PauseReasons []SLAPauseReason `json:"pause_reasons,omitempty"`
}

// SLAStartEvidenceKind is what a ticket's start was read from.
type SLAStartEvidenceKind string

const (
	// SLAStartFromSourceEvent — the card event of the record the ticket came
	// from: for an email ticket, the email_received event of that message,
	// at the time the message arrived.
	SLAStartFromSourceEvent SLAStartEvidenceKind = "source_event"
	// SLAStartFromTicketOpened — when the ticket was opened on the board:
	// the ticket names no source, its source has no event on the card, or
	// the source event is later than the opening.
	SLAStartFromTicketOpened SLAStartEvidenceKind = "ticket_opened"
)

// SLAStartEvidenceKinds is the vocabulary.
var SLAStartEvidenceKinds = []SLAStartEvidenceKind{SLAStartFromSourceEvent, SLAStartFromTicketOpened}

// SLAEvidenceGapKind is a place where the log does not say what the SLA
// needed to know. A gap never moves a clock: the last state the evidence did
// give stands.
type SLAEvidenceGapKind string

const (
	// SLAGapColumnNotClassified — the card was put in a column with no
	// lifecycle state, so the event says nothing about where the ticket
	// stands.
	SLAGapColumnNotClassified SLAEvidenceGapKind = "column_not_classified"
	// SLAGapLifecycleNeverStated — no event of the card on this board says
	// what lifecycle state the ticket is in: its columns were never
	// classified. The clock runs, because nothing says the ticket is
	// resolved or waiting, and its resolution cannot be read from the log
	// until a column is classified and the card moved.
	SLAGapLifecycleNeverStated SLAEvidenceGapKind = "lifecycle_never_stated"
)

// SLAEvidenceGapKinds is the vocabulary.
var SLAEvidenceGapKinds = []SLAEvidenceGapKind{SLAGapColumnNotClassified, SLAGapLifecycleNeverStated}

// SLAEvidenceGap is one such place.
type SLAEvidenceGap struct {
	Kind    SLAEvidenceGapKind `json:"kind"`
	EventID string             `json:"event_id,omitempty"`
}

// SLANotGovernedReason is why a ticket has no SLA on a board.
type SLANotGovernedReason string

const (
	// SLANotGovernedNoPolicyPublished — no revision was in force when the
	// ticket was opened on the board: none had been published yet, or the
	// policy had been withdrawn. Publishing later does not reach back.
	SLANotGovernedNoPolicyPublished SLANotGovernedReason = "no_policy_published_when_opened"
)

// SLANotGovernedReasons is the vocabulary.
var SLANotGovernedReasons = []SLANotGovernedReason{SLANotGovernedNoPolicyPublished}

// SLAOperationalTiming is the board's own timing of the card, carried beside
// the SLA so a report shows both without confusing them. It is the card's
// time summary (see CardTimeSummary), and is not part of any promise.
type SLAOperationalTiming struct {
	ClockState         ClockState `json:"clock_state,omitempty"`
	ElapsedSeconds     float64    `json:"elapsed_seconds"`
	BudgetClockSeconds float64    `json:"budget_clock_seconds"`
	WaitingSeconds     float64    `json:"waiting_seconds"`
	LoggedSeconds      int64      `json:"logged_seconds"`
	// BudgetSeconds and OverBudget come from the board's priority ladder;
	// absent when the card's rung has no budget.
	BudgetSeconds *int  `json:"budget_seconds,omitempty"`
	OverBudget    *bool `json:"over_budget,omitempty"`
}

// TicketSLA is how one ticket stands on one board.
type TicketSLA struct {
	CardID  string `json:"card_id"`
	BoardID string `json:"board_id"`
	// RequesterPrincipalID and Channel are the ticket's own.
	RequesterPrincipalID string        `json:"requester_principal_id"`
	Channel              TicketChannel `json:"channel"`
	// OpenedAt is when the card was both a ticket and on this board. It
	// decides which publication governs the ticket.
	OpenedAt time.Time `json:"opened_at"`
	// Governed is false when no revision was in force at OpenedAt; then
	// NotGovernedReason says so and nothing below the policy fields is set.
	Governed          bool                 `json:"governed"`
	NotGovernedReason SLANotGovernedReason `json:"not_governed_reason,omitempty"`
	// PolicyRevisionID, PolicyRevision and PublicationID name the revision
	// that governs the ticket and the publication that put it in force.
	PolicyRevisionID string `json:"policy_revision_id,omitempty"`
	PolicyRevision   int64  `json:"policy_revision,omitempty"`
	PublicationID    string `json:"publication_id,omitempty"`
	// StartedAt is when the requester's wait began, and StartEvidence what
	// that was read from.
	StartedAt     *time.Time           `json:"started_at,omitempty"`
	StartEvidence SLAStartEvidenceKind `json:"start_evidence,omitempty"`
	StartEventID  string               `json:"start_event_id,omitempty"`
	// PriorityValue is the card's priority as read for this answer; absent
	// when the card is unranked or its content is gone. Targets follow the
	// priority the card has when the answer is computed.
	PriorityValue *int `json:"priority_value,omitempty"`
	// FirstResponse and Resolution are absent when the ticket is not governed.
	FirstResponse *SLAMilestone `json:"first_response,omitempty"`
	// Resolution is the current cycle.
	Resolution *SLAMilestone `json:"resolution,omitempty"`
	// EarlierResolutionCycles are the cycles a restart closed, oldest first.
	EarlierResolutionCycles []SLAMilestone `json:"earlier_resolution_cycles,omitempty"`
	// ReopenCount is how many times the ticket came back from resolved.
	ReopenCount int `json:"reopen_count"`
	// EvidenceGaps lists where the log could not say what was needed.
	EvidenceGaps []SLAEvidenceGap `json:"evidence_gaps,omitempty"`
	// EventsRecordedThrough is the newest recorded_at among the events read,
	// so a later answer that differs can be told from one that saw the same
	// evidence. Absent when the card has no event.
	EventsRecordedThrough *time.Time `json:"events_recorded_through,omitempty"`
	// Operational is the board's own timing, which is not the SLA.
	Operational *SLAOperationalTiming `json:"operational,omitempty"`
}

// CardSLA is GET /cards/{id}/sla: the ticket on each board the caller may
// view.
type CardSLA struct {
	CardID string      `json:"card_id"`
	AsOf   time.Time   `json:"as_of"`
	Boards []TicketSLA `json:"boards"`
}

// ============================ Preview ============================

// PreviewSLARequest is POST /boards/{id}/sla/preview: what a definition would
// promise a ticket that started at StartsAt, with nothing paused. It stores
// nothing and changes nothing.
type PreviewSLARequest struct {
	// Revision names a stored revision; Definition gives one that is not
	// stored. Exactly one of the two.
	Revision   int64                `json:"revision,omitempty"`
	Definition *SLAPolicyDefinition `json:"definition,omitempty"`
	StartsAt   time.Time            `json:"starts_at"`
}

func (r *PreviewSLARequest) Validate() error {
	if (r.Revision > 0) == (r.Definition != nil) || r.Revision < 0 {
		return fmt.Errorf("give exactly one of revision (a stored revision's number) and definition (one not stored)")
	}
	if r.StartsAt.IsZero() {
		return fmt.Errorf("starts_at is required: the RFC 3339 time the ticket's clock would start")
	}
	if r.Definition != nil {
		return r.Definition.Validate()
	}
	return nil
}

// SLAPreviewTarget is one priority's deadlines in a preview.
type SLAPreviewTarget struct {
	PriorityValue        int        `json:"priority_value"`
	FirstResponseSeconds *int64     `json:"first_response_seconds,omitempty"`
	FirstResponseDueAt   *time.Time `json:"first_response_due_at,omitempty"`
	ResolutionSeconds    *int64     `json:"resolution_seconds,omitempty"`
	ResolutionDueAt      *time.Time `json:"resolution_due_at,omitempty"`
}

// SLAPreview is the answer.
type SLAPreview struct {
	BoardID  string             `json:"board_id"`
	StartsAt time.Time          `json:"starts_at"`
	TZID     string             `json:"tzid"`
	Targets  []SLAPreviewTarget `json:"targets"`
}

// ============================ Reports ============================

// DefaultPageLimit and MaximumPageLimit bound one page of every list the
// issues routes answer a page at a time: a report's rows, export jobs, and
// routing decisions, holds and ended duty claims.
const (
	DefaultPageLimit = 50
	MaximumPageLimit = 200
)

// The bounds of a report and of an export.
const (
	// MaximumSLAWindowDays is the longest window of opening times one report
	// or export covers.
	MaximumSLAWindowDays = 366
	// DefaultSLAReportWindowDays is the window a report takes when it names
	// no opened_from.
	DefaultSLAReportWindowDays = 30
	// MaximumSLAReportTickets is the most tickets one report totals. A
	// window holding more is refused, and an export is the way to read it.
	MaximumSLAReportTickets = 2000
	// MaximumSLAExportTickets is the most tickets one export holds.
	MaximumSLAExportTickets = 20000
)

// SLAWindow is a half-open range of ticket opening times: at or after From,
// before To.
type SLAWindow struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// SLAReportTotals counts the tickets of a whole window, not of one page.
type SLAReportTotals struct {
	Tickets     int `json:"tickets"`
	Governed    int `json:"governed"`
	NotGoverned int `json:"not_governed"`
	// FirstResponse and Resolution count governed tickets by milestone state.
	// Every state is present, zero included.
	FirstResponse map[SLAMilestoneState]int `json:"first_response"`
	Resolution    map[SLAMilestoneState]int `json:"resolution"`
	// Reopened counts governed tickets that came back from resolved at
	// least once.
	Reopened int `json:"reopened"`
	// WithEvidenceGaps counts governed tickets whose log left something
	// unsaid.
	WithEvidenceGaps int `json:"with_evidence_gaps"`
}

// SLAReportProvenance says what a report or an export was computed from.
type SLAReportProvenance struct {
	BoardID string `json:"board_id"`
	// AsOf is the instant every clock was read at.
	AsOf   time.Time `json:"as_of"`
	Window SLAWindow `json:"window"`
	// PolicyID is absent when the board has no policy.
	PolicyID string `json:"policy_id,omitempty"`
	// PolicyRevisionIDs are the revisions that governed at least one ticket
	// of the window.
	PolicyRevisionIDs []string `json:"policy_revision_ids"`
	// EventsRecordedThrough is the newest recorded_at among the events read.
	EventsRecordedThrough *time.Time `json:"events_recorded_through,omitempty"`
}

// SLAReport is GET /boards/{id}/sla/report.
type SLAReport struct {
	Provenance SLAReportProvenance `json:"provenance"`
	Totals     SLAReportTotals     `json:"totals"`
	// Tickets is one page, newest opened first.
	Tickets []TicketSLA `json:"tickets"`
	// NextOffset is the offset of the next page; absent on the last.
	NextOffset *int `json:"next_offset,omitempty"`
}

// ============================ Exports ============================

// SLAExportFormat is what an export's content is written as.
type SLAExportFormat string

const (
	SLAExportFormatCSV  SLAExportFormat = "csv"
	SLAExportFormatJSON SLAExportFormat = "json"
)

// SLAExportFormats is the vocabulary.
var SLAExportFormats = []SLAExportFormat{SLAExportFormatCSV, SLAExportFormatJSON}

// SLAExportState is where an export job stands.
type SLAExportState string

const (
	SLAExportQueued    SLAExportState = "queued"
	SLAExportRunning   SLAExportState = "running"
	SLAExportCompleted SLAExportState = "completed"
	SLAExportFailed    SLAExportState = "failed"
)

// SLAExportStates is the vocabulary.
var SLAExportStates = []SLAExportState{SLAExportQueued, SLAExportRunning, SLAExportCompleted, SLAExportFailed}

// SLAExportErrorCode is why an export failed.
type SLAExportErrorCode string

const (
	// SLAExportRefusedAuthority — when the rows were collected, the person
	// who asked could no longer view the board.
	SLAExportRefusedAuthority SLAExportErrorCode = "refused_authority"
	// SLAExportAuthorityUnknown — who may view the board could not be read,
	// so nothing was collected.
	SLAExportAuthorityUnknown SLAExportErrorCode = "authority_unknown"
	// SLAExportTooManyTickets — the window holds more tickets than one
	// export takes.
	SLAExportTooManyTickets SLAExportErrorCode = "too_many_tickets"
	// SLAExportSourceUnavailable — an owner the rows are read from could not
	// answer; its error is in the detail as given.
	SLAExportSourceUnavailable SLAExportErrorCode = "source_unavailable"
	// SLAExportSwitchedOff — the server's SLA switch was off when the rows
	// were to be collected.
	SLAExportSwitchedOff SLAExportErrorCode = "sla_off"
	// SLAExportInterrupted — the job did not finish in the time allowed,
	// which is what a server restart mid-export looks like. Ask again.
	SLAExportInterrupted SLAExportErrorCode = "interrupted"
)

// SLAExportErrorCodes is the vocabulary.
var SLAExportErrorCodes = []SLAExportErrorCode{
	SLAExportRefusedAuthority, SLAExportAuthorityUnknown, SLAExportTooManyTickets,
	SLAExportSourceUnavailable, SLAExportSwitchedOff, SLAExportInterrupted,
}

// MaximumSLAExportRunSeconds is how long an export may take. One still
// unfinished after that reads as failed, interrupted.
const MaximumSLAExportRunSeconds = 15 * 60

// CreateSLAExportRequest is POST /boards/{id}/sla/exports.
type CreateSLAExportRequest struct {
	OpenedFrom time.Time       `json:"opened_from"`
	OpenedTo   time.Time       `json:"opened_to"`
	Format     SLAExportFormat `json:"format"`
}

func (r *CreateSLAExportRequest) Validate() error {
	if !knownRoutingValue(r.Format, SLAExportFormats) {
		return fmt.Errorf("format %q is not one of %v", boundedtext.Value(string(r.Format)), SLAExportFormats)
	}
	return ValidateSLAWindow(r.OpenedFrom, r.OpenedTo)
}

// ValidateSLAWindow holds a window of opening times to its bounds.
func ValidateSLAWindow(from, to time.Time) error {
	if from.IsZero() || to.IsZero() {
		return fmt.Errorf("opened_from and opened_to are required, as RFC 3339 times")
	}
	if !to.After(from) {
		return fmt.Errorf("opened_to must be after opened_from")
	}
	if to.Sub(from) > MaximumSLAWindowDays*24*time.Hour {
		return fmt.Errorf("the window from opened_from to opened_to is at most %d days", MaximumSLAWindowDays)
	}
	return nil
}

// SLAExport is one export job: who asked, for what, how it went, and what
// its content was computed from. The content itself is read from
// GET /sla-exports/{id}/content.
type SLAExport struct {
	ID          string          `json:"id"`
	BoardID     string          `json:"board_id"`
	RequestedBy string          `json:"requested_by"`
	Window      SLAWindow       `json:"window"`
	Format      SLAExportFormat `json:"format"`
	State       SLAExportState  `json:"state"`
	// ErrorCode and ErrorDetail are set only in state failed.
	ErrorCode   SLAExportErrorCode `json:"error_code,omitempty"`
	ErrorDetail string             `json:"error_detail,omitempty"`
	CreatedAt   time.Time          `json:"created_at"`
	StartedAt   *time.Time         `json:"started_at,omitempty"`
	FinishedAt  *time.Time         `json:"finished_at,omitempty"`
	// Provenance, TicketCount, ContentBytes and ContentSHA256 are set only
	// in state completed.
	Provenance    *SLAReportProvenance `json:"provenance,omitempty"`
	TicketCount   int                  `json:"ticket_count"`
	ContentBytes  int64                `json:"content_bytes"`
	ContentSHA256 string               `json:"content_sha256,omitempty"`
}

// ============================ Vocabulary ============================

// SLAVocabulary is GET /sla-vocabulary: every word and bound the SLA routes
// use, so no client keeps a list of its own.
type SLAVocabulary struct {
	Weekdays                []string               `json:"weekdays"`
	EndOfDay                string                 `json:"end_of_day"`
	ReopenRules             []SLAReopenRule        `json:"reopen_rules"`
	MilestoneKinds          []SLAMilestoneKind     `json:"milestone_kinds"`
	MilestoneStates         []SLAMilestoneState    `json:"milestone_states"`
	NoTargetReasons         []SLANoTargetReason    `json:"no_target_reasons"`
	NotGovernedReasons      []SLANotGovernedReason `json:"not_governed_reasons"`
	PauseReasons            []SLAPauseReason       `json:"pause_reasons"`
	StartEvidenceKinds      []SLAStartEvidenceKind `json:"start_evidence_kinds"`
	EvidenceGapKinds        []SLAEvidenceGapKind   `json:"evidence_gap_kinds"`
	NoteVisibilities        []NoteVisibility       `json:"note_visibilities"`
	ExportFormats           []SLAExportFormat      `json:"export_formats"`
	ExportStates            []SLAExportState       `json:"export_states"`
	ExportErrorCodes        []SLAExportErrorCode   `json:"export_error_codes"`
	MaximumHolidays         int                    `json:"maximum_holidays"`
	MaximumTargets          int                    `json:"maximum_targets"`
	MaximumTargetSeconds    int64                  `json:"maximum_target_seconds"`
	MaximumWindowDays       int                    `json:"maximum_window_days"`
	DefaultReportWindowDays int                    `json:"default_report_window_days"`
	DefaultReportPageLimit  int                    `json:"default_report_page_limit"`
	MaximumReportPageLimit  int                    `json:"maximum_report_page_limit"`
	MaximumReportTickets    int                    `json:"maximum_report_tickets"`
	MaximumExportTickets    int                    `json:"maximum_export_tickets"`
	MaximumExportRunSeconds int                    `json:"maximum_export_run_seconds"`
}

// TheSLAVocabulary is the vocabulary as served.
func TheSLAVocabulary() SLAVocabulary {
	return SLAVocabulary{
		Weekdays: []string{"MO", "TU", "WE", "TH", "FR", "SA", "SU"}, EndOfDay: SLAEndOfDay,
		ReopenRules: SLAReopenRules, MilestoneKinds: SLAMilestoneKinds, MilestoneStates: SLAMilestoneStates,
		NoTargetReasons: SLANoTargetReasons, NotGovernedReasons: SLANotGovernedReasons, PauseReasons: SLAPauseReasons,
		StartEvidenceKinds: SLAStartEvidenceKinds, EvidenceGapKinds: SLAEvidenceGapKinds, NoteVisibilities: NoteVisibilities,
		ExportFormats: SLAExportFormats, ExportStates: SLAExportStates, ExportErrorCodes: SLAExportErrorCodes,
		MaximumHolidays: MaxHolidays, MaximumTargets: MaximumSLATargets, MaximumTargetSeconds: MaximumSLATargetSeconds,
		MaximumWindowDays: MaximumSLAWindowDays, DefaultReportWindowDays: DefaultSLAReportWindowDays,
		DefaultReportPageLimit: DefaultPageLimit, MaximumReportPageLimit: MaximumPageLimit,
		MaximumReportTickets: MaximumSLAReportTickets, MaximumExportTickets: MaximumSLAExportTickets,
		MaximumExportRunSeconds: MaximumSLAExportRunSeconds,
	}
}
