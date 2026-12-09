package model

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Support duty, staged routing and routing holds.
//
// Duty is a claim a person makes: "I am taking tickets on this board now".
// Nothing infers it. An open browser tab, an agent that could run, and a
// person's declared working hours are each a different fact, and none of them
// is duty.
//
// A routing policy is a board's ordered list of stages. Each stage names
// where its candidates come from, what each must satisfy, and how one is
// chosen. A board routes only once an administrator activates a revision;
// until then it keeps the tag rule, assignment pool and default it had.
//
// Every route is a decision row that is never changed. A card nobody could
// take waits in a routing hold, and each later look at it is a new decision.

// ============================ Duty ============================

// The least and most a board's heartbeat_ttl_seconds may be: under half a
// minute a browser on a slow link drops off duty between beats, and over a
// day a claim outlives the shift it was made for.
const (
	MinimumDutyHeartbeatTTLSeconds = 30
	MaximumDutyHeartbeatTTLSeconds = 86400
)

// DutySettings is a board's duty settings in force: the newest revision.
type DutySettings struct {
	BoardID  string `json:"board_id"`
	Revision int64  `json:"revision"`
	// Enabled false means the board has no duty: no claim can be made, and
	// nobody counts as on duty there whatever claims are still open.
	Enabled bool `json:"enabled"`
	// HeartbeatTTLSeconds is how long a claim counts after its last
	// heartbeat. It is read when duty is read, never copied onto a claim.
	HeartbeatTTLSeconds int64     `json:"heartbeat_ttl_seconds"`
	SetBy               string    `json:"set_by,omitempty"`
	CreatedAt           time.Time `json:"created_at"`
}

// SetDutySettingsRequest replaces a board's duty settings. Both fields are
// required: an absent one is not read as off or as a default.
type SetDutySettingsRequest struct {
	Enabled             *bool  `json:"enabled"`
	HeartbeatTTLSeconds *int64 `json:"heartbeat_ttl_seconds"`
}

func (r *SetDutySettingsRequest) Validate() error {
	if r.Enabled == nil {
		return fmt.Errorf("enabled is required: true or false")
	}
	if r.HeartbeatTTLSeconds == nil {
		return fmt.Errorf("heartbeat_ttl_seconds is required")
	}
	if *r.HeartbeatTTLSeconds < MinimumDutyHeartbeatTTLSeconds || *r.HeartbeatTTLSeconds > MaximumDutyHeartbeatTTLSeconds {
		return fmt.Errorf("heartbeat_ttl_seconds must be between %d and %d, got %d", MinimumDutyHeartbeatTTLSeconds, MaximumDutyHeartbeatTTLSeconds, *r.HeartbeatTTLSeconds)
	}
	return nil
}

// DutyClaimEndReason is why a claim ended.
type DutyClaimEndReason string

const (
	// DutyClaimEndReleased: the person, or an administrator of the board,
	// ended it.
	DutyClaimEndReleased DutyClaimEndReason = "released"
	// DutyClaimEndExpired: a heartbeat or a new claim found it past the
	// board's heartbeat time.
	DutyClaimEndExpired DutyClaimEndReason = "expired"
	// DutyClaimEndRevoked: the person no longer may edit the board.
	DutyClaimEndRevoked DutyClaimEndReason = "revoked"
	// DutyClaimEndDisabled: principal-store has disabled the person.
	DutyClaimEndDisabled DutyClaimEndReason = "disabled"
	// DutyClaimEndDutySwitchedOff: a heartbeat found the board's duty off.
	DutyClaimEndDutySwitchedOff DutyClaimEndReason = "duty_switched_off"
)

// DutyClaimEndReasons is the served vocabulary.
var DutyClaimEndReasons = []DutyClaimEndReason{
	DutyClaimEndReleased, DutyClaimEndExpired, DutyClaimEndRevoked, DutyClaimEndDisabled, DutyClaimEndDutySwitchedOff,
}

// DutyClaim is one person's claim on one board, as stored.
type DutyClaim struct {
	ID              string             `json:"id"`
	BoardID         string             `json:"board_id"`
	PrincipalID     string             `json:"principal_id"`
	ClaimedAt       time.Time          `json:"claimed_at"`
	LastHeartbeatAt time.Time          `json:"last_heartbeat_at"`
	EndedAt         *time.Time         `json:"ended_at,omitempty"`
	EndReason       DutyClaimEndReason `json:"end_reason,omitempty"`
	EndedBy         string             `json:"ended_by,omitempty"`
}

// ExpiresAt is when the claim stops counting under a heartbeat time of
// heartbeatTTLSeconds: its last heartbeat plus that long.
func (c DutyClaim) ExpiresAt(heartbeatTTLSeconds int64) time.Time {
	return c.LastHeartbeatAt.Add(time.Duration(heartbeatTTLSeconds) * time.Second)
}

// ExpiredAt reports whether the claim no longer counts at the moment at.
func (c DutyClaim) ExpiredAt(at time.Time, heartbeatTTLSeconds int64) bool {
	return !at.Before(c.ExpiresAt(heartbeatTTLSeconds))
}

// DutyClaimState is what a claim amounts to at the moment it is read.
type DutyClaimState string

const (
	// DutyClaimOnDuty: open, within the heartbeat time, on a board with duty
	// on, held by an enabled person who may edit the board.
	DutyClaimOnDuty DutyClaimState = "on_duty"
	// DutyClaimExpired: open, but past the heartbeat time in force now. A
	// longer time set later makes it count again; a heartbeat ends it.
	DutyClaimExpired DutyClaimState = "expired"
	// DutyClaimIneligible: open and within time, but the person may not take
	// tickets here now. NotOnDutyReason says why.
	DutyClaimIneligible DutyClaimState = "ineligible"
	// DutyClaimEnded: ended_at is set.
	DutyClaimEnded DutyClaimState = "ended"
)

// DutyClaimStates is the served vocabulary.
var DutyClaimStates = []DutyClaimState{DutyClaimOnDuty, DutyClaimExpired, DutyClaimIneligible, DutyClaimEnded}

// DutyClaimView is a claim with what it amounts to now.
type DutyClaimView struct {
	DutyClaim
	State DutyClaimState `json:"state"`
	// ExpiresAt is last_heartbeat_at plus the heartbeat time in force when
	// this was read. Absent when the board's duty is off or the claim ended.
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	// NotOnDutyReason is one of the routing exclusion reasons, set for a
	// claim that is expired or ineligible.
	NotOnDutyReason RoutingExclusionReason `json:"not_on_duty_reason,omitempty"`
}

// BoardDuty is a board's duty as read at one moment.
type BoardDuty struct {
	BoardID string `json:"board_id"`
	// Settings is absent for a board that never had any.
	Settings    *DutySettings   `json:"settings,omitempty"`
	EvaluatedAt time.Time       `json:"evaluated_at"`
	Claims      []DutyClaimView `json:"claims"`
}

// ============================ Routing policy ============================

// RoutingCandidateSource is where a stage's candidates come from.
type RoutingCandidateSource string

const (
	// RoutingSourceDutyClaims: everyone with an open duty claim on the board.
	RoutingSourceDutyClaims RoutingCandidateSource = "duty_claims"
	// RoutingSourceGroup: the active members of one principal-store group.
	RoutingSourceGroup RoutingCandidateSource = "group"
	// RoutingSourcePrincipal: one named person.
	RoutingSourcePrincipal RoutingCandidateSource = "principal"
)

// RoutingCandidateSources is the served vocabulary.
var RoutingCandidateSources = []RoutingCandidateSource{RoutingSourceDutyClaims, RoutingSourceGroup, RoutingSourcePrincipal}

// RoutingStrategy is how a stage chooses among the candidates left.
type RoutingStrategy string

const (
	// RoutingStrategyLeastOpenCards and RoutingStrategyRoundRobin choose as
	// the board's assignment pool does (AssignmentStrategy), and carry the
	// same strings. They are written as strings, not converted from
	// AssignmentStrategy, because tygo renders a conversion as `any`, which
	// is not valid TypeScript; TestRoutingConstantsMatchTheirSources keeps
	// them equal.
	RoutingStrategyLeastOpenCards RoutingStrategy = "least_open_cards"
	RoutingStrategyRoundRobin     RoutingStrategy = "round_robin"
	// RoutingStrategyWeighted gives each candidate cards in proportion to
	// its weight: the next card goes to whoever this revision has routed the
	// fewest cards to per unit of weight.
	RoutingStrategyWeighted RoutingStrategy = "weighted"
)

// RoutingStrategies is the served vocabulary.
var RoutingStrategies = []RoutingStrategy{RoutingStrategyLeastOpenCards, RoutingStrategyRoundRobin, RoutingStrategyWeighted}

// RoutingNoCandidateOutcome is what a policy does with a card no stage could
// place. There is no third choice and no default.
type RoutingNoCandidateOutcome string

const (
	// RoutingWhenNoCandidateHold opens a routing hold, looked at again when
	// someone goes on duty or a revision is activated.
	RoutingWhenNoCandidateHold RoutingNoCandidateOutcome = "hold"
	// RoutingWhenNoCandidateLeaveUnassigned records the miss and leaves it.
	RoutingWhenNoCandidateLeaveUnassigned RoutingNoCandidateOutcome = "leave_unassigned"
)

// RoutingNoCandidateOutcomes is the served vocabulary.
var RoutingNoCandidateOutcomes = []RoutingNoCandidateOutcome{RoutingWhenNoCandidateHold, RoutingWhenNoCandidateLeaveUnassigned}

// RoutingCandidates names a stage's source. PrincipalID is the group for
// source group, the person for source principal, and empty for duty_claims.
type RoutingCandidates struct {
	Source      RoutingCandidateSource `json:"source"`
	PrincipalID string                 `json:"principal_id,omitempty"`
}

// RoutingStage is one step of a policy. RequireDuty and RequireAvailable are
// pointers because each must be stated: a stage that does not say whether it
// needs duty is refused, never read as "no".
type RoutingStage struct {
	Name       string            `json:"name"`
	Candidates RoutingCandidates `json:"candidates"`
	// RequireDuty keeps only candidates on duty on this board now. On a
	// board whose duty is off it keeps nobody.
	RequireDuty *bool `json:"require_duty"`
	// RequireAvailable keeps only candidates principal-store says are in
	// their declared hours now. A person with no declared hours is unknown,
	// and unknown is not available.
	RequireAvailable *bool           `json:"require_available"`
	Strategy         RoutingStrategy `json:"strategy"`
	// Weights is required for strategy weighted and refused otherwise. A
	// candidate it does not name is dropped from the stage, not given a
	// default weight.
	Weights map[string]int64 `json:"weights,omitempty"`
	// RequireTags limits the stage to cards carrying every one of these
	// tags. Empty means every card.
	RequireTags []string `json:"require_tags,omitempty"`
}

// The most stages one policy may carry, and the most weights one stage.
const (
	MaximumRoutingStages       = 20
	MaximumRoutingStageWeights = 200
)

// RoutingPolicyDefinition is what one revision of a policy says.
type RoutingPolicyDefinition struct {
	Stages          []RoutingStage            `json:"stages"`
	WhenNoCandidate RoutingNoCandidateOutcome `json:"when_no_candidate"`
}

// Validate checks everything that can be judged without asking an owner. The
// API asks principal-store about each id the definition names.
func (d *RoutingPolicyDefinition) Validate() error {
	if len(d.Stages) == 0 {
		return fmt.Errorf("stages is required: a policy with no stage could place no card")
	}
	if len(d.Stages) > MaximumRoutingStages {
		return fmt.Errorf("a policy carries at most %d stages, got %d", MaximumRoutingStages, len(d.Stages))
	}
	if !knownRoutingValue(d.WhenNoCandidate, RoutingNoCandidateOutcomes) {
		return fmt.Errorf("when_no_candidate %q is not one of %v: say what happens to a card no stage places", d.WhenNoCandidate, RoutingNoCandidateOutcomes)
	}
	names := map[string]int{}
	for index, stage := range d.Stages {
		where := fmt.Sprintf("stages[%d]", index)
		if stage.Name == "" || stage.Name != strings.TrimSpace(stage.Name) {
			return fmt.Errorf("%s name is required, with no surrounding whitespace: a decision names the stage that chose", where)
		}
		if earlier, repeated := names[stage.Name]; repeated {
			return fmt.Errorf("%s and stages[%d] are both named %q", where, earlier, stage.Name)
		}
		names[stage.Name] = index
		where = fmt.Sprintf("%s (%s)", where, stage.Name)
		if !knownRoutingValue(stage.Candidates.Source, RoutingCandidateSources) {
			return fmt.Errorf("%s candidates.source %q is not one of %v", where, stage.Candidates.Source, RoutingCandidateSources)
		}
		switch stage.Candidates.Source {
		case RoutingSourceDutyClaims:
			if stage.Candidates.PrincipalID != "" {
				return fmt.Errorf("%s draws from duty_claims, which names no principal: remove candidates.principal_id", where)
			}
		default:
			if stage.Candidates.PrincipalID == "" {
				return fmt.Errorf("%s candidates.principal_id is required for source %s", where, stage.Candidates.Source)
			}
		}
		if stage.RequireDuty == nil {
			return fmt.Errorf("%s require_duty is required: true or false, never assumed", where)
		}
		if stage.RequireAvailable == nil {
			return fmt.Errorf("%s require_available is required: true or false, never assumed", where)
		}
		if stage.Candidates.Source == RoutingSourceDutyClaims && !*stage.RequireDuty {
			return fmt.Errorf("%s draws from duty_claims, so require_duty must be true", where)
		}
		if !knownRoutingValue(stage.Strategy, RoutingStrategies) {
			return fmt.Errorf("%s strategy %q is not one of %v", where, stage.Strategy, RoutingStrategies)
		}
		if stage.Strategy == RoutingStrategyWeighted {
			if len(stage.Weights) == 0 {
				return fmt.Errorf("%s strategy weighted needs weights: principal id to a whole number of at least 1", where)
			}
			if len(stage.Weights) > MaximumRoutingStageWeights {
				return fmt.Errorf("%s carries at most %d weights, got %d", where, MaximumRoutingStageWeights, len(stage.Weights))
			}
			for principalID, weight := range stage.Weights {
				if principalID == "" {
					return fmt.Errorf("%s has a weight with no principal id", where)
				}
				if weight < 1 || weight > 1000 {
					return fmt.Errorf("%s weight of %s must be between 1 and 1000, got %d", where, principalID, weight)
				}
			}
		} else if len(stage.Weights) > 0 {
			return fmt.Errorf("%s carries weights but its strategy is %s: weights belong to strategy weighted", where, stage.Strategy)
		}
		seenTags := map[string]bool{}
		for _, tag := range stage.RequireTags {
			if tag == "" || tag != strings.TrimSpace(tag) {
				return fmt.Errorf("%s require_tags holds %q, which is empty or has surrounding whitespace: send the tag exactly as cards carry it", where, tag)
			}
			if seenTags[tag] {
				return fmt.Errorf("%s names tag %q twice", where, tag)
			}
			seenTags[tag] = true
		}
	}
	return nil
}

func knownRoutingValue[T comparable](value T, vocabulary []T) bool {
	for _, known := range vocabulary {
		if value == known {
			return true
		}
	}
	return false
}

// PrincipalIDs is every principal a definition names, each once, sorted: the
// ids the API checks with principal-store before it stores a revision.
func (d *RoutingPolicyDefinition) PrincipalIDs() []string {
	seen := map[string]bool{}
	for _, stage := range d.Stages {
		if stage.Candidates.PrincipalID != "" {
			seen[stage.Candidates.PrincipalID] = true
		}
		for principalID := range stage.Weights {
			seen[principalID] = true
		}
	}
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// RoutingPolicyRevision is one stored version of a board's policy.
type RoutingPolicyRevision struct {
	ID         string                  `json:"id"`
	PolicyID   string                  `json:"policy_id"`
	BoardID    string                  `json:"board_id"`
	Revision   int64                   `json:"revision"`
	Definition RoutingPolicyDefinition `json:"definition"`
	CreatedBy  string                  `json:"created_by,omitempty"`
	CreatedAt  time.Time               `json:"created_at"`
}

// RoutingPolicyActivation is one switch of a policy: a revision turned on,
// or, with no revision, the policy turned off.
type RoutingPolicyActivation struct {
	// Sequence orders a policy's activations and is the version a change
	// must name (If-Match: "routing-activation-<sequence>").
	Sequence int64 `json:"sequence"`
	// RevisionID and Revision are absent when this switched the policy off.
	RevisionID  string    `json:"revision_id,omitempty"`
	Revision    int64     `json:"revision,omitempty"`
	ActivatedBy string    `json:"activated_by"`
	Note        string    `json:"note,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// RoutingPolicy is a board's policy and what it does now.
type RoutingPolicy struct {
	ID        string    `json:"id"`
	BoardID   string    `json:"board_id"`
	CreatedBy string    `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	// LatestRevision is the highest revision number written.
	LatestRevision int64 `json:"latest_revision"`
	// ActiveRevision is the revision that routes now; absent when the policy
	// was never activated or was switched off.
	ActiveRevision *RoutingPolicyRevision `json:"active_revision,omitempty"`
	// LastActivation is the newest switch, on or off; absent when there has
	// been none.
	LastActivation *RoutingPolicyActivation `json:"last_activation,omitempty"`
	// ActivationSequence is LastActivation's sequence, 0 when there is none.
	ActivationSequence int64 `json:"activation_sequence"`
}

// BoardRouting is what GET /boards/{id}/routing answers.
type BoardRouting struct {
	BoardID string `json:"board_id"`
	// Enabled is the server's own switch (issues.support_routing.enabled).
	// Off, the routes of duty and routing answer 503 and no board routes.
	Enabled bool `json:"enabled"`
	// Policy is absent for a board that has none.
	Policy *RoutingPolicy `json:"policy,omitempty"`
	// Routes says whether a card arriving on this board is routed by the
	// policy now: the switch is on and a revision is active.
	Routes bool `json:"routes"`
}

// CreateRoutingPolicyRevisionRequest writes a new revision. It activates
// nothing.
type CreateRoutingPolicyRevisionRequest struct {
	Definition RoutingPolicyDefinition `json:"definition"`
}

// ActivateRoutingPolicyRequest turns a revision on.
type ActivateRoutingPolicyRequest struct {
	Revision int64  `json:"revision"`
	Note     string `json:"note,omitempty"`
}

// DeactivateRoutingPolicyRequest turns the policy off.
type DeactivateRoutingPolicyRequest struct {
	Note string `json:"note,omitempty"`
}

// ============================ Routing decisions ============================

// RoutingTriggerKind is what caused a decision.
type RoutingTriggerKind string

const (
	// RoutingTriggerCardArrival: a card was created on or attached to the
	// board. The trigger reference is that card event's id.
	RoutingTriggerCardArrival RoutingTriggerKind = "card_arrival"
	// RoutingTriggerManualRequest: someone asked for the card to be routed.
	// The trigger reference is the idempotency key they sent.
	RoutingTriggerManualRequest RoutingTriggerKind = "manual_request"
	// RoutingTriggerHoldReevaluation: a held card was looked at again. The
	// trigger reference is the hold's id, a colon, and what woke it: a duty
	// claim's id, a policy revision's id, or a request's idempotency key.
	RoutingTriggerHoldReevaluation RoutingTriggerKind = "hold_reevaluation"
	// RoutingTriggerCardUnheld: a person released a card they had parked,
	// which routing had left alone while it was parked. The trigger
	// reference is the card_unheld event's id.
	RoutingTriggerCardUnheld RoutingTriggerKind = "card_unheld"
)

// RoutingTriggerKinds is the served vocabulary.
var RoutingTriggerKinds = []RoutingTriggerKind{RoutingTriggerCardArrival, RoutingTriggerManualRequest, RoutingTriggerHoldReevaluation, RoutingTriggerCardUnheld}

// RoutingOutcome is what a decision did.
type RoutingOutcome string

const (
	// RoutingOutcomeAssigned: the chosen person was put on the card.
	RoutingOutcomeAssigned RoutingOutcome = "assigned"
	// RoutingOutcomeHeld: no stage found anyone and the policy holds; the
	// card has an open routing hold.
	RoutingOutcomeHeld RoutingOutcome = "held"
	// RoutingOutcomeLeftUnassigned: no stage found anyone and the policy
	// leaves such a card alone.
	RoutingOutcomeLeftUnassigned RoutingOutcome = "left_unassigned"
	// RoutingOutcomeAlreadyAssigned: someone was on the card, so routing did
	// nothing. Routing fills a blank and never replaces a person's choice.
	RoutingOutcomeAlreadyAssigned RoutingOutcome = "already_assigned"
	// RoutingOutcomeAssignmentChanged: the card's assignments changed
	// between the read the decision was made on and its write. Nothing was
	// written.
	RoutingOutcomeAssignmentChanged RoutingOutcome = "assignment_changed"
	// RoutingOutcomeSourceUnavailable: an owner a stage needed could not
	// answer. Nothing was done, and no later stage was tried in its place.
	RoutingOutcomeSourceUnavailable RoutingOutcome = "source_unavailable"
	// RoutingOutcomeRefusedAuthority: whoever activated the revision no
	// longer administers the board. Nothing was done.
	RoutingOutcomeRefusedAuthority RoutingOutcome = "refused_authority"
	// RoutingOutcomeCardNotRoutable: the card is not one routing may act on
	// now; not_routable_reason says why.
	RoutingOutcomeCardNotRoutable RoutingOutcome = "card_not_routable"
	// RoutingOutcomeHoldAlreadyClosed: the hold a reevaluation was for had
	// been closed by the time it wrote. Nothing was done.
	RoutingOutcomeHoldAlreadyClosed RoutingOutcome = "hold_already_closed"
)

// RoutingOutcomes is the served vocabulary.
var RoutingOutcomes = []RoutingOutcome{
	RoutingOutcomeAssigned, RoutingOutcomeHeld, RoutingOutcomeLeftUnassigned, RoutingOutcomeAlreadyAssigned,
	RoutingOutcomeAssignmentChanged, RoutingOutcomeSourceUnavailable, RoutingOutcomeRefusedAuthority,
	RoutingOutcomeCardNotRoutable, RoutingOutcomeHoldAlreadyClosed,
}

// RoutingNotRoutableReason says why routing may not act on a card.
type RoutingNotRoutableReason string

const (
	// RoutingCardLeftBoard: the card no longer sits on the board.
	RoutingCardLeftBoard RoutingNotRoutableReason = "card_left_board"
	// RoutingCardFinished: the card sits in a column that stops the clock.
	RoutingCardFinished RoutingNotRoutableReason = "card_finished"
	// RoutingCardOnHold: a person has parked the card (its own hold), and
	// unattended work leaves a parked card alone.
	RoutingCardOnHold RoutingNotRoutableReason = "card_on_hold"
)

// RoutingNotRoutableReasons is the served vocabulary.
var RoutingNotRoutableReasons = []RoutingNotRoutableReason{RoutingCardLeftBoard, RoutingCardFinished, RoutingCardOnHold}

// RoutingExclusionReason is why a stage dropped one candidate.
type RoutingExclusionReason string

const (
	RoutingExcludedPrincipalNotFound RoutingExclusionReason = "principal_not_found"
	RoutingExcludedPrincipalDisabled RoutingExclusionReason = "principal_disabled"
	// RoutingExcludedNotAPerson: a group, contact, service or peer.
	RoutingExcludedNotAPerson RoutingExclusionReason = "not_a_person"
	// RoutingExcludedNoBoardAccess: the person may not edit the board now.
	RoutingExcludedNoBoardAccess RoutingExclusionReason = "no_board_access"
	// RoutingExcludedNotOnDuty: no open duty claim on this board.
	RoutingExcludedNotOnDuty RoutingExclusionReason = "not_on_duty"
	// RoutingExcludedDutyExpired: an open claim past the heartbeat time.
	RoutingExcludedDutyExpired RoutingExclusionReason = "duty_expired"
	// RoutingExcludedDutyNotEnabled: the board's duty is off, so nobody is
	// on duty there. A stage that requires duty keeps nobody; it never
	// keeps everybody.
	RoutingExcludedDutyNotEnabled RoutingExclusionReason = "duty_not_enabled"
	// The three reasons principal-store gives for "not available now".
	RoutingExcludedOffHours   RoutingExclusionReason = "off_hours"
	RoutingExcludedTimeOff    RoutingExclusionReason = "time_off"
	RoutingExcludedNoSchedule RoutingExclusionReason = "no_schedule"
	// RoutingExcludedNotWeighted: a weighted stage names no weight for them.
	RoutingExcludedNotWeighted RoutingExclusionReason = "not_weighted"
)

// RoutingExclusionReasons is the served vocabulary.
var RoutingExclusionReasons = []RoutingExclusionReason{
	RoutingExcludedPrincipalNotFound, RoutingExcludedPrincipalDisabled, RoutingExcludedNotAPerson,
	RoutingExcludedNoBoardAccess, RoutingExcludedNotOnDuty, RoutingExcludedDutyExpired,
	RoutingExcludedDutyNotEnabled, RoutingExcludedOffHours, RoutingExcludedTimeOff,
	RoutingExcludedNoSchedule, RoutingExcludedNotWeighted,
}

// RoutingStageSkipTagsNotMatched is the one reason a whole stage is skipped:
// the card does not carry every tag the stage requires.
const RoutingStageSkipTagsNotMatched = "tags_not_matched"

// RoutingCandidate is one person a stage looked at, with every figure the
// stage weighed, so the decision can be explained from its own row.
type RoutingCandidate struct {
	PrincipalID string `json:"principal_id"`
	// ExcludedReason is empty for a candidate the stage kept.
	ExcludedReason RoutingExclusionReason `json:"excluded_reason,omitempty"`
	DutyClaimID    string                 `json:"duty_claim_id,omitempty"`
	// The figures below are set only for a kept candidate, and only those
	// the stage's strategy reads.
	OpenCards          *int       `json:"open_cards,omitempty"`
	NewestAssignmentAt *time.Time `json:"newest_assignment_at,omitempty"`
	Weight             *int64     `json:"weight,omitempty"`
	RoutedCount        *int64     `json:"routed_count,omitempty"`
	// Rank orders the kept candidates; 1 is the one chosen.
	Rank int `json:"rank,omitempty"`
}

// RoutingStageEvaluation is what one stage found.
type RoutingStageEvaluation struct {
	Index             int                    `json:"index"`
	Name              string                 `json:"name"`
	Source            RoutingCandidateSource `json:"source"`
	SourcePrincipalID string                 `json:"source_principal_id,omitempty"`
	RequireDuty       bool                   `json:"require_duty"`
	RequireAvailable  bool                   `json:"require_available"`
	Strategy          RoutingStrategy        `json:"strategy"`
	// SkippedReason is set when the stage did not apply to this card.
	SkippedReason     string             `json:"skipped_reason,omitempty"`
	Candidates        []RoutingCandidate `json:"candidates"`
	ChosenPrincipalID string             `json:"chosen_principal_id,omitempty"`
}

// RoutingSourceUnavailable names the owner that could not answer.
type RoutingSourceUnavailable struct {
	StageIndex int    `json:"stage_index"`
	StageName  string `json:"stage_name"`
	Asked      string `json:"asked"`
	Error      string `json:"error"`
}

// RoutingAuthority is the check of whose authority a decision ran under.
type RoutingAuthority struct {
	// PrincipalID is who activated the revision.
	PrincipalID string `json:"principal_id"`
	Holds       bool   `json:"holds"`
	// Reason says why not, when Holds is false.
	Reason string `json:"reason,omitempty"`
}

// RoutingEvaluation is everything a decision read and weighed.
type RoutingEvaluation struct {
	EvaluatedAt time.Time `json:"evaluated_at"`
	CardTags    []string  `json:"card_tags"`
	// CardContentVersion is the card's updated_at when its tags were read.
	CardContentVersion string `json:"card_content_version,omitempty"`
	// DutySettingsRevision and HeartbeatTTLSeconds are the board's duty
	// settings the evaluation read; revision 0 means the board had none.
	DutySettingsRevision int64                     `json:"duty_settings_revision"`
	DutyEnabled          bool                      `json:"duty_enabled"`
	HeartbeatTTLSeconds  int64                     `json:"heartbeat_ttl_seconds,omitempty"`
	Authority            *RoutingAuthority         `json:"authority,omitempty"`
	Stages               []RoutingStageEvaluation  `json:"stages"`
	ChosenPrincipalID    string                    `json:"chosen_principal_id,omitempty"`
	ChosenStageName      string                    `json:"chosen_stage_name,omitempty"`
	SourceUnavailable    *RoutingSourceUnavailable `json:"source_unavailable,omitempty"`
}

// RoutingDecision is one decision, as stored.
type RoutingDecision struct {
	ID               string             `json:"id"`
	CardID           string             `json:"card_id"`
	BoardID          string             `json:"board_id"`
	PolicyID         string             `json:"policy_id"`
	PolicyRevisionID string             `json:"policy_revision_id"`
	PolicyRevision   int64              `json:"policy_revision"`
	TriggerKind      RoutingTriggerKind `json:"trigger_kind"`
	TriggerRef       string             `json:"trigger_ref"`
	// CardEventID is the arrival event, for a card_arrival decision.
	CardEventID       string                   `json:"card_event_id,omitempty"`
	RequestedBy       string                   `json:"requested_by,omitempty"`
	Outcome           RoutingOutcome           `json:"outcome"`
	NotRoutableReason RoutingNotRoutableReason `json:"not_routable_reason,omitempty"`
	ChosenPrincipalID string                   `json:"chosen_principal_id,omitempty"`
	// HoldID is the hold this decision opened, kept open or closed.
	HoldID string `json:"hold_id,omitempty"`
	// ReevaluatesDecisionID is the decision that opened the hold a
	// reevaluation was for.
	ReevaluatesDecisionID string            `json:"reevaluates_decision_id,omitempty"`
	Evaluation            RoutingEvaluation `json:"evaluation"`
	// AssignmentsVersion is the version of the card's assignments the
	// decision was made on (the ETag of GET /cards/{id}/assignments).
	AssignmentsVersion string `json:"assignments_version,omitempty"`
	// Effect is the assignment row the decision wrote, as stored.
	Effect    json.RawMessage `json:"effect,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
}

// RoutingDecisionResult is a decision with whether this request made it.
type RoutingDecisionResult struct {
	Decision RoutingDecision `json:"decision"`
	// Replayed is true when the same cause under the same revision had
	// already been decided: this is that first decision, and nothing new
	// was written.
	Replayed bool `json:"replayed"`
}

// RoutingHoldCloseReason is why a hold closed.
type RoutingHoldCloseReason string

const (
	// RoutingHoldClosedAssigned: a later decision assigned the card.
	RoutingHoldClosedAssigned RoutingHoldCloseReason = "assigned"
	// RoutingHoldClosedAssignedOutsideRouting: someone was put on the card by
	// anything but a routing decision: a person, or a board's own arrival
	// rule. Whoever is on a card is never replaced by a hold waking later.
	RoutingHoldClosedAssignedOutsideRouting RoutingHoldCloseReason = "assigned_outside_routing"
	// RoutingHoldClosedPolicyLeavesUnassigned: the revision that looked
	// again leaves a card with no candidate alone.
	RoutingHoldClosedPolicyLeavesUnassigned RoutingHoldCloseReason = "policy_leaves_unassigned"
	// RoutingHoldClosedCardLeftBoard and RoutingHoldClosedCardFinished: the
	// card is no longer waiting for anyone here. Written as the same strings
	// as RoutingCardLeftBoard and RoutingCardFinished rather than converted
	// from them, for tygo (see RoutingStrategyLeastOpenCards).
	RoutingHoldClosedCardLeftBoard RoutingHoldCloseReason = "card_left_board"
	RoutingHoldClosedCardFinished  RoutingHoldCloseReason = "card_finished"
	// RoutingHoldClosedCancelled: an administrator of the board closed it.
	RoutingHoldClosedCancelled RoutingHoldCloseReason = "cancelled"
)

// RoutingHoldCloseReasons is the served vocabulary.
var RoutingHoldCloseReasons = []RoutingHoldCloseReason{
	RoutingHoldClosedAssigned, RoutingHoldClosedAssignedOutsideRouting, RoutingHoldClosedPolicyLeavesUnassigned,
	RoutingHoldClosedCardLeftBoard, RoutingHoldClosedCardFinished, RoutingHoldClosedCancelled,
}

// RoutingHold is a card waiting on a board for someone to take it.
type RoutingHold struct {
	ID                 string                 `json:"id"`
	CardID             string                 `json:"card_id"`
	BoardID            string                 `json:"board_id"`
	OpenedByDecisionID string                 `json:"opened_by_decision_id"`
	OpenedAt           time.Time              `json:"opened_at"`
	ClosedAt           *time.Time             `json:"closed_at,omitempty"`
	CloseReason        RoutingHoldCloseReason `json:"close_reason,omitempty"`
	ClosedByDecisionID string                 `json:"closed_by_decision_id,omitempty"`
	// ClosedBy is the person whose assignment or cancellation closed it.
	ClosedBy string `json:"closed_by,omitempty"`
}

// The card events routing writes beside the assigned event.
const (
	// EventRoutingHeld: routing found nobody and opened a hold.
	EventRoutingHeld EventKind = "routing_held"
	// EventRoutingHoldClosed: a hold closed without an assignment by routing.
	EventRoutingHoldClosed EventKind = "routing_hold_closed"
)

// RoutingEventDetail is the detail of every card event routing writes, the
// assigned event included. Source is always "routing", which is how a reader
// tells a route from a person's own assignment.
type RoutingEventDetail struct {
	Source            string `json:"source"`
	PrincipalID       string `json:"principal_id,omitempty"`
	RoutingDecisionID string `json:"routing_decision_id"`
	PolicyRevisionID  string `json:"policy_revision_id"`
	RoutingHoldID     string `json:"routing_hold_id,omitempty"`
	Reason            string `json:"reason,omitempty"`
}

// RoutingEventSource is RoutingEventDetail.Source.
const RoutingEventSource = "routing"

// SimulateRoutingRequest asks what a revision would decide. Give card_id to
// read a card's tags, or tags to try a card that does not exist. Revision 0
// means the active one.
type SimulateRoutingRequest struct {
	Revision int64    `json:"revision,omitempty"`
	CardID   string   `json:"card_id,omitempty"`
	Tags     []string `json:"tags,omitempty"`
}

// RoutingSimulation is what a revision would decide now. Nothing is stored
// and nothing is changed, and it is not permission for anything.
type RoutingSimulation struct {
	BoardID          string            `json:"board_id"`
	PolicyRevisionID string            `json:"policy_revision_id"`
	PolicyRevision   int64             `json:"policy_revision"`
	WouldOutcome     RoutingOutcome    `json:"would_outcome"`
	Evaluation       RoutingEvaluation `json:"evaluation"`
}

// EvaluateCardRoutingRequest asks for one card to be routed on one board.
type EvaluateCardRoutingRequest struct {
	BoardID string `json:"board_id"`
	// IdempotencyKey names this request: sending it again answers the first
	// decision and routes nothing a second time.
	IdempotencyKey string `json:"idempotency_key"`
}

// The most characters an idempotency key may hold.
const MaximumRoutingIdempotencyKeyLength = 200

func validateRoutingIdempotencyKey(key string) error {
	if key == "" || key != strings.TrimSpace(key) {
		return fmt.Errorf("idempotency_key is required, with no surrounding whitespace")
	}
	if len(key) > MaximumRoutingIdempotencyKeyLength {
		return fmt.Errorf("idempotency_key holds at most %d characters", MaximumRoutingIdempotencyKeyLength)
	}
	return nil
}

func (r *EvaluateCardRoutingRequest) Validate() error {
	if r.BoardID == "" {
		return fmt.Errorf("board_id is required: a card is routed on one board")
	}
	return validateRoutingIdempotencyKey(r.IdempotencyKey)
}

// ReevaluateRoutingHoldsRequest asks for every open hold of a board to be
// looked at again.
type ReevaluateRoutingHoldsRequest struct {
	IdempotencyKey string `json:"idempotency_key"`
}

func (r *ReevaluateRoutingHoldsRequest) Validate() error {
	return validateRoutingIdempotencyKey(r.IdempotencyKey)
}

// RoutingHoldsReevaluation is what a look at a board's open holds did.
type RoutingHoldsReevaluation struct {
	BoardID string `json:"board_id"`
	// WokenBy is what caused the look: a duty claim's id, a policy
	// revision's id, or a request's idempotency key.
	WokenBy   string                  `json:"woken_by"`
	Decisions []RoutingDecisionResult `json:"decisions"`
	// Remaining is how many open holds were not reached: one look takes at
	// most MaximumRoutingHoldsPerReevaluation, oldest first.
	Remaining int `json:"remaining"`
}

// MaximumRoutingHoldsPerReevaluation bounds one look at a board's holds.
const MaximumRoutingHoldsPerReevaluation = 100

// CloseRoutingHoldRequest is an administrator closing a hold by hand.
type CloseRoutingHoldRequest struct {
	Note string `json:"note,omitempty"`
}

// CardRouting is a card's routing on one board: its open hold, if any, and
// its decisions, newest first.
type CardRouting struct {
	CardID    string            `json:"card_id"`
	BoardID   string            `json:"board_id"`
	OpenHold  *RoutingHold      `json:"open_hold,omitempty"`
	Decisions []RoutingDecision `json:"decisions"`
}

// RoutingVocabulary is every list a client of duty and routing would
// otherwise copy.
type RoutingVocabulary struct {
	CandidateSources           []RoutingCandidateSource    `json:"candidate_sources"`
	Strategies                 []RoutingStrategy           `json:"strategies"`
	WhenNoCandidate            []RoutingNoCandidateOutcome `json:"when_no_candidate"`
	TriggerKinds               []RoutingTriggerKind        `json:"trigger_kinds"`
	Outcomes                   []RoutingOutcome            `json:"outcomes"`
	NotRoutableReasons         []RoutingNotRoutableReason  `json:"not_routable_reasons"`
	ExclusionReasons           []RoutingExclusionReason    `json:"exclusion_reasons"`
	HoldCloseReasons           []RoutingHoldCloseReason    `json:"hold_close_reasons"`
	DutyClaimStates            []DutyClaimState            `json:"duty_claim_states"`
	DutyClaimEndReasons        []DutyClaimEndReason        `json:"duty_claim_end_reasons"`
	MinimumHeartbeatTTLSeconds int64                       `json:"minimum_heartbeat_ttl_seconds"`
	MaximumHeartbeatTTLSeconds int64                       `json:"maximum_heartbeat_ttl_seconds"`
}

// TheRoutingVocabulary is the served vocabulary.
func TheRoutingVocabulary() RoutingVocabulary {
	return RoutingVocabulary{
		CandidateSources: RoutingCandidateSources, Strategies: RoutingStrategies, WhenNoCandidate: RoutingNoCandidateOutcomes,
		TriggerKinds: RoutingTriggerKinds, Outcomes: RoutingOutcomes, NotRoutableReasons: RoutingNotRoutableReasons,
		ExclusionReasons: RoutingExclusionReasons, HoldCloseReasons: RoutingHoldCloseReasons,
		DutyClaimStates: DutyClaimStates, DutyClaimEndReasons: DutyClaimEndReasons,
		MinimumHeartbeatTTLSeconds: MinimumDutyHeartbeatTTLSeconds, MaximumHeartbeatTTLSeconds: MaximumDutyHeartbeatTTLSeconds,
	}
}
