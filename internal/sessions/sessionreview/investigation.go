package sessionreview

import (
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
)

// An investigation is how a time proposal gets its draft. The review opens
// the proposal for one slow command of one repository; an agent reads the
// command's scripts, finds which part takes the time, and files either a
// change with its measured and expected times, or the reason no change is
// worth making. The review refuses a draft that names no place to change or
// no measured time: "make the tests faster" is not a proposal.

const measurementMethodMaximumCharacters = 1000

// Measurement is what the agent that drafted a time proposal measured.
type Measurement struct {
	// SecondsNow is how long the command, or the part of it the change
	// touches, takes now, and SecondsExpected how long it should take after
	// the change.
	SecondsNow      float64 `json:"seconds_now"`
	SecondsExpected float64 `json:"seconds_expected"`
	// RunsMeasured is how many runs SecondsNow stands on.
	RunsMeasured int `json:"runs_measured"`
	// Method says what was timed and how, and what the expected time stands
	// on: a trial, or an estimate.
	Method string `json:"method"`
}

// FileDraftRequest is POST /session-review/proposals/{id}/draft.
type FileDraftRequest struct {
	ProposalDraft `tstype:",extends"`
	Measurement   Measurement `json:"measurement"`
}

// FileNoChangeRequest is POST /session-review/proposals/{id}/no-change.
type FileNoChangeRequest struct {
	// Reason says what was measured and why no change is worth proposing.
	Reason string `json:"reason"`
}

// FailureNoChangeFound is the failure code of a proposal whose investigation
// found no change worth proposing.
const FailureNoChangeFound = "no_change_found"

// problem is what is wrong with a filed draft, empty for one that is whole.
func (request FileDraftRequest) problem() string {
	if !knownFixKind(request.FixKind) {
		return fmt.Sprintf("fix_kind %q is not on GET /session-review/vocabulary", request.FixKind)
	}
	for _, field := range []struct {
		name, text string
		maximum    int
	}{
		{"title", request.Title, proposalTitleMaximumCharacters},
		{"target, the file, script or service the change goes in,", request.Target, proposalTargetMaximumCharacters},
		{"body", request.Body, proposalBodyMaximumCharacters},
		{"measurement.method, what was timed and how,", request.Measurement.Method, measurementMethodMaximumCharacters},
	} {
		if length := utf8.RuneCountInString(field.text); length == 0 || length > field.maximum {
			return fmt.Sprintf("%s is %d characters; it holds 1 to %d", field.name, length, field.maximum)
		}
	}
	measurement := request.Measurement
	switch {
	case measurement.RunsMeasured < 1:
		return "measurement.runs_measured is how many runs seconds_now stands on, at least 1"
	case measurement.SecondsNow <= 0 || math.IsInf(measurement.SecondsNow, 0) || math.IsNaN(measurement.SecondsNow):
		return "measurement.seconds_now is the time measured, more than 0"
	case measurement.SecondsExpected < 0 || measurement.SecondsExpected >= measurement.SecondsNow:
		return "measurement.seconds_expected is less than seconds_now; a change that saves no time is filed as no-change"
	}
	return ""
}

func (request *FileDraftRequest) trim() {
	for _, field := range []*string{&request.Title, &request.Target, &request.Body, &request.Measurement.Method} {
		*field = strings.TrimSpace(*field)
	}
}

// FileDraft writes the draft an agent investigated for a time proposal still
// waiting for one.
func (h *Handlers) FileDraft(w http.ResponseWriter, r *http.Request) {
	var request FileDraftRequest
	if !decodeBody(w, r, &request) {
		return
	}
	request.trim()
	if problem := request.problem(); problem != "" {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_draft", problem)
		return
	}
	h.settleInvestigation(w, r, func(proposal ChangeProposal) error {
		return h.service.Store.CompleteInvestigatedDraft(proposal, request.ProposalDraft, request.Measurement, callerName(r))
	})
}

// FileNoChange closes a time proposal whose investigation found no change
// worth proposing.
func (h *Handlers) FileNoChange(w http.ResponseWriter, r *http.Request) {
	var request FileNoChangeRequest
	if !decodeBody(w, r, &request) || !noteFits(w, "reason", request.Reason) {
		return
	}
	reason := strings.TrimSpace(request.Reason)
	if reason == "" {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "reason_required", "say what was measured and why no change is worth proposing")
		return
	}
	h.settleInvestigation(w, r, func(proposal ChangeProposal) error {
		return h.service.Store.FailProposalDraft(proposal, Failure{Code: FailureNoChangeFound, Message: reason})
	})
}

// settleInvestigation settles the proposal the path names, or answers why it
// cannot: it is not there, it aims at a failure, or it waits for no draft.
func (h *Handlers) settleInvestigation(w http.ResponseWriter, r *http.Request, settle func(ChangeProposal) error) {
	id := r.PathValue("id")
	proposal, err := h.service.ReadProposal(r.Context(), id)
	if err != nil {
		writeStoreError(w, "change proposal "+id, err)
		return
	}
	if proposal.TimeWaste == nil {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "not_a_time_proposal", id+" aims at a failure; only a proposal for a slow command is investigated")
		return
	}
	if err = settle(proposal); err == nil {
		proposal, err = h.service.ReadProposal(r.Context(), id)
	}
	writeDecision(w, id, "drafted only while "+string(ProposalDrafting), proposal, err)
}

// investigationOverdue is the failure of a time proposal nobody filed a draft
// for in time, nil while it still waits.
func investigationOverdue(proposal ChangeProposal, now time.Time) *Failure {
	if now.Sub(proposal.CreatedAt) < InvestigationLimit {
		return nil
	}
	return &Failure{Code: "not_investigated", Message: fmt.Sprintf("no agent filed a draft within %d days", int(InvestigationLimit/day))}
}
