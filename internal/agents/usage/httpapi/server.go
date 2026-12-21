// Package httpapi serves usage-store's routes: subscription limits, per-key
// spend and top-ups, and the old token totals. The server mounts it under
// /usage/ and hands it each request with that prefix taken off, so the
// paths are the ones the standalone service answered.
package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/agents/usage"
	"github.com/kayushkin/llm-bridge-server/internal/agents/usage/anthropic"
	"github.com/kayushkin/llm-bridge-server/internal/agents/usage/boundedtext"
	"github.com/kayushkin/llm-bridge-server/internal/agents/usage/codex"
	"github.com/kayushkin/llm-bridge-server/internal/agents/usage/devin"
	"github.com/kayushkin/llm-bridge-server/internal/agents/usage/spend"
)

// Server answers usage-store's routes. All but /health live under /api/usage.
type Server struct {
	store          *usage.Store
	sessionCosts   *sessionCosts
	tokenUsage     TokenUsageReader
	anthropic      *anthropic.Collector
	codex          *codex.Client
	devin          *devin.Reader
	limitsWatch    LimitsWatch
	limitsStaleAge time.Duration
	spendAnthropic *spend.AnthropicKeyCollector // nil when no admin key was discovered
	mux            *http.ServeMux

	// The per-provider admin-key hint from the most recent spend fetch,
	// written by the spend refresher and read by /spend/keys. Empty until the
	// first fetch completes.
	adminHintsMutex sync.Mutex
	adminHints      map[string]string
}

// LimitsWatch is told when the usage page is being looked at.
type LimitsWatch interface {
	MarkWatched()
}

// TokenUsageTotals is one agent, orchestrator and model's token totals over a
// period, as GET /api/usage answers them.
type TokenUsageTotals struct {
	Agent        string  `json:"agent"`
	Orchestrator string  `json:"orchestrator"`
	Model        string  `json:"model"`
	Messages     int     `json:"messages"`
	InputTokens  int64   `json:"input_tokens"`
	OutputTokens int64   `json:"output_tokens"`
	TotalTokens  int64   `json:"total_tokens"`
	CostUSD      float64 `json:"cost_usd"`
}

// TokenUsageReader reads the daily token counts an older orchestrator wrote
// into model-store: the totals of each agent, orchestrator and model over the
// last days days, the largest first.
type TokenUsageReader interface {
	TokenUsageOverTheLastDays(days int) ([]TokenUsageTotals, error)
}

type SpendCollectors struct {
	Anthropic *spend.AnthropicKeyCollector
}

// New builds the server. limitsStaleAge is how old a limits snapshot may be
// before responses mark it stale. cx is nil when codex limits are off, and
// devinReader when Devin's are.
func New(s *usage.Store, tokenUsage TokenUsageReader, ant *anthropic.Collector, cx *codex.Client, devinReader *devin.Reader, limitsWatch LimitsWatch, limitsStaleAge time.Duration, sc SpendCollectors) *Server {
	srv := &Server{
		store:          s,
		tokenUsage:     tokenUsage,
		anthropic:      ant,
		codex:          cx,
		devin:          devinReader,
		limitsWatch:    limitsWatch,
		limitsStaleAge: limitsStaleAge,
		spendAnthropic: sc.Anthropic,
		adminHints:     map[string]string{},
		mux:            http.NewServeMux(),
	}
	srv.routes()
	return srv
}

// SaveAdminHint records the per-provider admin-key partial-hint discovered on
// the latest fetch. Called by the spend refresher after a successful Fetch.
func (s *Server) SaveAdminHint(provider, hint string) {
	s.adminHintsMutex.Lock()
	defer s.adminHintsMutex.Unlock()
	s.adminHints[provider] = hint
}

func (s *Server) adminHint(provider string) string {
	s.adminHintsMutex.Lock()
	defer s.adminHintsMutex.Unlock()
	return s.adminHints[provider]
}

// RoutePatterns are the patterns routes registers, which the server mounts
// one by one under /usage/.
var RoutePatterns = []string{
	"GET /api/usage",
	"GET /api/usage/limits",
	"GET /api/usage/sessions/{id}/weekly-share",
	"GET /api/usage/limits/{provider}",
	"GET /api/usage/limits/{provider}/history",
	"POST /api/usage/limits/refresh",
	"POST /api/usage/limits/watch",
	"GET /api/usage/spend/keys",
	"GET /api/usage/spend/keys/{provider}/{api_key_id}/raw",
	"POST /api/usage/spend/refresh",
	"GET /api/usage/spend/topups",
	"POST /api/usage/spend/topups",
	"DELETE /api/usage/spend/topups/{id}",
	"GET /api/usage/reset-credit-uses",
	"POST /api/usage/reset-credit-uses",
	"POST /api/usage/reset-credit-uses/{id}/retry",
	"GET /health",
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/usage", s.handleUsage)
	s.mux.HandleFunc("GET /api/usage/limits", s.handleLimits)
	s.mux.HandleFunc("GET /api/usage/sessions/{id}/weekly-share", s.handleSessionWeeklyShare)
	s.mux.HandleFunc("GET /api/usage/limits/{provider}", s.handleProviderLimits)
	s.mux.HandleFunc("GET /api/usage/limits/{provider}/history", s.handleHistory)
	s.mux.HandleFunc("POST /api/usage/limits/refresh", s.handleRefresh)
	s.mux.HandleFunc("POST /api/usage/limits/watch", s.handleLimitsWatch)
	s.mux.HandleFunc("GET /api/usage/spend/keys", s.handleSpendKeys)
	s.mux.HandleFunc("GET /api/usage/spend/keys/{provider}/{api_key_id}/raw", s.handleSpendKeyRaw)
	s.mux.HandleFunc("POST /api/usage/spend/refresh", s.handleSpendRefresh)
	s.mux.HandleFunc("GET /api/usage/spend/topups", s.handleListTopups)
	s.mux.HandleFunc("POST /api/usage/spend/topups", s.handleAddTopup)
	s.mux.HandleFunc("DELETE /api/usage/spend/topups/{id}", s.handleDeleteTopup)
	s.mux.HandleFunc("GET /api/usage/reset-credit-uses", s.handleListResetCreditUses)
	s.mux.HandleFunc("POST /api/usage/reset-credit-uses", s.handleUseResetCredit)
	s.mux.HandleFunc("POST /api/usage/reset-credit-uses/{id}/retry", s.handleRetryResetCreditUse)
	s.mux.HandleFunc("GET /health", s.handleHealth)
}

// ServeHTTP answers one request whose path has no /usage prefix.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

// ---- token-usage aggregates (legacy) ----

// handleUsage answers the totals over the last day, week and month.
func (s *Server) handleUsage(w http.ResponseWriter, r *http.Request) {
	if s.tokenUsage == nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("this server has no model-store to read token usage from"))
		return
	}
	periods := map[string][]TokenUsageTotals{}
	for name, days := range map[string]int{"day": 1, "week": 7, "month": 30} {
		rows, err := s.tokenUsage.TokenUsageOverTheLastDays(days)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, fmt.Errorf("period query (%d days): %w", days, err))
			return
		}
		if rows == nil {
			rows = []TokenUsageTotals{}
		}
		periods[name] = rows
	}
	writeJSON(w, periods)
}

// ---- subscription limits (legacy) ----

func (s *Server) handleLimits(w http.ResponseWriter, r *http.Request) {
	out, err := s.LatestLimits()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, out)
}

// LatestLimits is every provider's latest snapshot with its StaleAfter set,
// the answer of GET /api/usage/limits. A provider with no snapshot is nil.
func (s *Server) LatestLimits() (map[string]*usage.ProviderLimits, error) {
	out := map[string]*usage.ProviderLimits{}
	for _, p := range []string{"anthropic", "codex", "devin"} {
		snap, err := s.store.LatestLimits(p)
		if err != nil {
			return nil, fmt.Errorf("latest %s: %w", p, err)
		}
		s.markStaleness(snap)
		out[p] = snap
	}
	return out, nil
}

// markStaleness sets StaleAfter from the snapshot's age budget.
func (s *Server) markStaleness(snap *usage.ProviderLimits) {
	if snap == nil {
		return
	}
	staleAfter := snap.SnapshotAt + int64(s.limitsStaleAge.Seconds())
	snap.StaleAfter = &staleAfter
}

// handleLimitsWatch records that the usage page is open, so limits are read
// on the watched interval for a while.
func (s *Server) handleLimitsWatch(w http.ResponseWriter, r *http.Request) {
	s.limitsWatch.MarkWatched()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleProviderLimits(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")
	snap, err := s.store.LatestLimits(provider)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if snap == nil {
		http.Error(w, `{"error":"no snapshot"}`, http.StatusNotFound)
		return
	}
	s.markStaleness(snap)
	writeJSON(w, snap)
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	f := usage.LimitHistoryFilter{
		Provider: r.PathValue("provider"),
		Window:   r.URL.Query().Get("window"),
	}
	// A bound that does not read is refused: ignored, it would run the history
	// with no bound at all.
	for _, bound := range []struct {
		name string
		into *int64
	}{{"since", &f.Since}, {"until", &f.Until}} {
		if v := r.URL.Query().Get(bound.name); v != "" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("%s must be unix seconds: %w", bound.name, boundedtext.Error(err)))
				return
			}
			*bound.into = n
		}
	}
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("limit must be a whole number: %w", boundedtext.Error(err)))
			return
		}
		f.Limit = n
	}
	rows, err := s.store.HistoryLimits(f)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if rows == nil {
		rows = []usage.LimitHistoryRow{}
	}
	writeJSON(w, rows)
}

func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	provider := r.URL.Query().Get("provider")
	switch provider {
	case "anthropic":
		snap, raw, err := s.anthropic.Fetch()
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		if err := s.store.SaveLimits(*snap, raw); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, snap)
	case "codex":
		if s.codex == nil {
			writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("codex limits are off: usage.codex_command is not set or not found"))
			return
		}
		snap, raw, err := s.codex.Read(r.Context())
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		if err := s.store.SaveLimits(*snap, raw); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, snap)
	case "devin":
		if s.devin == nil {
			writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("devin limits are off: usage.devin_status_directory is not set"))
			return
		}
		snap, raw, err := s.devin.Read()
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		if err := s.store.SaveLimits(*snap, raw); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, snap)
	default:
		http.Error(w, `{"error":"unknown provider"}`, http.StatusBadRequest)
	}
}

// ---- per-key spend + topups ----

// SpendKeysResponse is the per-provider, per-key shape returned by
// /api/usage/spend/keys. Each provider has an Account header (admin/parent
// row in the UI) plus per-key rows beneath. Window totals on KeyRow are
// computed from spend_daily at read time.
type SpendKeysResponse struct {
	Anthropic ProviderAccount `json:"anthropic"`
	OpenAI    ProviderAccount `json:"openai"`
}

type ProviderAccount struct {
	Configured         bool          `json:"configured"`
	AdminKeyHint       string        `json:"admin_key_hint"`
	Total24h           float64       `json:"total_usd_24h"`
	Total7d            float64       `json:"total_usd_7d"`
	Total30d           float64       `json:"total_usd_30d"`
	Topups             []usage.Topup `json:"topups"`
	TopupsTotalUSD     float64       `json:"topups_total_usd"`
	SpendSinceBaseline float64       `json:"spend_since_baseline"`
	RemainingUSD       *float64      `json:"remaining_usd"` // nil when no top-ups
	BalanceSince       *int64        `json:"balance_since"` // unix sec; nil when no top-ups
	Keys               []KeyRow      `json:"keys"`
}

type KeyRow struct {
	APIKeyID     string  `json:"api_key_id"`
	APIKeyName   string  `json:"api_key_name"`
	APIKeyHint   string  `json:"api_key_hint"`
	APIKeyStatus string  `json:"api_key_status"`
	Total24h     float64 `json:"total_usd_24h"`
	Total7d      float64 `json:"total_usd_7d"`
	Total30d     float64 `json:"total_usd_30d"`
	FetchedAt    int64   `json:"fetched_at"`
}

func (s *Server) handleSpendKeys(w http.ResponseWriter, r *http.Request) {
	anthropicAccount, err := s.assembleProvider("anthropic", s.spendAnthropic != nil)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	openAIAccount, err := s.assembleProvider("openai", false)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, SpendKeysResponse{Anthropic: anthropicAccount, OpenAI: openAIAccount})
}

// assembleProvider builds one ProviderAccount: pulls KeyMeta + per-window
// spend totals + top-ups and combines them.
//
// A read that fails fails the answer, with an error naming the provider and
// the read. Until 2026-12-12 each failure was logged and the answer went out
// 200 anyway, so an unreadable spend_daily table showed $0 spent and the
// whole credit still left — the direction that costs money (card 0e5d003c).
func (s *Server) assembleProvider(provider string, configured bool) (ProviderAccount, error) {
	out := ProviderAccount{
		Configured:   configured,
		AdminKeyHint: s.adminHint(provider),
		Topups:       []usage.Topup{},
		Keys:         []KeyRow{},
	}

	// Per-window totals: 24h / 7d / 30d. Cutoffs are UTC-day aligned to match
	// how spend_daily is keyed; "24h" is effectively today + yesterday.
	now := time.Now().UTC()
	perWindow := map[string]map[string]float64{}
	for _, window := range []struct {
		name  string
		since int64
	}{
		{"24h", now.AddDate(0, 0, -1).Truncate(24 * time.Hour).Unix()},
		{"7d", now.AddDate(0, 0, -7).Truncate(24 * time.Hour).Unix()},
		{"30d", now.AddDate(0, 0, -30).Truncate(24 * time.Hour).Unix()},
	} {
		totals, err := s.store.PerKeyTotals(provider, window.since)
		if err != nil {
			return ProviderAccount{}, fmt.Errorf("read %s per-key spend over %s: %w", provider, window.name, err)
		}
		perWindow[window.name] = totals
	}

	metas, err := s.store.ListKeyMeta(provider)
	if err != nil {
		return ProviderAccount{}, fmt.Errorf("read %s API keys: %w", provider, err)
	}
	for _, m := range metas {
		row := KeyRow{
			APIKeyID:     m.APIKeyID,
			APIKeyName:   m.APIKeyName,
			APIKeyHint:   m.APIKeyHint,
			APIKeyStatus: m.APIKeyStatus,
			Total24h:     perWindow["24h"][m.APIKeyID],
			Total7d:      perWindow["7d"][m.APIKeyID],
			Total30d:     perWindow["30d"][m.APIKeyID],
			FetchedAt:    m.FetchedAt,
		}
		out.Keys = append(out.Keys, row)
		out.Total24h += row.Total24h
		out.Total7d += row.Total7d
		out.Total30d += row.Total30d
	}

	// Top-ups + remaining computation. "Remaining" = sum(top-ups) − spend
	// since the earliest top-up date. If no top-ups, remaining is nil so the
	// UI knows to show the "Add credit" empty state instead of $0.
	topups, err := s.store.ListTopups(provider)
	if err != nil {
		return ProviderAccount{}, fmt.Errorf("read %s top-ups: %w", provider, err)
	}
	if topups != nil {
		out.Topups = topups
	}
	if len(out.Topups) > 0 {
		var topupsTotal float64
		for _, t := range out.Topups {
			topupsTotal += t.AmountUSD
		}
		baseline := out.Topups[0].OccurredAt
		spend, err := s.store.SumSpendSince(provider, "", baseline)
		if err != nil {
			return ProviderAccount{}, fmt.Errorf("read %s spend since the first top-up: %w", provider, err)
		}
		remaining := topupsTotal - spend
		out.TopupsTotalUSD = topupsTotal
		out.SpendSinceBaseline = spend
		out.RemainingUSD = &remaining
		out.BalanceSince = &baseline
	}

	return out, nil
}

func (s *Server) handleSpendKeyRaw(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")
	apiKeyID := r.PathValue("api_key_id")
	raw, err := s.store.LatestKeyRaw(provider, apiKeyID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if raw == "" {
		http.Error(w, `{"error":"no snapshot for that key"}`, http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte(raw))
}

func (s *Server) handleSpendRefresh(w http.ResponseWriter, r *http.Request) {
	provider := r.URL.Query().Get("provider")
	switch provider {
	case "anthropic":
		if s.spendAnthropic == nil {
			http.Error(w, `{"error":"anthropic admin credential not configured"}`, http.StatusNotFound)
			return
		}
		res, err := s.spendAnthropic.Fetch()
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		if err := s.persistAnthropic(res); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		s.SaveAdminHint("anthropic", res.AdminKeyHint)
		writeJSON(w, map[string]interface{}{"keys": len(res.Keys), "daily": len(res.Daily)})
	default:
		http.Error(w, `{"error":"unknown provider"}`, http.StatusBadRequest)
	}
}

// persistAnthropic writes one Fetch result into the store.
func (s *Server) persistAnthropic(res *spend.AnthropicResult) error {
	for _, m := range res.Keys {
		if err := s.store.SaveKeyMeta(m); err != nil {
			return fmt.Errorf("save key meta %s: %w", m.APIKeyID, err)
		}
	}
	for _, d := range res.Daily {
		if err := s.store.SaveDailySpend(d); err != nil {
			return fmt.Errorf("save daily %s/%s: %w", d.APIKeyID, d.Date, err)
		}
	}
	return nil
}

// ---- topups ----

func (s *Server) handleListTopups(w http.ResponseWriter, r *http.Request) {
	provider := r.URL.Query().Get("provider")
	if provider == "" {
		http.Error(w, `{"error":"provider query param required"}`, http.StatusBadRequest)
		return
	}
	topups, err := s.store.ListTopups(provider)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if topups == nil {
		topups = []usage.Topup{}
	}
	writeJSON(w, topups)
}

type topupRequest struct {
	Provider      string  `json:"provider"`
	AmountUSD     float64 `json:"amount_usd"`
	OccurredAt    int64   `json:"occurred_at"`     // unix sec, optional → defaults to now
	OccurredAtStr string  `json:"occurred_at_str"` // YYYY-MM-DD, optional → parsed UTC midnight
	Note          string  `json:"note"`
}

func (s *Server) handleAddTopup(w http.ResponseWriter, r *http.Request) {
	var req topupRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"invalid json"}`, http.StatusBadRequest)
		return
	}
	occurredAt := req.OccurredAt
	if occurredAt == 0 && req.OccurredAtStr != "" {
		t, err := time.Parse("2006-01-02", req.OccurredAtStr)
		if err != nil {
			// Bounded: occurred_at_str is caller-supplied, this service has no
			// auth and listens on every interface, and time.Parse quotes its
			// whole input back inside its own error twice. Measured against the
			// deployed binary, a 5 000-byte value rendered a 10 096-byte body.
			writeErr(w, http.StatusBadRequest, fmt.Errorf("occurred_at_str: %w", boundedtext.Error(err)))
			return
		}
		occurredAt = t.UTC().Unix()
	}
	if occurredAt == 0 {
		occurredAt = time.Now().Unix()
	}
	id, err := s.store.AddTopup(usage.Topup{
		Provider:   req.Provider,
		AmountUSD:  req.AmountUSD,
		OccurredAt: occurredAt,
		Note:       req.Note,
	})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, map[string]int64{"id": id})
}

func (s *Server) handleDeleteTopup(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, `{"error":"bad id"}`, http.StatusBadRequest)
		return
	}
	if err := s.store.DeleteTopup(id); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- misc ----

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]string{"status": "ok"})
}

func writeJSON(w http.ResponseWriter, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}
