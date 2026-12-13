package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/agents/usage"
	"github.com/kayushkin/llm-bridge-server/internal/agents/usage/boundedtext"
	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
)

// Using a reset credit spends something the account cannot get back, so only
// a person under their own sign-in may ask, and every try is recorded before
// the provider is asked. Only Codex grants credits this server can use.

const (
	resetCreditProviderCodex = "codex"

	defaultResetCreditUsesListed = 20
	maximumResetCreditUsesListed = 200
)

type useResetCreditRequest struct {
	Provider string `json:"provider"`
	CreditID string `json:"credit_id"`
}

// resetCreditUseAnswer is what a use or a retry answers: the try as
// recorded, and the provider's limits read again after it. LimitsReadError
// says why that read failed; the try's record stands either way.
type resetCreditUseAnswer struct {
	Use             usage.ResetCreditUse  `json:"use"`
	Limits          *usage.ProviderLimits `json:"limits,omitempty"`
	LimitsReadError string                `json:"limits_read_error,omitempty"`
}

// unansweredResetCreditUse is the 502 of a try the provider did not answer:
// the error, in the shape httpjson.WriteJSONError writes, and the try, so the
// page can offer its retry.
type unansweredResetCreditUse struct {
	Error codedError           `json:"error"`
	Use   usage.ResetCreditUse `json:"use"`
}

type codedError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// personUsingResetCredit answers the principal of a person asking under
// their own sign-in, or writes the refusal.
func personUsingResetCredit(w http.ResponseWriter, r *http.Request) (string, bool) {
	const rule = "only a person under their own sign-in may use a reset credit, because a used credit cannot be got back"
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
	return caller.PrincipalID, true
}

func (s *Server) handleListResetCreditUses(w http.ResponseWriter, r *http.Request) {
	provider := r.URL.Query().Get("provider")
	if provider == "" {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "provider_required", "name the provider whose reset credit uses to list: ?provider=codex")
		return
	}
	limit := defaultResetCreditUsesListed
	if text := r.URL.Query().Get("limit"); text != "" {
		n, err := strconv.Atoi(text)
		if err != nil || n <= 0 || n > maximumResetCreditUsesListed {
			httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_limit",
				fmt.Sprintf("limit must be a whole number from 1 to %d (got %s)", maximumResetCreditUsesListed, boundedtext.Value(text)))
			return
		}
		limit = n
	}
	uses, err := s.store.ResetCreditUses(provider, limit)
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "reset_credit_uses_unreadable", err.Error())
		return
	}
	writeJSON(w, uses)
}

func (s *Server) handleUseResetCredit(w http.ResponseWriter, r *http.Request) {
	principalID, ok := personUsingResetCredit(w, r)
	if !ok {
		return
	}
	var request useResetCreditRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_body", "the body is {\"provider\",\"credit_id\"}: "+boundedtext.ErrorMessage(err))
		return
	}
	if request.Provider != resetCreditProviderCodex {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "reset_credits_not_supported",
			fmt.Sprintf("only Codex's reset credits can be used from here; provider %s is not codex", boundedtext.Value(request.Provider)))
		return
	}
	if !s.codexIsOn(w) {
		return
	}
	latest, err := s.store.LatestLimits(resetCreditProviderCodex)
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "limits_unreadable", err.Error())
		return
	}
	credit, available := latest.AvailableResetCredit(request.CreditID)
	if !available {
		httpjson.WriteJSONError(w, http.StatusConflict, "reset_credit_not_available", notAvailableText(latest, request.CreditID))
		return
	}
	use, err := s.store.BeginResetCreditUse(resetCreditProviderCodex, credit.ID, credit.Title, principalID)
	if err != nil {
		writeResetCreditUseRefusal(w, err)
		return
	}
	s.askCodexToUse(w, r, use)
}

func (s *Server) handleRetryResetCreditUse(w http.ResponseWriter, r *http.Request) {
	principalID, ok := personUsingResetCredit(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_id", "a try's id is a whole number: "+boundedtext.ErrorMessage(err))
		return
	}
	if !s.codexIsOn(w) {
		return
	}
	use, err := s.store.RetryResetCreditUse(id, principalID)
	if err != nil {
		writeResetCreditUseRefusal(w, err)
		return
	}
	if use.Provider != resetCreditProviderCodex {
		// Only Codex tries are ever begun, so this is a record this server did
		// not write.
		reason := fmt.Sprintf("try %d is a use of %s's credit, which this server cannot use", use.ID, use.Provider)
		if _, failErr := s.store.FailResetCreditUse(use.ID, reason); failErr != nil {
			reason += "; recording that failed too: " + failErr.Error()
		}
		httpjson.WriteJSONError(w, http.StatusConflict, "reset_credits_not_supported", reason)
		return
	}
	s.askCodexToUse(w, r, use)
}

func (s *Server) codexIsOn(w http.ResponseWriter) bool {
	if s.codex == nil {
		httpjson.WriteJSONError(w, http.StatusServiceUnavailable, "codex_off", "codex limits are off: usage.codex_command is not set or not found")
		return false
	}
	return true
}

// askCodexToUse asks Codex to use the running try's credit with its
// idempotency key, records the answer, reads Codex's limits again and
// writes the answer. The provider is asked even when the person who pressed
// goes away, so a try is never cut off by a closed page.
func (s *Server) askCodexToUse(w http.ResponseWriter, r *http.Request, use usage.ResetCreditUse) {
	ctx := context.WithoutCancel(r.Context())
	outcome, askErr := s.codex.UseResetCredit(ctx, use.CreditID, use.IdempotencyKey)
	if askErr != nil {
		recorded, err := s.store.FailResetCreditUse(use.ID, askErr.Error())
		if err != nil {
			httpjson.WriteJSONError(w, http.StatusInternalServerError, "reset_credit_use_unrecorded",
				fmt.Sprintf("Codex did not answer try %d (%v), and recording that failed: %v", use.ID, askErr, err))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		writeJSON(w, unansweredResetCreditUse{
			Error: codedError{Code: "reset_credit_use_unanswered",
				Message: fmt.Sprintf("Codex did not answer try %d, so it may or may not have used the credit; retry this try to find out: %v", use.ID, askErr)},
			Use: recorded,
		})
		return
	}
	recorded, err := s.store.FinishResetCreditUse(use.ID, outcome)
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "reset_credit_use_unrecorded",
			fmt.Sprintf("Codex answered try %d with %q, and recording that failed: %v", use.ID, outcome, err))
		return
	}
	answer := resetCreditUseAnswer{Use: recorded}
	limits, raw, err := s.codex.Read(ctx)
	if err == nil {
		err = s.store.SaveLimits(*limits, raw)
	}
	if err != nil {
		answer.LimitsReadError = "reading Codex's limits after the try failed: " + err.Error()
	} else {
		s.markStaleness(limits)
		answer.Limits = limits
	}
	writeJSON(w, answer)
}

func writeResetCreditUseRefusal(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, usage.ErrResetCreditUseRunning):
		httpjson.WriteJSONError(w, http.StatusConflict, "reset_credit_use_running", err.Error())
	case errors.Is(err, usage.ErrResetCreditUseNotFound):
		httpjson.WriteJSONError(w, http.StatusNotFound, "reset_credit_use_not_found", err.Error())
	case errors.Is(err, usage.ErrResetCreditUseNotRetryable):
		httpjson.WriteJSONError(w, http.StatusConflict, "reset_credit_use_not_retryable", err.Error())
	default:
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "reset_credit_use_unrecorded", err.Error())
	}
}

// notAvailableText says why the latest reading does not offer creditID.
func notAvailableText(latest *usage.ProviderLimits, creditID string) string {
	switch {
	case latest == nil:
		return "this server has not read Codex's limits yet, so it knows of no reset credit"
	case latest.ResetCredits == nil:
		return fmt.Sprintf("Codex's latest reading (at %d) said nothing about reset credits", latest.SnapshotAt)
	case latest.ResetCredits.Credits == nil:
		return fmt.Sprintf("Codex's latest reading (at %d) gave only a count of reset credits (%d), not which they are",
			latest.SnapshotAt, latest.ResetCredits.AvailableCount)
	}
	for _, credit := range latest.ResetCredits.Credits {
		if credit.ID == creditID {
			return fmt.Sprintf("Codex's latest reading (at %d) lists reset credit %s as %s, not available", latest.SnapshotAt, creditID, credit.Status)
		}
	}
	return fmt.Sprintf("Codex's latest reading (at %d) does not list reset credit %s as available", latest.SnapshotAt, boundedtext.Value(creditID))
}
