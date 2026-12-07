package api

import (
	"cmp"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/db"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/issuecontent"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/principalstore"
)

// Support duty, staged routing and routing holds: the switch, the evaluation
// and the one function that routes a card. The routes are in duty.go and
// routing_routes.go.
//
// Three things must each say yes before a card is routed, and each is off
// until someone turns it on:
//
//  1. The server's switch (SupportRouting.Enabled). Off, every duty and
//     routing route answers 503 and a card arriving on any board gets what it
//     got before: the tag rule, the assignment pool, the default.
//  2. The board's policy: an administrator of the board activated one of its
//     revisions. A board with no active revision is not routed.
//  3. Each stage's own requirements, stated in the revision. Nothing is
//     assumed: a stage that needs duty says so, and on a board whose duty is
//     off it finds nobody rather than everybody.
//
// An owner that cannot answer (principal-store, grant-store, the card's
// content) stops the evaluation with source_unavailable. A later stage is
// never tried in place of one that could not be read: that would hand a card
// to the fallback group because the first group could not be listed.

// SupportRouting is the server's switch for duty and routing.
type SupportRouting struct {
	// Enabled is read on every request, so the switch takes effect at once.
	Enabled func() bool
	// SettingName is what an administrator turns on, named in the refusal.
	SettingName string
}

// SetSupportRouting gives the API the server's switch. Until it is called
// duty and routing are off.
func (a *API) SetSupportRouting(supportRouting SupportRouting) {
	if supportRouting.Enabled == nil {
		panic("issues: SetSupportRouting needs Enabled; leave it uncalled to keep duty and routing off")
	}
	a.supportRouting = &supportRouting
}

// SetClock replaces the clock duty and routing read. A claim counts by the
// time since its last heartbeat, so a test moves the clock instead of
// sleeping.
func (a *API) SetClock(now func() time.Time) { a.now = now }

func (a *API) clock() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

func (a *API) supportRoutingEnabled() bool {
	return a.supportRouting != nil && a.supportRouting.Enabled()
}

func writeCoded(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"code": code, "error": message})
}

// requireSupportRouting answers 503 when the server's switch is off.
func (a *API) requireSupportRouting(w http.ResponseWriter) bool {
	if a.supportRoutingEnabled() {
		return true
	}
	setting := "the server's support routing setting"
	if a.supportRouting != nil && a.supportRouting.SettingName != "" {
		setting = a.supportRouting.SettingName
	}
	writeCoded(w, http.StatusServiceUnavailable, "support_routing_off",
		"support duty and routing are off on this server; an administrator turns on "+setting)
	return false
}

// exclusionFromBoard says why a principal may not be given this board's
// tickets now, or "" when they may: they must exist, be enabled, be a person,
// and be able to edit the board. An owner that cannot answer is an error,
// never a reason: not knowing is not the same as no.
func (a *API) exclusionFromBoard(principalID, boardID string) (model.RoutingExclusionReason, error) {
	principal, err := a.principals.Get(principalID)
	if errors.Is(err, principalstore.ErrNotFound) {
		return model.RoutingExcludedPrincipalNotFound, nil
	}
	if err != nil {
		return "", fmt.Errorf("principal-store could not say who %s is: %w", principalID, err)
	}
	switch {
	case principal.Disabled():
		return model.RoutingExcludedPrincipalDisabled, nil
	case principal.Kind != principalstore.KindHuman:
		return model.RoutingExcludedNotAPerson, nil
	}
	access, administrator, refusal := a.boardAccessOfPrincipal(principalID)
	switch {
	case refusal != nil && refusal.Status == http.StatusBadGateway:
		return "", errors.New(refusal.Message)
	case refusal != nil:
		// principal-store answered above, so this is grant-store not knowing
		// the principal.
		return model.RoutingExcludedPrincipalNotFound, nil
	case administrator:
		return "", nil
	case access.LevelOn(boardID) < BoardAccessEdit:
		return model.RoutingExcludedNoBoardAccess, nil
	}
	return "", nil
}

// ============================ Evaluation ============================

func hasEveryTag(cardTags, required []string) bool {
	for _, tag := range required {
		if !slices.Contains(cardTags, tag) {
			return false
		}
	}
	return true
}

var exclusionOfAvailabilityReason = map[string]model.RoutingExclusionReason{
	principalstore.AvailabilityReasonOffHours:   model.RoutingExcludedOffHours,
	principalstore.AvailabilityReasonTimeOff:    model.RoutingExcludedTimeOff,
	principalstore.AvailabilityReasonNoSchedule: model.RoutingExcludedNoSchedule,
	principalstore.AvailabilityReasonDisabled:   model.RoutingExcludedPrincipalDisabled,
}

// evaluateRoutingStages runs a revision's stages for a card carrying tags on
// the board at the moment at, writing what each stage found into evaluation.
// It answers assigned (evaluation.ChosenPrincipalID names who), held or
// left_unassigned (no stage found anyone, by the revision's own rule), or
// source_unavailable. The error is this store's own failure.
func (a *API) evaluateRoutingStages(boardID string, revision *model.RoutingPolicyRevision, tags []string, at time.Time, evaluation *model.RoutingEvaluation) (model.RoutingOutcome, error) {
	settings, err := a.store.DutySettingsOfBoard(boardID)
	if err != nil {
		return "", err
	}
	if settings != nil {
		evaluation.DutySettingsRevision, evaluation.DutyEnabled, evaluation.HeartbeatTTLSeconds = settings.Revision, settings.Enabled, settings.HeartbeatTTLSeconds
	}
	openClaims, err := a.store.OpenDutyClaimsOfBoard(boardID)
	if err != nil {
		return "", err
	}
	openClaimOf := map[string]model.DutyClaim{}
	for _, claim := range openClaims {
		openClaimOf[claim.PrincipalID] = claim
	}
	load, err := a.assignmentLoadOnBoard(boardID)
	if err != nil {
		return "", err
	}
	var routedCounts map[string]int64

	for index, stage := range revision.Definition.Stages {
		found := model.RoutingStageEvaluation{
			Index: index, Name: stage.Name, Source: stage.Candidates.Source, SourcePrincipalID: stage.Candidates.PrincipalID,
			RequireDuty: *stage.RequireDuty, RequireAvailable: *stage.RequireAvailable, Strategy: stage.Strategy,
			Candidates: []model.RoutingCandidate{},
		}
		unavailable := func(asked string, err error) (model.RoutingOutcome, error) {
			evaluation.Stages = append(evaluation.Stages, found)
			evaluation.SourceUnavailable = &model.RoutingSourceUnavailable{StageIndex: index, StageName: stage.Name, Asked: asked, Error: err.Error()}
			return model.RoutingOutcomeSourceUnavailable, nil
		}
		if !hasEveryTag(tags, stage.RequireTags) {
			found.SkippedReason = model.RoutingStageSkipTagsNotMatched
			evaluation.Stages = append(evaluation.Stages, found)
			continue
		}

		var candidateIDs []string
		switch stage.Candidates.Source {
		case model.RoutingSourceDutyClaims:
			for _, claim := range openClaims {
				candidateIDs = append(candidateIDs, claim.PrincipalID)
			}
		case model.RoutingSourceGroup:
			members, err := a.principals.ListMembers(stage.Candidates.PrincipalID)
			if err != nil {
				return unavailable("the members of "+stage.Candidates.PrincipalID, err)
			}
			for _, member := range members {
				candidateIDs = append(candidateIDs, member.ID)
			}
		case model.RoutingSourcePrincipal:
			candidateIDs = []string{stage.Candidates.PrincipalID}
		default:
			return "", fmt.Errorf("%s stage %q draws from %q, which this store does not run", revision.ID, stage.Name, stage.Candidates.Source)
		}
		slices.Sort(candidateIDs)
		candidateIDs = slices.Compact(candidateIDs)

		if stage.Strategy == model.RoutingStrategyWeighted && routedCounts == nil {
			if routedCounts, err = a.store.RoutedCountsOfRevision(revision.ID); err != nil {
				return "", err
			}
		}
		kept := []string{}
		candidateOf := map[string]*model.RoutingCandidate{}
		for _, principalID := range candidateIDs {
			candidate := &model.RoutingCandidate{PrincipalID: principalID}
			candidateOf[principalID] = candidate
			reason, err := a.exclusionFromBoard(principalID, boardID)
			if err != nil {
				return unavailable("whether "+principalID+" may take this board's cards", err)
			}
			if reason == "" && *stage.RequireDuty {
				claim, claimed := openClaimOf[principalID]
				if claimed {
					candidate.DutyClaimID = claim.ID
				}
				switch {
				case settings == nil || !settings.Enabled:
					reason = model.RoutingExcludedDutyNotEnabled
				case !claimed:
					reason = model.RoutingExcludedNotOnDuty
				case claim.ExpiredAt(at, settings.HeartbeatTTLSeconds):
					reason = model.RoutingExcludedDutyExpired
				}
			}
			if reason == "" && *stage.RequireAvailable {
				answer, err := a.principals.Availability(principalID, at)
				if err != nil {
					return unavailable("whether "+principalID+" is available", err)
				}
				if !answer.Available {
					known := false
					if reason, known = exclusionOfAvailabilityReason[answer.Reason]; !known {
						return unavailable("whether "+principalID+" is available",
							fmt.Errorf("principal-store says not available for reason %q, which this store does not know", answer.Reason))
					}
				}
			}
			if reason == "" && stage.Strategy == model.RoutingStrategyWeighted {
				weight, weighted := stage.Weights[principalID]
				if !weighted {
					reason = model.RoutingExcludedNotWeighted
				} else {
					candidate.Weight = &weight
				}
			}
			candidate.ExcludedReason = reason
			if reason != "" {
				continue
			}
			kept = append(kept, principalID)
			if newest, assignedHere := load.newestAssignment[principalID]; assignedHere {
				candidate.NewestAssignmentAt = &newest
			}
			switch stage.Strategy {
			case model.RoutingStrategyLeastOpenCards:
				openCards := load.openCards[principalID]
				candidate.OpenCards = &openCards
			case model.RoutingStrategyWeighted:
				routed := routedCounts[principalID]
				candidate.RoutedCount = &routed
			}
		}

		switch stage.Strategy {
		case model.RoutingStrategyLeastOpenCards:
			slices.SortFunc(kept, load.byLeastOpenCards)
		case model.RoutingStrategyRoundRobin:
			slices.SortFunc(kept, load.byRoundRobin)
		case model.RoutingStrategyWeighted:
			// Fewest cards routed per unit of weight first: left before
			// right when left's count over its weight is the smaller,
			// compared as whole numbers.
			slices.SortFunc(kept, func(left, right string) int {
				if c := cmp.Compare(routedCounts[left]*stage.Weights[right], routedCounts[right]*stage.Weights[left]); c != 0 {
					return c
				}
				return load.byRoundRobin(left, right)
			})
		default:
			return "", fmt.Errorf("%s stage %q has strategy %q, which this store does not run", revision.ID, stage.Name, stage.Strategy)
		}
		for rank, principalID := range kept {
			candidateOf[principalID].Rank = rank + 1
		}
		for _, principalID := range candidateIDs {
			found.Candidates = append(found.Candidates, *candidateOf[principalID])
		}
		if len(kept) > 0 {
			found.ChosenPrincipalID = kept[0]
			evaluation.Stages = append(evaluation.Stages, found)
			evaluation.ChosenPrincipalID, evaluation.ChosenStageName = kept[0], stage.Name
			return model.RoutingOutcomeAssigned, nil
		}
		evaluation.Stages = append(evaluation.Stages, found)
	}
	if revision.Definition.WhenNoCandidate == model.RoutingWhenNoCandidateHold {
		return model.RoutingOutcomeHeld, nil
	}
	return model.RoutingOutcomeLeftUnassigned, nil
}

// routingAuthority checks whose authority a decision runs under: the person
// who activated the revision must still exist, be enabled and administer the
// board. A policy does not outlive the standing of whoever switched it on.
func (a *API) routingAuthority(boardID, activatedBy string) (*model.RoutingAuthority, error) {
	authority := &model.RoutingAuthority{PrincipalID: activatedBy}
	principal, err := a.principals.Get(activatedBy)
	if errors.Is(err, principalstore.ErrNotFound) {
		authority.Reason = "the person who activated the policy no longer exists"
		return authority, nil
	}
	if err != nil {
		return nil, fmt.Errorf("principal-store could not say who %s is: %w", activatedBy, err)
	}
	if principal.Disabled() {
		authority.Reason = "the person who activated the policy is disabled"
		return authority, nil
	}
	access, administrator, refusal := a.boardAccessOfPrincipal(activatedBy)
	switch {
	case refusal != nil && refusal.Status == http.StatusBadGateway:
		return nil, errors.New(refusal.Message)
	case refusal != nil:
		authority.Reason = refusal.Message
	case administrator || access.LevelOn(boardID) >= BoardAccessAdminister:
		authority.Holds = true
	default:
		authority.Reason = "the person who activated the policy no longer administers the board"
	}
	return authority, nil
}

// ============================ Routing one card ============================

// errRoutingNotActive is routeCard's answer for a board that does not route:
// the server's switch is off, or no revision of its policy is active.
var errRoutingNotActive = errors.New("this board has no active routing policy")

// boardRoutes reports whether cards on the board are routed by a policy now,
// and the policy when they are.
func (a *API) boardRoutes(boardID string) (*model.RoutingPolicy, bool, error) {
	if !a.supportRoutingEnabled() {
		return nil, false, nil
	}
	policy, err := a.store.RoutingPolicyOfBoard(boardID)
	if err != nil {
		return nil, false, err
	}
	if policy == nil || policy.ActiveRevision == nil {
		return policy, false, nil
	}
	return policy, true, nil
}

// routingRequest is one cause for routing one card on one board.
type routingRequest struct {
	cardID, boardID string
	triggerKind     model.RoutingTriggerKind
	triggerRef      string
	cardEventID     string
	requestedBy     string
	// holdID is the hold a hold_reevaluation is for.
	holdID string
}

func (a *API) routingLockOfBoard(boardID string) *sync.Mutex {
	lock, _ := a.routingLocksByBoard.LoadOrStore(boardID, &sync.Mutex{})
	return lock.(*sync.Mutex)
}

// routeCard evaluates the board's active revision for one card and records
// the decision, with whatever it does. It is the only way routing changes a
// card.
//
// One card at a time is routed on a board: each evaluation weighs people by
// what the ones before it did, so two at once would both pick the same
// person. The lock is this process's own. What holds across processes and
// against a person's own edit is the store's check: the decision is written
// only if the card's assignments are still the ones this evaluation read.
func (a *API) routeCard(request routingRequest) (*db.AppliedRoutingDecision, error) {
	lock := a.routingLockOfBoard(request.boardID)
	lock.Lock()
	defer lock.Unlock()

	policy, routes, err := a.boardRoutes(request.boardID)
	if err != nil {
		return nil, err
	}
	if !routes {
		return nil, errRoutingNotActive
	}
	revision := policy.ActiveRevision
	first, err := a.store.RoutingDecisionForTrigger(request.cardID, request.boardID, request.triggerKind, request.triggerRef, revision.ID)
	if err != nil {
		return nil, err
	}
	if first != nil {
		return &db.AppliedRoutingDecision{Decision: *first, Replayed: true}, nil
	}

	at := a.clock()
	intent := db.RoutingDecisionIntent{
		CardID: request.cardID, BoardID: request.boardID, PolicyRevisionID: revision.ID,
		TriggerKind: request.triggerKind, TriggerRef: request.triggerRef, CardEventID: request.cardEventID,
		RequestedBy: request.requestedBy, HoldID: request.holdID, At: at,
		Evaluation: model.RoutingEvaluation{EvaluatedAt: at.UTC(), CardTags: []string{}, Stages: []model.RoutingStageEvaluation{}},
	}
	if intent.ClockState, err = a.clockStateCarriedForward(request.cardID); err != nil {
		return nil, err
	}
	assignments, err := a.store.ListCardAssignments(request.cardID)
	if err != nil {
		return nil, err
	}
	intent.AssignmentsVersion = db.AssignmentVersion(assignments)
	if err := a.proposeRouting(policy, &intent, len(assignments) > 0); err != nil {
		return nil, err
	}
	applied, err := a.store.ApplyRoutingDecision(intent)
	if err != nil {
		return nil, err
	}
	for _, event := range applied.Events {
		a.fireMessageTriggers(event)
	}
	return applied, nil
}

// proposeRouting fills in what the evaluation proposes for intent's card. The
// order is the order of what may be done without asking anyone: a card that
// is gone, finished or parked; a card someone is on; then the authority the
// policy runs under; and only then the stages.
func (a *API) proposeRouting(policy *model.RoutingPolicy, intent *db.RoutingDecisionIntent, someoneIsOnTheCard bool) error {
	notRoutable := func(reason model.RoutingNotRoutableReason) error {
		intent.Outcome, intent.NotRoutableReason = model.RoutingOutcomeCardNotRoutable, reason
		return nil
	}
	unavailable := func(asked string, err error) error {
		intent.Outcome = model.RoutingOutcomeSourceUnavailable
		intent.Evaluation.SourceUnavailable = &model.RoutingSourceUnavailable{StageIndex: -1, Asked: asked, Error: err.Error()}
		return nil
	}
	placement, err := a.store.GetPlacement(intent.CardID, intent.BoardID)
	if errors.Is(err, db.ErrNotFound) {
		return notRoutable(model.RoutingCardLeftBoard)
	}
	if err != nil {
		return err
	}
	column, err := a.store.GetColumn(placement.ColumnID)
	if err != nil {
		return err
	}
	if column.BudgetClockState != nil && *column.BudgetClockState == model.ClockStopped {
		return notRoutable(model.RoutingCardFinished)
	}
	item, err := a.issueContent.GetItem(intent.CardID)
	if err != nil {
		return unavailable("the content of card "+intent.CardID, err)
	}
	tags, err := tagsOfNoteboardItem(item)
	if err != nil {
		return unavailable("the tags of card "+intent.CardID, err)
	}
	intent.Evaluation.CardTags = tags
	intent.Evaluation.CardContentVersion, _ = item["updated_at"].(string)
	if itemIsHeld(item) {
		return notRoutable(model.RoutingCardOnHold)
	}
	if someoneIsOnTheCard {
		intent.Outcome = model.RoutingOutcomeAlreadyAssigned
		return nil
	}
	authority, err := a.routingAuthority(intent.BoardID, policy.LastActivation.ActivatedBy)
	if err != nil {
		return unavailable("whether "+policy.LastActivation.ActivatedBy+" still administers the board", err)
	}
	intent.Evaluation.Authority = authority
	if !authority.Holds {
		intent.Outcome = model.RoutingOutcomeRefusedAuthority
		return nil
	}
	outcome, err := a.evaluateRoutingStages(intent.BoardID, policy.ActiveRevision, tags, intent.At, &intent.Evaluation)
	if err != nil {
		return err
	}
	intent.Outcome, intent.ChosenPrincipalID = outcome, intent.Evaluation.ChosenPrincipalID
	return nil
}

// itemIsHeld reports whether a person has parked the card: its content
// carries held_at.
func itemIsHeld(item issuecontent.Item) bool {
	heldAt, present := item["held_at"]
	return present && heldAt != nil && heldAt != ""
}

// routeArrival routes a card that has just been created on or attached to a
// board, for the arrival event that recorded it. It answers false when the
// board stopped routing between the caller's check and now.
func (a *API) routeArrival(cardID, boardID, arrivalEventID, actor string) (bool, error) {
	_, err := a.routeCard(routingRequest{
		cardID: cardID, boardID: boardID, triggerKind: model.RoutingTriggerCardArrival,
		triggerRef: arrivalEventID, cardEventID: arrivalEventID, requestedBy: actor,
	})
	if errors.Is(err, errRoutingNotActive) {
		return false, nil
	}
	return err == nil, err
}

// routeUnheldCard routes a card a person has just released, on every board
// it sits on that routes: while it was parked routing left it alone, and
// nothing else would look at it again. The release has already happened, so a
// failure here is logged for the operator and does not fail it.
func (a *API) routeUnheldCard(cardID, unheldEventID, actor string) {
	if !a.supportRoutingEnabled() {
		return
	}
	boardIDs, err := a.boardIDsOfCard(cardID)
	if err != nil {
		log.Printf("[routing] ERROR card %s was released but its boards could not be read, so it was not routed: %v", cardID, err)
		return
	}
	for _, boardID := range boardIDs {
		_, err := a.routeCard(routingRequest{
			cardID: cardID, boardID: boardID, triggerKind: model.RoutingTriggerCardUnheld,
			triggerRef: unheldEventID, cardEventID: unheldEventID, requestedBy: actor,
		})
		if err != nil && !errors.Is(err, errRoutingNotActive) {
			log.Printf("[routing] ERROR card %s was released but could not be routed on board %s: %v", cardID, boardID, err)
		}
	}
}

// reevaluateRoutingHolds looks again at the board's open holds, oldest
// first, because wokenBy happened: someone went on duty, a revision was
// activated, the duty settings changed, or an administrator asked. Each look
// is a new decision whose cause is the hold and what woke it, so the same
// waking never decides one hold twice. A board that does not route answers
// with no decisions.
func (a *API) reevaluateRoutingHolds(boardID, wokenBy, requestedBy string) (*model.RoutingHoldsReevaluation, error) {
	result := &model.RoutingHoldsReevaluation{BoardID: boardID, WokenBy: wokenBy, Decisions: []model.RoutingDecisionResult{}}
	if _, routes, err := a.boardRoutes(boardID); err != nil || !routes {
		return result, err
	}
	open, err := a.store.CountOpenRoutingHoldsOfBoard(boardID)
	if err != nil {
		return nil, err
	}
	holds, err := a.store.ListRoutingHoldsOfBoard(boardID, true, model.MaximumRoutingHoldsPerReevaluation)
	if err != nil {
		return nil, err
	}
	result.Remaining = max(open-len(holds), 0)
	for _, hold := range holds {
		applied, err := a.routeCard(routingRequest{
			cardID: hold.CardID, boardID: boardID, triggerKind: model.RoutingTriggerHoldReevaluation,
			triggerRef: hold.ID + ":" + wokenBy, requestedBy: requestedBy, holdID: hold.ID,
		})
		if errors.Is(err, errRoutingNotActive) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("reevaluating %s: %w", hold.ID, err)
		}
		result.Decisions = append(result.Decisions, model.RoutingDecisionResult{Decision: applied.Decision, Replayed: applied.Replayed})
	}
	return result, nil
}

// wakeRoutingHolds is reevaluateRoutingHolds after a change that has already
// been made and answered for: a failure is logged for the operator and the
// holds stay open for the next waking.
func (a *API) wakeRoutingHolds(boardID, wokenBy, requestedBy string) {
	if _, err := a.reevaluateRoutingHolds(boardID, wokenBy, requestedBy); err != nil {
		log.Printf("[routing] ERROR the open holds of board %s were not all looked at again after %s: %v", boardID, wokenBy, err)
	}
}
