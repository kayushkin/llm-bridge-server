package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/boundedtext"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/db"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/principalstore"
)

// ============================ Routing ============================
//
//	/routing-vocabulary                        — GET
//	/boards/:id/routing                        — GET  the policy and whether it routes
//	/boards/:id/routing/revisions              — GET | POST a new revision (activates nothing)
//	/boards/:id/routing/revisions/:number      — GET
//	/boards/:id/routing/activate               — POST (a person; If-Match: "routing-activation-<sequence>")
//	/boards/:id/routing/deactivate             — POST (a person; the same If-Match)
//	/boards/:id/routing/simulate               — POST what a revision would decide; changes nothing
//	/boards/:id/routing/decisions              — GET  ?card_id=&before=&limit=
//	/boards/:id/routing/holds                  — GET  ?state=open|all&limit=
//	/boards/:id/routing/holds/reevaluate       — POST look at the open holds again
//	/boards/:id/routing/holds/:holdID/cancel   — POST
//	/routing-decisions/:id                     — GET
//	/cards/:id/routing?board_id=               — GET  the card's open hold and decisions there
//	/cards/:id/routing/evaluate                — POST route this card now

const routingActivationEntityTagPrefix = "routing-activation-"

// The default and the most rows one page of decisions, holds or ended claims
// answers.
const (
	defaultRoutingPageLimit = 50
	maximumRoutingPageLimit = 200
)

func routingPageLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	limit, err := optionalNonNegativeIntegerParameter(r, "limit")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return 0, false
	}
	switch {
	case limit == 0:
		return defaultRoutingPageLimit, true
	case limit > maximumRoutingPageLimit:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("limit is at most %d, got %d", maximumRoutingPageLimit, limit))
		return 0, false
	}
	return limit, true
}

func splitPathAfter(path, prefix string) []string {
	return strings.Split(strings.TrimPrefix(path, prefix), "/")
}

// routingActor names who made a change for the records of duty and routing:
// the calling principal, an administrator included, and for the internal
// service whatever ?actor= says.
func routingActor(r *http.Request) string {
	if principalID := callerPrincipalID(r); principalID != "" {
		return principalID
	}
	return actorFrom(r)
}

func (a *API) routingVocabulary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, model.TheRoutingVocabulary())
}

func (a *API) boardRoutingRoutes(w http.ResponseWriter, r *http.Request, boardID string, rest []string) {
	if _, err := a.store.GetBoard(boardID); err != nil {
		mapDBErr(w, err)
		return
	}
	// What the board's routing is can be read with the switch off: it is how
	// a client learns that it is off.
	if len(rest) == 0 {
		a.boardRouting(w, r, boardID)
		return
	}
	if !a.requireSupportRouting(w) {
		return
	}
	switch {
	case len(rest) == 1 && rest[0] == "revisions":
		a.boardRoutingRevisions(w, r, boardID)
	case len(rest) == 2 && rest[0] == "revisions":
		a.boardRoutingRevisionByNumber(w, r, boardID, rest[1])
	case len(rest) == 1 && rest[0] == "activate":
		a.switchBoardRouting(w, r, boardID, true)
	case len(rest) == 1 && rest[0] == "deactivate":
		a.switchBoardRouting(w, r, boardID, false)
	case len(rest) == 1 && rest[0] == "simulate":
		a.simulateBoardRouting(w, r, boardID)
	case len(rest) == 1 && rest[0] == "decisions":
		a.boardRoutingDecisions(w, r, boardID)
	case len(rest) == 1 && rest[0] == "holds":
		a.boardRoutingHolds(w, r, boardID)
	case len(rest) == 2 && rest[0] == "holds" && rest[1] == "reevaluate":
		a.reevaluateBoardRoutingHolds(w, r, boardID)
	case len(rest) == 3 && rest[0] == "holds" && rest[2] == "cancel":
		a.cancelBoardRoutingHold(w, r, boardID, rest[1])
	default:
		writeError(w, http.StatusNotFound, "not found")
	}
}

func (a *API) boardRoutingNow(boardID string) (*model.BoardRouting, error) {
	policy, err := a.store.RoutingPolicyOfBoard(boardID)
	if err != nil {
		return nil, err
	}
	enabled := a.supportRoutingEnabled()
	return &model.BoardRouting{
		BoardID: boardID, Enabled: enabled, Policy: policy,
		Routes: enabled && policy != nil && policy.ActiveRevision != nil,
	}, nil
}

func activationSequenceOf(routing *model.BoardRouting) int64 {
	if routing.Policy == nil {
		return 0
	}
	return routing.Policy.ActivationSequence
}

func (a *API) boardRouting(w http.ResponseWriter, r *http.Request, boardID string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	routing, err := a.boardRoutingNow(boardID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("ETag", entityTag(routingActivationEntityTagPrefix, activationSequenceOf(routing)))
	writeJSON(w, http.StatusOK, routing)
}

func (a *API) boardRoutingRevisions(w http.ResponseWriter, r *http.Request, boardID string) {
	switch r.Method {
	case http.MethodGet:
		revisions, err := a.store.ListRoutingPolicyRevisions(boardID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, revisions)
	case http.MethodPost:
		var request model.CreateRoutingPolicyRevisionRequest
		if !decodedStrictJSON(w, r, &request) {
			return
		}
		if err := request.Definition.Validate(); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if failure := a.checkRoutingDefinitionPrincipals(&request.Definition); failure != nil {
			writeError(w, failure.status, failure.message)
			return
		}
		revision, err := a.store.CreateRoutingPolicyRevision(boardID, request.Definition, routingActor(r), a.clock())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, revision)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// checkRoutingDefinitionPrincipals asks principal-store about every id a
// definition names before it is stored: a group stage must name a group, and
// a principal stage or a weight a person. A revision that names nobody real
// would otherwise sit there until a card found out.
func (a *API) checkRoutingDefinitionPrincipals(definition *model.RoutingPolicyDefinition) *settingsCheckFailure {
	groups := map[string]bool{}
	for _, stage := range definition.Stages {
		if stage.Candidates.Source == model.RoutingSourceGroup {
			groups[stage.Candidates.PrincipalID] = true
		}
	}
	for _, principalID := range definition.PrincipalIDs() {
		if !principalIDShape.MatchString(principalID) {
			return &settingsCheckFailure{http.StatusBadRequest, fmt.Sprintf("%q is not a principal-store id (for example principal_000001)", boundedtext.Value(principalID))}
		}
		principal, err := a.principals.Get(principalID)
		if errors.Is(err, principalstore.ErrNotFound) {
			return &settingsCheckFailure{http.StatusBadRequest, fmt.Sprintf("%s does not exist in principal-store", principalID)}
		}
		if err != nil {
			return &settingsCheckFailure{http.StatusBadGateway, "principal-store check failed: " + err.Error()}
		}
		if principal.Disabled() {
			return &settingsCheckFailure{http.StatusBadRequest, fmt.Sprintf("%s is disabled in principal-store", principalID)}
		}
	}
	for _, stage := range definition.Stages {
		check := func(principalID, wantKind, what string) *settingsCheckFailure {
			principal, err := a.principals.Get(principalID)
			if err != nil {
				return &settingsCheckFailure{http.StatusBadGateway, "principal-store check failed: " + err.Error()}
			}
			if principal.Kind != wantKind {
				return &settingsCheckFailure{http.StatusBadRequest, fmt.Sprintf("stage %q %s %s, which is a %s, not a %s", stage.Name, what, principalID, principal.Kind, wantKind)}
			}
			return nil
		}
		switch stage.Candidates.Source {
		case model.RoutingSourceGroup:
			if failure := check(stage.Candidates.PrincipalID, "group", "draws from"); failure != nil {
				return failure
			}
		case model.RoutingSourcePrincipal:
			if failure := check(stage.Candidates.PrincipalID, principalstore.KindHuman, "names"); failure != nil {
				return failure
			}
		}
		for principalID := range stage.Weights {
			if groups[principalID] && stage.Candidates.PrincipalID == principalID {
				continue
			}
			if failure := check(principalID, principalstore.KindHuman, "weights"); failure != nil {
				return failure
			}
		}
	}
	return nil
}

func (a *API) boardRoutingRevisionByNumber(w http.ResponseWriter, r *http.Request, boardID, number string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	revisionNumber, err := strconv.ParseInt(number, 10, 64)
	if err != nil || revisionNumber < 1 {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	revision, err := a.store.GetRoutingPolicyRevision(boardID, revisionNumber)
	if err != nil {
		mapDBErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, revision)
}

// switchBoardRouting turns one revision on, or the policy off. It is a
// person's own decision: every later route runs on that person's standing
// as an administrator of the board, checked again each time.
func (a *API) switchBoardRouting(w http.ResponseWriter, r *http.Request, boardID string, activate bool) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	personID := a.personActingUnderTheirOwnSignIn(w, r, "a board's routing policy is switched on or off by a person, under their own sign-in")
	if personID == "" {
		return
	}
	expectedSequence, ok := revisionFromIfMatch(w, r, routingActivationEntityTagPrefix)
	if !ok {
		return
	}
	var revisionNumber int64
	var note string
	if activate {
		var request model.ActivateRoutingPolicyRequest
		if !decodedStrictJSON(w, r, &request) {
			return
		}
		if request.Revision < 1 {
			writeError(w, http.StatusBadRequest, "revision is required: the number of the revision to activate")
			return
		}
		revisionNumber, note = request.Revision, request.Note
	} else {
		var request model.DeactivateRoutingPolicyRequest
		if !decodedStrictJSON(w, r, &request) {
			return
		}
		note = request.Note
	}
	policy, err := a.store.SwitchRoutingPolicy(boardID, revisionNumber, expectedSequence, personID, note, a.clock())
	switch {
	case errors.Is(err, db.ErrRoutingActivationChanged):
		writeError(w, http.StatusPreconditionFailed, err.Error())
		return
	case errors.Is(err, db.ErrRoutingPolicyNotActive):
		writeCoded(w, http.StatusConflict, "routing_not_active", err.Error())
		return
	case errors.Is(err, db.ErrNotFound):
		writeError(w, http.StatusNotFound, "this board has no such routing policy revision")
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if activate {
		// A new revision may place cards the old one could not.
		a.wakeRoutingHolds(boardID, policy.ActiveRevision.ID, personID)
	}
	routing, err := a.boardRoutingNow(boardID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("ETag", entityTag(routingActivationEntityTagPrefix, activationSequenceOf(routing)))
	writeJSON(w, http.StatusOK, routing)
}

func (a *API) simulateBoardRouting(w http.ResponseWriter, r *http.Request, boardID string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var request model.SimulateRoutingRequest
	if !decodedStrictJSON(w, r, &request) {
		return
	}
	if request.CardID != "" && request.Tags != nil {
		writeError(w, http.StatusBadRequest, "send card_id or tags, not both")
		return
	}
	var revision *model.RoutingPolicyRevision
	if request.Revision > 0 {
		found, err := a.store.GetRoutingPolicyRevision(boardID, request.Revision)
		if err != nil {
			mapDBErr(w, err)
			return
		}
		revision = found
	} else {
		policy, err := a.store.RoutingPolicyOfBoard(boardID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if policy == nil || policy.ActiveRevision == nil {
			writeCoded(w, http.StatusConflict, "routing_not_active", "this board has no active revision; name one with revision")
			return
		}
		revision = policy.ActiveRevision
	}
	tags := request.Tags
	if request.CardID != "" {
		if _, err := a.store.GetPlacement(request.CardID, boardID); err != nil {
			mapDBErr(w, err)
			return
		}
		item, err := a.issueContent.GetItem(request.CardID)
		if err != nil {
			writeNoteboardItemError(w, err)
			return
		}
		if tags, err = tagsOfNoteboardItem(item); err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
	}
	if tags == nil {
		tags = []string{}
	}
	at := a.clock()
	evaluation := model.RoutingEvaluation{EvaluatedAt: at.UTC(), CardTags: tags, Stages: []model.RoutingStageEvaluation{}}
	outcome, err := a.evaluateRoutingStages(boardID, revision, tags, at, &evaluation)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, model.RoutingSimulation{
		BoardID: boardID, PolicyRevisionID: revision.ID, PolicyRevision: revision.Revision, WouldOutcome: outcome, Evaluation: evaluation,
	})
}

func (a *API) boardRoutingDecisions(w http.ResponseWriter, r *http.Request, boardID string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	limit, ok := routingPageLimit(w, r)
	if !ok {
		return
	}
	before := r.URL.Query().Get("before")
	if before != "" && !strings.HasPrefix(before, db.RoutingDecisionIDPrefix+"_") {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("before must be a routing decision id, got %q", boundedtext.Value(before)))
		return
	}
	decisions, err := a.store.ListRoutingDecisions(boardID, r.URL.Query().Get("card_id"), before, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, decisions)
}

func (a *API) boardRoutingHolds(w http.ResponseWriter, r *http.Request, boardID string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	limit, ok := routingPageLimit(w, r)
	if !ok {
		return
	}
	openOnly := true
	switch state := r.URL.Query().Get("state"); state {
	case "", "open":
	case "all":
		openOnly = false
	default:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("state is open or all, got %q", boundedtext.Value(state)))
		return
	}
	holds, err := a.store.ListRoutingHoldsOfBoard(boardID, openOnly, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, holds)
}

func (a *API) reevaluateBoardRoutingHolds(w http.ResponseWriter, r *http.Request, boardID string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var request model.ReevaluateRoutingHoldsRequest
	if !decodedStrictJSON(w, r, &request) {
		return
	}
	if err := request.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, routes, err := a.boardRoutes(boardID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	} else if !routes {
		writeCoded(w, http.StatusConflict, "routing_not_active", errRoutingNotActive.Error())
		return
	}
	result, err := a.reevaluateRoutingHolds(boardID, request.IdempotencyKey, routingActor(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (a *API) cancelBoardRoutingHold(w http.ResponseWriter, r *http.Request, boardID, holdID string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var request model.CloseRoutingHoldRequest
	if !decodedStrictJSON(w, r, &request) {
		return
	}
	hold, err := a.store.GetRoutingHold(holdID)
	if err == nil && hold.BoardID != boardID {
		err = db.ErrNotFound
	}
	if err != nil {
		mapDBErr(w, err)
		return
	}
	state, err := a.clockStateCarriedForward(hold.CardID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cancelled, event, err := a.store.CancelRoutingHold(holdID, routingActor(r), request.Note, state, a.clock())
	if err != nil {
		mapDBErr(w, err)
		return
	}
	a.fireMessageTriggers(event)
	writeJSON(w, http.StatusOK, cancelled)
}

func (a *API) routingDecisionByID(w http.ResponseWriter, r *http.Request) {
	if !a.requireSupportRouting(w) {
		return
	}
	parts := splitPathAfter(r.URL.Path, "/routing-decisions/")
	if len(parts) != 1 || parts[0] == "" {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	decision, err := a.store.GetRoutingDecision(parts[0])
	if err != nil {
		mapDBErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, decision)
}

func (a *API) cardRoutingRoutes(w http.ResponseWriter, r *http.Request, cardID string, rest []string) {
	if !a.requireSupportRouting(w) {
		return
	}
	switch {
	case len(rest) == 0:
		a.cardRouting(w, r, cardID)
	case len(rest) == 1 && rest[0] == "evaluate":
		a.evaluateCardRouting(w, r, cardID)
	default:
		writeError(w, http.StatusNotFound, "not found")
	}
}

// requireRoutingReaderOnBoard holds a card route to what the board's own
// routing routes need. A decision names colleagues and why each was passed
// over, so it is read by those who work the board, not by everyone who can
// see one of its cards.
func requireRoutingReaderOnBoard(w http.ResponseWriter, r *http.Request, boardID string) bool {
	access := principalBoardAccessFrom(r)
	if access == nil {
		return true
	}
	if refusal := requireOnBoard(access, boardID, BoardAccessEdit, "a card's routing on a board"); refusal != nil {
		writeError(w, refusal.status, refusal.message)
		return false
	}
	return true
}

func (a *API) cardRouting(w http.ResponseWriter, r *http.Request, cardID string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	boardID := r.URL.Query().Get("board_id")
	if boardID == "" {
		writeError(w, http.StatusBadRequest, "board_id is required: a card is routed on one board")
		return
	}
	if !requireRoutingReaderOnBoard(w, r, boardID) {
		return
	}
	limit, ok := routingPageLimit(w, r)
	if !ok {
		return
	}
	hold, err := a.store.OpenRoutingHoldOfCard(cardID, boardID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	decisions, err := a.store.ListRoutingDecisions(boardID, cardID, "", limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, model.CardRouting{CardID: cardID, BoardID: boardID, OpenHold: hold, Decisions: decisions})
}

func (a *API) evaluateCardRouting(w http.ResponseWriter, r *http.Request, cardID string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var request model.EvaluateCardRoutingRequest
	if !decodedStrictJSON(w, r, &request) {
		return
	}
	if err := request.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !requireRoutingReaderOnBoard(w, r, request.BoardID) {
		return
	}
	if _, err := a.store.GetPlacement(cardID, request.BoardID); err != nil {
		mapDBErr(w, err)
		return
	}
	applied, err := a.routeCard(routingRequest{
		cardID: cardID, boardID: request.BoardID, triggerKind: model.RoutingTriggerManualRequest,
		triggerRef: request.IdempotencyKey, requestedBy: routingActor(r),
	})
	if errors.Is(err, errRoutingNotActive) {
		writeCoded(w, http.StatusConflict, "routing_not_active", err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	status := http.StatusCreated
	if applied.Replayed {
		status = http.StatusOK
	}
	writeJSON(w, status, model.RoutingDecisionResult{Decision: applied.Decision, Replayed: applied.Replayed})
}
