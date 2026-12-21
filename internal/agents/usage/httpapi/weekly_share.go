package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/agents/usage"
	"github.com/kayushkin/llm-bridge-server/internal/agents/usage/anthropic"
	"github.com/kayushkin/llm-bridge-server/internal/agents/usage/codex"
	"github.com/kayushkin/llm-bridge-server/internal/harnesscatalog"
	sessionlogstore "github.com/kayushkin/llm-bridge-server/internal/sessionlog/store"
	"github.com/kayushkin/llm-bridge-server/internal/store"
)

// Cache only the provider's calibration. A session's live dollars and its
// cost before each reset belong to that session alone.
type sessionCosts struct {
	sessions   *store.Store
	log        *sessionlogstore.Store
	mu         sync.Mutex
	byProvider map[string]providerRates
}

type providerRates struct {
	snapshotAt int64
	rates      []usage.WeeklyRate
}

// UseSessionCosts connects the session stores before the server starts.
func (s *Server) UseSessionCosts(sessions *store.Store, log *sessionlogstore.Store) {
	s.sessionCosts = &sessionCosts{sessions: sessions, log: log, byProvider: make(map[string]providerRates)}
}

func (s *Server) handleSessionWeeklyShare(w http.ResponseWriter, r *http.Request) {
	if s.sessionCosts == nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("session costs are unavailable"))
		return
	}
	session, err := s.sessionCosts.sessions.GetSession(r.PathValue("id"))
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	provider := harnesscatalog.HarnessUsageProvider[session.Harness]
	share, available, err := s.sessionWeeklyShare(r.Context(), session, provider)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if !available {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, share)
}

func (s *Server) sessionWeeklyShare(ctx context.Context, session *store.Session, provider string) (usage.SessionWeeklyShare, bool, error) {
	var share usage.SessionWeeklyShare
	var window string
	switch provider {
	case "anthropic":
		window = anthropic.WindowSevenDay
	case resetCreditProviderCodex:
		window = codex.WindowWeekly
	default:
		return share, false, nil
	}
	latest, err := s.store.LatestLimits(provider)
	if err != nil || latest == nil {
		return share, false, err
	}
	s.markStaleness(latest)
	week := latest.Windows[window]
	if latest.IsStale() || week == nil || week.Scope != nil || week.ResetsAt == nil || *week.ResetsAt <= time.Now().Unix() {
		return share, false, nil
	}
	since := time.Unix(latest.SnapshotAt, 0).Add(-28 * 24 * time.Hour)
	resets, err := s.store.SuccessfulResets(ctx, provider, since.Unix())
	if err != nil {
		return share, false, err
	}
	if len(resets) > 0 && resets[len(resets)-1] > latest.SnapshotAt {
		// The credit worked but the first reading after it has yet to arrive.
		return share, false, nil
	}
	filter := usage.LimitHistoryFilter{Provider: provider, Window: window, Since: since.Unix(), Until: latest.SnapshotAt}
	rates, err := s.weeklyRates(ctx, filter, resets)
	if err != nil {
		return share, false, err
	}
	current := rates[len(rates)-1]
	share = usage.SessionWeeklyShare{
		SessionID: session.SessionID, Provider: provider, SnapshotAt: latest.SnapshotAt,
		StaleAfter: *latest.StaleAfter, ResetsAt: *week.ResetsAt, AccountPercent: week.UsedPercent,
		WeeklyUSD: current.WeeklyUSD(), MeasuredPercent: current.Percent,
	}
	if session.CreatedAt.Unix() < current.Start {
		boundaries := make([]int64, len(rates))
		for i, rate := range rates {
			boundaries[i] = rate.Start
		}
		totals, err := s.sessionCosts.log.SessionCostsBefore(ctx, session.SessionID, boundaries)
		if err != nil {
			return share, false, err
		}
		share.ApplyPreviousCosts(rates, totals)
	}
	return share, true, nil
}

func (s *Server) weeklyRates(ctx context.Context, filter usage.LimitHistoryFilter, resets []int64) ([]usage.WeeklyRate, error) {
	costs := s.sessionCosts
	costs.mu.Lock()
	defer costs.mu.Unlock()
	if cached, ok := costs.byProvider[filter.Provider]; ok && cached.snapshotAt == filter.Until {
		return cached.rates, nil
	}
	history, err := s.store.HistoryLimits(filter)
	if err != nil {
		return nil, err
	}
	if len(history) == 0 {
		return nil, fmt.Errorf("%s has no history for its latest %s reading", filter.Provider, filter.Window)
	}
	hours, err := costs.hourlyUSD(ctx, filter)
	if err != nil {
		return nil, err
	}
	rates := usage.WeeklyRates(history, resets, hours)
	costs.byProvider[filter.Provider] = providerRates{snapshotAt: filter.Until, rates: rates}
	return rates, nil
}

func (costs *sessionCosts) hourlyUSD(ctx context.Context, filter usage.LimitHistoryFilter) (map[int64]float64, error) {
	growth, err := costs.log.HourlySessionCosts(ctx, time.Unix(filter.Since, 0))
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(growth))
	for i, entry := range growth {
		ids[i] = entry.SessionID
	}
	harnesses, err := costs.sessions.SessionHarnesses(ctx, ids)
	if err != nil {
		return nil, err
	}
	hours := make(map[int64]float64)
	for _, entry := range growth {
		if harnesscatalog.HarnessUsageProvider[harnesses[entry.SessionID]] == filter.Provider {
			hours[entry.HourStart] += entry.USD
		}
	}
	return hours, nil
}
