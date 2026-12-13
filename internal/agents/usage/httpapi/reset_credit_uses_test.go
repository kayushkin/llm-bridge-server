package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"
	"github.com/kayushkin/llm-bridge-server/internal/agents/usage"
	"github.com/kayushkin/llm-bridge-server/internal/agents/usage/codex"
	"github.com/kayushkin/llm-bridge-server/internal/agents/usage/codex/codextest"
)

var operator = requestcaller.Caller{PrincipalID: "principal_000001", IsAdministrator: true}

// resetCreditServer is a server whose Codex is the fake app-server answering
// a consume with consumeAnswer, with one reading of Codex's limits kept, so
// the recorded credit is available. No real account is asked.
func resetCreditServer(t *testing.T, consumeAnswer string) (*Server, *usage.Store, string) {
	t.Helper()
	command, logPath := codextest.FakeAppServer(t, codextest.RateLimitsResult, consumeAnswer)
	client, err := codex.New(command, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	store := newTestUsageStore(t)
	limits, raw, err := client.Read(context.Background())
	if err != nil {
		t.Fatalf("read the fake Codex: %v", err)
	}
	// One second back, so the reading after a use is the newest.
	limits.SnapshotAt--
	if err := store.SaveLimits(*limits, raw); err != nil {
		t.Fatal(err)
	}
	return New(store, nil, nil, client, nil, nil, time.Hour, SpendCollectors{}), store, logPath
}

func doAs(t *testing.T, srv *Server, caller *requestcaller.Caller, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	if caller != nil {
		request = requestcaller.WithCaller(request, *caller)
	}
	recorder := httptest.NewRecorder()
	srv.ServeHTTP(recorder, request)
	return recorder
}

type errorAnswer struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	Use usage.ResetCreditUse `json:"use"`
}

func decodeInto[T any](t *testing.T, response *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(response.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %s: %v", response.Body.String(), err)
	}
	return out
}

const useRecordedCredit = `{"provider":"codex","credit_id":"` + codextest.RecordedCreditID + `"}`

func TestAPersonUsesAResetCreditAndSeesCodexsOwnOutcome(t *testing.T) {
	srv, _, logPath := resetCreditServer(t, `"result":{"outcome":"reset"}`)

	response := doAs(t, srv, &operator, "POST", "/api/usage/reset-credit-uses", useRecordedCredit)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", response.Code, response.Body.String())
	}
	answer := decodeInto[resetCreditUseAnswer](t, response)
	use := answer.Use
	if use.State != usage.ResetCreditUseAnswered || use.Outcome != "reset" || use.CreditID != codextest.RecordedCreditID ||
		use.CreditTitle != "Full reset" || use.RequestedByPrincipalID != "principal_000001" {
		t.Errorf("use = %+v", use)
	}
	if answer.Limits == nil || answer.LimitsReadError != "" {
		t.Errorf("limits = %+v, read error %q; want Codex's limits read again", answer.Limits, answer.LimitsReadError)
	}
	sent, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sent), `"idempotencyKey":"`+use.IdempotencyKey+`"`) {
		t.Errorf("Codex was not sent the recorded idempotency key %s; sent:\n%s", use.IdempotencyKey, sent)
	}

	list := doAs(t, srv, &operator, "GET", "/api/usage/reset-credit-uses?provider=codex", "")
	uses := decodeInto[[]usage.ResetCreditUse](t, list)
	if len(uses) != 1 || uses[0].ID != use.ID {
		t.Errorf("listed uses = %+v", uses)
	}
}

func TestOnlyAPersonUnderTheirOwnSignInMayUseAResetCredit(t *testing.T) {
	srv, store, logPath := resetCreditServer(t, `"result":{"outcome":"reset"}`)
	for name, caller := range map[string]*requestcaller.Caller{
		"the internal service":      nil,
		"a session agent's token":   {PrincipalID: "principal_000001", IsAdministrator: true, SessionAgentTokenOfSessionID: "br_1"},
		"a session's posting agent": {PostingAgentOfSessionID: "br_1"},
		"a connected server":        {PrincipalID: "principal_000009", IsAdministrator: true, Peer: &requestcaller.Peer{PeerPrincipalID: "principal_000009"}},
	} {
		response := doAs(t, srv, caller, "POST", "/api/usage/reset-credit-uses", useRecordedCredit)
		if response.Code != http.StatusForbidden || decodeInto[errorAnswer](t, response).Error.Code != "person_required" {
			t.Errorf("%s: status %d, body %s; want 403 person_required", name, response.Code, response.Body.String())
		}
	}
	if uses, err := store.ResetCreditUses("codex", 10); err != nil || len(uses) != 0 {
		t.Errorf("uses = %+v, %v; a refused caller must leave no try", uses, err)
	}
	if sent, err := os.ReadFile(logPath); err == nil && strings.Contains(string(sent), "rateLimitResetCredit/consume") {
		t.Errorf("Codex was asked to use a credit for a refused caller:\n%s", sent)
	}
}

func TestAUseIsRefusedForACreditTheLatestReadingDoesNotOffer(t *testing.T) {
	srv, _, _ := resetCreditServer(t, `"result":{"outcome":"reset"}`)
	for body, want := range map[string]struct {
		status int
		code   string
	}{
		`{"provider":"codex","credit_id":"someone_elses"}`:      {http.StatusConflict, "reset_credit_not_available"},
		`{"provider":"anthropic","credit_id":"x"}`:              {http.StatusBadRequest, "reset_credits_not_supported"},
		`{"provider":"codex","credit_id":"x","extra":true}`:     {http.StatusBadRequest, "invalid_body"},
		`{"provider":"codex","credit_id":"x","use_it":"twice"}`: {http.StatusBadRequest, "invalid_body"},
	} {
		response := doAs(t, srv, &operator, "POST", "/api/usage/reset-credit-uses", body)
		if response.Code != want.status || decodeInto[errorAnswer](t, response).Error.Code != want.code {
			t.Errorf("%s: status %d, body %s; want %d %s", body, response.Code, response.Body.String(), want.status, want.code)
		}
	}
}

// A try Codex did not answer may have used the credit, so it is retried with
// the same key, and Codex then says whether it did.
func TestAnUnansweredTryIsRetriedWithTheSameKey(t *testing.T) {
	srv, store, _ := resetCreditServer(t, `"error":{"code":-32603,"message":"backend timed out"}`)

	response := doAs(t, srv, &operator, "POST", "/api/usage/reset-credit-uses", useRecordedCredit)
	if response.Code != http.StatusBadGateway {
		t.Fatalf("status = %d; body %s", response.Code, response.Body.String())
	}
	failed := decodeInto[errorAnswer](t, response)
	if failed.Error.Code != "reset_credit_use_unanswered" || !strings.Contains(failed.Error.Message, "backend timed out") ||
		failed.Use.State != usage.ResetCreditUseFailed {
		t.Fatalf("answer = %+v", failed)
	}

	// The second press reaches a Codex that answers.
	command, logPath := codextest.FakeAppServer(t, codextest.RateLimitsResult, `"result":{"outcome":"alreadyRedeemed"}`)
	client, err := codex.New(command, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	srv = New(store, nil, nil, client, nil, nil, time.Hour, SpendCollectors{})
	retry := doAs(t, srv, &operator, "POST", "/api/usage/reset-credit-uses/"+itoa(failed.Use.ID)+"/retry", "")
	if retry.Code != http.StatusOK {
		t.Fatalf("retry status = %d; body %s", retry.Code, retry.Body.String())
	}
	answered := decodeInto[resetCreditUseAnswer](t, retry).Use
	if answered.Outcome != "alreadyRedeemed" || answered.IdempotencyKey != failed.Use.IdempotencyKey ||
		answered.RetryOfID == nil || *answered.RetryOfID != failed.Use.ID {
		t.Errorf("retry = %+v", answered)
	}
	sent, err := os.ReadFile(logPath)
	if err != nil || !strings.Contains(string(sent), `"idempotencyKey":"`+failed.Use.IdempotencyKey+`"`) {
		t.Errorf("the retry did not send the first try's key; sent:\n%s (%v)", sent, err)
	}

	again := doAs(t, srv, &operator, "POST", "/api/usage/reset-credit-uses/"+itoa(failed.Use.ID)+"/retry", "")
	if again.Code != http.StatusConflict || decodeInto[errorAnswer](t, again).Error.Code != "reset_credit_use_not_retryable" {
		t.Errorf("second retry: status %d, body %s; want 409 reset_credit_use_not_retryable", again.Code, again.Body.String())
	}
}

func TestUsingAResetCreditNeedsCodex(t *testing.T) {
	srv := New(newTestUsageStore(t), nil, nil, nil, nil, nil, time.Hour, SpendCollectors{})
	response := doAs(t, srv, &operator, "POST", "/api/usage/reset-credit-uses", useRecordedCredit)
	if response.Code != http.StatusServiceUnavailable || decodeInto[errorAnswer](t, response).Error.Code != "codex_off" {
		t.Errorf("status %d, body %s; want 503 codex_off", response.Code, response.Body.String())
	}
}

func TestTheUsesListNeedsAProviderAndABoundedLimit(t *testing.T) {
	srv, _, _ := resetCreditServer(t, `"result":{"outcome":"reset"}`)
	for target, code := range map[string]string{
		"/api/usage/reset-credit-uses":                          "provider_required",
		"/api/usage/reset-credit-uses?provider=codex&limit=0":   "invalid_limit",
		"/api/usage/reset-credit-uses?provider=codex&limit=201": "invalid_limit",
		"/api/usage/reset-credit-uses?provider=codex&limit=x":   "invalid_limit",
	} {
		response := doAs(t, srv, &operator, "GET", target, "")
		if response.Code != http.StatusBadRequest || decodeInto[errorAnswer](t, response).Error.Code != code {
			t.Errorf("%s: status %d, body %s; want 400 %s", target, response.Code, response.Body.String(), code)
		}
	}
}

func TestTheLimitsAnswerCarriesTheResetCredits(t *testing.T) {
	srv, _, _ := resetCreditServer(t, `"result":{"outcome":"reset"}`)
	limits := decodeInto[map[string]*usage.ProviderLimits](t, doAs(t, srv, &operator, "GET", "/api/usage/limits", ""))
	credits := limits["codex"].ResetCredits
	if credits == nil || credits.AvailableCount != 1 || len(credits.Credits) != 1 || credits.Credits[0].ExpiresAt == nil {
		t.Errorf("codex reset credits = %+v", credits)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
