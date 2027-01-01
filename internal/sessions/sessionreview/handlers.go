package sessionreview

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
)

// Handlers answers the /session-review/ routes. The server mounts them; every
// one is an operator route, and accepting or dismissing a proposal further
// takes a person deciding under their own sign-in.
type Handlers struct {
	service *Service
}

// NewHandlers answers the routes from service.
func NewHandlers(service *Service) *Handlers {
	return &Handlers{service: service}
}

// DefaultListLimit and MaximumListLimit bound ?limit= on the list routes: a
// list holds DefaultListLimit records when the query names no limit, and a
// limit above MaximumListLimit is refused.
const (
	DefaultListLimit = 100
	MaximumListLimit = 500
)

const (
	maximumRequestBodyBytes            = 64 << 10
	maximumDecisionNoteCharacters      = 2000
	maximumChangeReferenceCharacters   = 300
	internalServiceName                = "internal_service"
	appliedAtMaximumAheadOfServerClock = time.Minute
)

// TurnReviewList is GET /session-review/turn-reviews.
type TurnReviewList struct {
	TurnReviews []TurnReview `json:"turn_reviews"`
}

// ReviewRunList is GET /session-review/runs.
type ReviewRunList struct {
	Runs []ReviewRun `json:"runs"`
}

// ProposalList is GET /session-review/proposals.
type ProposalList struct {
	Proposals []ChangeProposal `json:"proposals"`
}

// StartRunRequest is POST /session-review/runs.
type StartRunRequest struct {
	// WindowDays is how many days back the run reads; DefaultRunWindowDays
	// when absent.
	WindowDays *int `json:"window_days"`
}

// AcceptProposalRequest is POST /session-review/proposals/{id}/accept.
type AcceptProposalRequest struct {
	Note string `json:"note"`
}

// DismissProposalRequest is POST /session-review/proposals/{id}/dismiss.
type DismissProposalRequest struct {
	Reason string `json:"reason"`
}

// RecordAppliedRequest is POST /session-review/proposals/{id}/applied.
type RecordAppliedRequest struct {
	ChangeRef string `json:"change_ref"`
	// AppliedAt is when the change took effect; now when absent.
	AppliedAt *time.Time `json:"applied_at"`
}

// Vocabulary answers the failure kinds, the fix kinds and the time lens's
// lists.
func (h *Handlers) Vocabulary(w http.ResponseWriter, _ *http.Request) {
	httpjson.WriteJSON(w, Vocabulary{FailureKinds: FailureKinds, FixKinds: FixKinds, StepKinds: StepKinds, StepRules: StepRules,
		EditRules: EditRules, TimeLimitRules: TimeLimitRules, WasteKinds: WasteKinds, ProfileExclusions: ProfileExclusions,
		ProposalDecisions: ProposalDecisionRules})
}

// Time answers where the profiled sessions' time went in the last
// window_days whole UTC days.
func (h *Handlers) Time(w http.ResponseWriter, r *http.Request) {
	windowDays := DefaultTimeTableDays
	if raw := r.URL.Query().Get("window_days"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > MaximumTimeTableDays {
			httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_window_days", fmt.Sprintf("window_days is a whole number from 1 to %d", MaximumTimeTableDays))
			return
		}
		windowDays = parsed
	}
	table, err := h.service.TimeTable(windowDays)
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusBadGateway, "time_table_unreadable", err.Error())
		return
	}
	httpjson.WriteJSON(w, table)
}

// ListTurnReviews settles the reviews still waiting, then answers the
// matching ones.
func (h *Handlers) ListTurnReviews(w http.ResponseWriter, r *http.Request) {
	limit, ok := readLimit(w, r)
	if !ok {
		return
	}
	state := TurnReviewState(r.URL.Query().Get("state"))
	if state != "" && !slices.Contains([]TurnReviewState{TurnReviewReviewing, TurnReviewReviewed, TurnReviewFailed}, state) {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_state", fmt.Sprintf("state %q is not reviewing, reviewed or failed", state))
		return
	}
	if err := h.service.SettleReviewingTurnReviews(r.Context(), settleLimit); err != nil {
		httpjson.WriteJSONError(w, http.StatusBadGateway, "settle_failed", err.Error())
		return
	}
	reviews, err := h.service.Store.ListTurnReviews(TurnReviewFilter{SessionID: r.URL.Query().Get("session_id"), State: state, Limit: limit})
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "store_failed", err.Error())
		return
	}
	httpjson.WriteJSON(w, TurnReviewList{TurnReviews: reviews})
}

// GetTurnReview answers one review, settled first if its operation has ended.
func (h *Handlers) GetTurnReview(w http.ResponseWriter, r *http.Request) {
	review, err := h.service.Store.GetTurnReview(r.PathValue("id"))
	if err != nil {
		writeStoreError(w, "turn review "+r.PathValue("id"), err)
		return
	}
	if err := h.service.settleTurnReview(r.Context(), review); err != nil {
		httpjson.WriteJSONError(w, http.StatusBadGateway, "settle_failed", err.Error())
		return
	}
	if review, err = h.service.Store.GetTurnReview(review.ID); err != nil {
		writeStoreError(w, "turn review "+review.ID, err)
		return
	}
	httpjson.WriteJSON(w, review)
}

// StartRun runs a review over the window the body names.
func (h *Handlers) StartRun(w http.ResponseWriter, r *http.Request) {
	var request StartRunRequest
	if !decodeBody(w, r, &request) {
		return
	}
	windowDays := DefaultRunWindowDays
	if request.WindowDays != nil {
		windowDays = *request.WindowDays
	}
	if windowDays < 1 || windowDays > MaximumRunWindowDays {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_window_days", fmt.Sprintf("window_days is %d; a run reads from 1 to %d days back", windowDays, MaximumRunWindowDays))
		return
	}
	run, err := h.service.RunReview(r.Context(), callerName(r), windowDays)
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "run_failed", err.Error())
		return
	}
	writeJSONStatus(w, http.StatusCreated, run)
}

// ListRuns answers the newest runs.
func (h *Handlers) ListRuns(w http.ResponseWriter, r *http.Request) {
	limit, ok := readLimit(w, r)
	if !ok {
		return
	}
	runs, err := h.service.ListReviewRuns(limit)
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "store_failed", err.Error())
		return
	}
	httpjson.WriteJSON(w, ReviewRunList{Runs: runs})
}

// GetRun answers one run with each group's findings and each time waste
// group's evidence.
func (h *Handlers) GetRun(w http.ResponseWriter, r *http.Request) {
	run, err := h.service.ReadReviewRun(r.PathValue("id"))
	if err != nil {
		writeStoreError(w, "review run "+r.PathValue("id"), err)
		return
	}
	httpjson.WriteJSON(w, run)
}

var proposalStates = []ProposalState{ProposalDrafting, ProposalDraftFailed, ProposalProposed, ProposalAccepted, ProposalDismissed, ProposalApplied}

// ListProposals answers the matching proposals.
func (h *Handlers) ListProposals(w http.ResponseWriter, r *http.Request) {
	limit, ok := readLimit(w, r)
	if !ok {
		return
	}
	filter := ProposalFilter{State: ProposalState(r.URL.Query().Get("state")), FailureKind: FailureKind(r.URL.Query().Get("failure_kind")),
		WasteKind: WasteKind(r.URL.Query().Get("waste_kind")), Limit: limit}
	if filter.State != "" && !slices.Contains(proposalStates, filter.State) {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_state", fmt.Sprintf("state %q is not one of %v", filter.State, proposalStates))
		return
	}
	if _, known := describeFailureKind(filter.FailureKind); filter.FailureKind != "" && !known {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_failure_kind", fmt.Sprintf("failure_kind %q is not on GET /session-review/vocabulary", filter.FailureKind))
		return
	}
	if _, known := describeWasteKind(filter.WasteKind); filter.WasteKind != "" && !known {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_waste_kind", fmt.Sprintf("waste_kind %q is not on GET /session-review/vocabulary", filter.WasteKind))
		return
	}
	proposals, err := h.service.ListProposals(r.Context(), filter)
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusBadGateway, "proposals_unreadable", err.Error())
		return
	}
	httpjson.WriteJSON(w, ProposalList{Proposals: proposals})
}

// GetProposal answers one proposal.
func (h *Handlers) GetProposal(w http.ResponseWriter, r *http.Request) {
	proposal, err := h.service.ReadProposal(r.Context(), r.PathValue("id"))
	if err != nil {
		writeStoreError(w, "change proposal "+r.PathValue("id"), err)
		return
	}
	httpjson.WriteJSON(w, proposal)
}

// AcceptProposal records a person's acceptance of a proposed change.
func (h *Handlers) AcceptProposal(w http.ResponseWriter, r *http.Request) {
	decidedBy, ok := h.personDeciding(w, r)
	if !ok {
		return
	}
	var request AcceptProposalRequest
	if !decodeBody(w, r, &request) || !noteFits(w, "note", request.Note) {
		return
	}
	proposal, err := h.service.AcceptProposal(r.Context(), r.PathValue("id"), decidedBy, strings.TrimSpace(request.Note))
	writeDecision(w, r.PathValue("id"), decisionRefusalText(DecisionAccept), proposal, err)
}

// DismissProposal records a person's dismissal, which must give a reason.
func (h *Handlers) DismissProposal(w http.ResponseWriter, r *http.Request) {
	decidedBy, ok := h.personDeciding(w, r)
	if !ok {
		return
	}
	var request DismissProposalRequest
	if !decodeBody(w, r, &request) || !noteFits(w, "reason", request.Reason) {
		return
	}
	reason := strings.TrimSpace(request.Reason)
	if reason == "" {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "reason_required", "say why the proposal is dismissed: the next run reads the reason as much as a person does")
		return
	}
	proposal, err := h.service.DismissProposal(r.Context(), r.PathValue("id"), decidedBy, reason)
	writeDecision(w, r.PathValue("id"), decisionRefusalText(DecisionDismiss), proposal, err)
}

// RecordApplied records the change made for an accepted proposal.
func (h *Handlers) RecordApplied(w http.ResponseWriter, r *http.Request) {
	var request RecordAppliedRequest
	if !decodeBody(w, r, &request) {
		return
	}
	changeRef := strings.TrimSpace(request.ChangeRef)
	if changeRef == "" || utf8.RuneCountInString(changeRef) > maximumChangeReferenceCharacters {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_change_ref",
			fmt.Sprintf("change_ref names the change made, such as a commit as repo@sha, in 1 to %d characters", maximumChangeReferenceCharacters))
		return
	}
	appliedAt := h.service.now()
	if request.AppliedAt != nil {
		appliedAt = request.AppliedAt.UTC()
	}
	if appliedAt.After(h.service.now().Add(appliedAtMaximumAheadOfServerClock)) {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "applied_at_in_the_future", "applied_at is in the future; record a change once it has taken effect")
		return
	}
	proposal, err := h.service.RecordApplied(r.Context(), r.PathValue("id"), AppliedChange{ChangeRef: changeRef, At: appliedAt, RecordedBy: callerName(r)})
	writeDecision(w, r.PathValue("id"), decisionRefusalText(DecisionRecordApplied), proposal, err)
}

// personDeciding answers the principal of a person deciding under their own
// sign-in, or writes the refusal. The internal service acting as nobody, a
// session's agent, and a connected server never decide.
func (h *Handlers) personDeciding(w http.ResponseWriter, r *http.Request) (string, bool) {
	const rule = "only a person deciding under their own sign-in may accept or dismiss a change proposal"
	caller, found := requestcaller.FromRequest(r)
	refuse := func(why string) (string, bool) {
		httpjson.WriteJSONError(w, http.StatusForbidden, "person_required", rule+"; "+why)
		return "", false
	}
	switch {
	case !found || caller.PrincipalID == "":
		return refuse("the internal service names nobody")
	case caller.SessionAgentTokenOfSessionID != "":
		return refuse("this request came from the agent of session " + caller.SessionAgentTokenOfSessionID)
	case caller.DelegatingAgentOfSessionID != "" || caller.PostingAgentOfSessionID != "":
		return refuse("this request came from a session's agent")
	case caller.Peer != nil:
		return refuse("this request came from a connected server")
	}
	facts, err := h.service.People.Person(r.Context(), caller.PrincipalID)
	switch {
	case errors.Is(err, ErrPrincipalUnknown):
		return refuse("principal-store has no " + caller.PrincipalID)
	case err != nil:
		httpjson.WriteJSONError(w, http.StatusBadGateway, "principal_store_unavailable", err.Error())
		return "", false
	case facts.Disabled:
		return refuse(caller.PrincipalID + " is disabled")
	case !facts.IsHuman:
		return refuse(caller.PrincipalID + " is not a person")
	}
	return caller.PrincipalID, true
}

// callerName is who a request acts as, for the record.
func callerName(r *http.Request) string {
	caller, found := requestcaller.FromRequest(r)
	if !found || caller.PrincipalID == "" {
		return internalServiceName
	}
	return caller.PrincipalID
}

func readLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := r.URL.Query().Get("limit")
	if raw == "" {
		return DefaultListLimit, true
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 || limit > MaximumListLimit {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_limit", fmt.Sprintf("limit is a whole number from 1 to %d", MaximumListLimit))
		return 0, false
	}
	return limit, true
}

func decodeBody(w http.ResponseWriter, r *http.Request, target any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maximumRequestBodyBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return false
	}
	return true
}

func noteFits(w http.ResponseWriter, field, text string) bool {
	if length := utf8.RuneCountInString(text); length > maximumDecisionNoteCharacters {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_"+field, fmt.Sprintf("%s is %d characters; it holds at most %d", field, length, maximumDecisionNoteCharacters))
		return false
	}
	return true
}

func writeStoreError(w http.ResponseWriter, what string, err error) {
	if errors.Is(err, ErrNotFound) {
		httpjson.WriteJSONError(w, http.StatusNotFound, "not_found", "no "+what)
		return
	}
	httpjson.WriteJSONError(w, http.StatusBadGateway, "read_failed", err.Error())
}

// ProposalStateConflict is the 409 answer to a decision the proposal's state
// does not allow: the error and the proposal as it is.
type ProposalStateConflict struct {
	Error    httpErrorBody  `json:"error" tstype:"{ code: string; message: string }"`
	Proposal ChangeProposal `json:"proposal"`
}

type httpErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// writeDecision answers a proposal as a write left it, or a 409 saying when
// it may be made: "accepted only while proposed".
func writeDecision(w http.ResponseWriter, id, refusal string, proposal ChangeProposal, err error) {
	switch {
	case err == nil:
		httpjson.WriteJSON(w, proposal)
	case errors.Is(err, ErrStateConflict):
		writeJSONStatus(w, http.StatusConflict, ProposalStateConflict{
			Error:    httpErrorBody{Code: "proposal_state_conflict", Message: fmt.Sprintf("%s is %s; a proposal is %s", id, proposal.State, refusal)},
			Proposal: proposal})
	default:
		writeStoreError(w, "change proposal "+id, err)
	}
}

func writeJSONStatus(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("[session-review] ERROR writing a %d answer: %v", status, err)
	}
}
