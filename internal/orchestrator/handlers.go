package orchestrator

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/agentsummary"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/changes"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/orchestratorstore"
)

// The handlers of /orchestrator/. The server mounts each under its pattern
// and answers 503 orchestrator_off for every one while orchestrator.enabled
// is off; README.md lists them. Errors use the server's envelope,
// {"error":{"code","message"}}.

// writeJSONWithStatus writes value as the JSON body of an answer with status.
func writeJSONWithStatus(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("[orchestrator] ERROR write a %d answer: %v", status, err)
	}
}

// writeText writes text as a plain answer with status.
func writeText(w http.ResponseWriter, status int, text string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	if _, err := w.Write([]byte(text)); err != nil {
		log.Printf("[orchestrator] ERROR write a %d answer: %v", status, err)
	}
}

func wantsText(r *http.Request) bool { return r.URL.Query().Get("format") == "text" }

// decodeBody reads a JSON object into target, refusing a key target does not
// have; an empty body is an empty object when emptyIsAllowed.
func decodeBody(w http.ResponseWriter, r *http.Request, target any, emptyIsAllowed bool) bool {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_request", "read the body: "+err.Error())
		return false
	}
	if len(bytes.TrimSpace(raw)) == 0 && emptyIsAllowed {
		return true
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_request", "the body must be a JSON object with only the fields this route takes: "+err.Error())
		return false
	}
	return true
}

// nonNegativeIntegerOr reads a query value as a whole number of at least 0,
// or answers fallback when it is absent.
func nonNegativeIntegerOr(w http.ResponseWriter, r *http.Request, name string, fallback int) (int, bool) {
	value := r.URL.Query().Get(name)
	if value == "" {
		return fallback, true
	}
	number, err := strconv.Atoi(value)
	if err != nil || number < 0 {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("%s must be a whole number of at least 0, not %q", name, value))
		return 0, false
	}
	return number, true
}

func writeStoreError(w http.ResponseWriter, err error) {
	httpjson.WriteJSONError(w, http.StatusInternalServerError, "orchestrator_store_failed", err.Error())
}

func writeServerReadError(w http.ResponseWriter, err error) {
	httpjson.WriteJSONError(w, http.StatusBadGateway, "server_read_failed", err.Error())
}

// HandleBrief serves GET /orchestrator/brief: what finished since the last
// sweep and the open todos, without moving the sweep cursor; only a sweep
// moves it, once it has checked the finished chats for leftovers.
func (s *Service) HandleBrief(w http.ResponseWriter, r *http.Request) {
	read, err := s.readSweep(r.Context())
	if err != nil {
		writeServerReadError(w, err)
		return
	}
	if wantsText(r) {
		writeText(w, http.StatusOK, read.brief.Text())
		return
	}
	httpjson.WriteJSON(w, read.brief)
}

// HandleAgentSummary serves GET /orchestrator/agent-summary: the sessions
// here and on each connected server, grouped, with the cards linked to each,
// as the agents part is made. window_hours, per_category (default 15) and
// include_system tune it.
func (s *Service) HandleAgentSummary(w http.ResponseWriter, r *http.Request) {
	windowHours, ok := nonNegativeIntegerOr(w, r, "window_hours", agentsummary.DefaultWindowHours)
	if !ok {
		return
	}
	perCategory, ok := nonNegativeIntegerOr(w, r, "per_category", 15)
	if !ok {
		return
	}
	includeSystem := r.URL.Query().Get("include_system")
	options := agentsummary.Options{WindowHours: windowHours, PerCategory: perCategory, IncludeSystem: includeSystem == "true" || includeSystem == "1"}
	sessions, err := s.bridge.SessionsChangedSince(r.Context(), options.WindowStart(time.Now()))
	if err != nil {
		writeServerReadError(w, err)
		return
	}
	remarks, err := s.openRemarksBySession(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	peers := agentsummary.ReadPeers(r.Context(), s.bridge)
	summary := agentsummary.Assemble(r.Context(), sessions, peers, s.cards, s.bridge, remarks, time.Now(), options)
	if wantsText(r) {
		writeText(w, http.StatusOK, summary.Rendered)
		return
	}
	httpjson.WriteJSON(w, summary)
}

// HandleTaskHistory serves GET /orchestrator/task-history/{item}: a todo's
// revisions as the issues store answers them, newest first, holding only
// states the todo has already left. An id that does not exist reads as an
// empty list, as the issues store answers it.
func (s *Service) HandleTaskHistory(w http.ResponseWriter, r *http.Request) {
	revisions, err := s.todos.Revisions(r.Context(), r.PathValue("item"))
	if err != nil {
		writeServerReadError(w, err)
		return
	}
	httpjson.WriteJSON(w, revisions)
}

// homeSessionAnswer is GET /orchestrator/home-session's answer.
type homeSessionAnswer struct {
	SessionID string `json:"session_id"`
}

// HandleHomeSession serves GET /orchestrator/home-session: the home
// session's id, creating the session when there is none or the server no
// longer has it.
func (s *Service) HandleHomeSession(w http.ResponseWriter, r *http.Request) {
	session, err := s.home.Ensure(r.Context())
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusBadGateway, "home_session_unavailable", err.Error())
		return
	}
	httpjson.WriteJSON(w, homeSessionAnswer{SessionID: session.SessionID})
}

// HandleTakeChanges serves POST /orchestrator/home-session/changes, which
// the home session's UserPromptSubmit hook calls at the start of every turn,
// whoever sent the message. It reads the session (which records its spend
// and sets its ceiling), refreshes the persona copy, recomputes the context
// parts, answers what changed since the session last received them (the
// whole of every part the first time), and advances the cursor. ?format=text
// answers the text the turn gets, which is what the hook prints.
func (s *Service) HandleTakeChanges(w http.ResponseWriter, r *http.Request) {
	session, err := s.home.Ensure(r.Context())
	if err != nil {
		writeChangesFailure(w, r, http.StatusBadGateway, "home_session_unavailable", "the orchestrator could not read the home session, so it cannot say what changed: "+err.Error())
		return
	}
	if id := r.Header.Get("X-Orchestrator-Session"); id != "" && id != session.SessionID {
		writeChangesFailure(w, r, http.StatusConflict, "home_session_replaced", "this chat is no longer the orchestrator's home session")
		return
	}
	var warnings []string
	if err := s.home.CopyPersona(r.Context()); err != nil {
		warnings = append(warnings, "WARNING: the persona could not be copied into the home session's directory, so the next spawn loads the last copy: "+err.Error())
	}
	parts := s.contextParts(r.Context(), "home session turn", true)
	taken, err := s.delivered.Take(r.Context(), session.SessionID, parts, time.Now())
	if err != nil {
		writeChangesFailure(w, r, http.StatusInternalServerError, "orchestrator_store_failed", "the orchestrator could not read or advance what the home session last received: "+err.Error())
		return
	}
	writeChanges(w, r, taken, s.textForTurn(r.Context(), warnings, taken))
}

// HandlePeekChanges serves GET /orchestrator/home-session/changes: what the
// next turn would get, without advancing the cursor or touching the home
// session.
func (s *Service) HandlePeekChanges(w http.ResponseWriter, r *http.Request) {
	record, onRecord, err := s.store.HomeSession(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if !onRecord {
		httpjson.WriteJSONError(w, http.StatusNotFound, "no_home_session", "there is no home session yet; GET /orchestrator/home-session creates it")
		return
	}
	parts := s.contextParts(r.Context(), "peek at the changes", false)
	peeked, err := s.delivered.Peek(r.Context(), record.SessionID, parts, time.Now())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeChanges(w, r, peeked, s.textForTurn(r.Context(), nil, peeked))
}

// changesAnswer is the JSON answer of the changes routes.
type changesAnswer struct {
	Changes changes.Changes `json:"changes"`
	Text    string          `json:"text"`
}

type codexHookContext struct {
	Event string `json:"hookEventName"`
	Text  string `json:"additionalContext"`
}

type codexHookAnswer struct {
	Output codexHookContext `json:"hookSpecificOutput"`
}

func writeChanges(w http.ResponseWriter, r *http.Request, delivery changes.Changes, text string) {
	if r.URL.Query().Get("format") == "codex" {
		httpjson.WriteJSON(w, codexHookAnswer{Output: codexHookContext{Event: "UserPromptSubmit", Text: text}})
		return
	}
	if wantsText(r) {
		writeText(w, http.StatusOK, text)
		return
	}
	httpjson.WriteJSON(w, changesAnswer{Changes: delivery, Text: text})
}

// writeChangesFailure answers a failure in words the turn can read: the hook
// prints the body of a failed answer before its own warning.
func writeChangesFailure(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	if wantsText(r) {
		writeText(w, status, "WARNING: "+message+"\n")
		return
	}
	httpjson.WriteJSONError(w, status, code, message)
}

// homeSessionMessageRequest is POST /orchestrator/home-session/messages'
// body.
type homeSessionMessageRequest struct {
	Message string `json:"message"`
	Trigger string `json:"trigger"`
}

// homeSessionMessageAnswer is its answer.
type homeSessionMessageAnswer struct {
	SessionID string `json:"session_id"`
	MessageID string `json:"message_id"`
	Trigger   string `json:"trigger"`
}

// HandleHomeSessionMessage serves POST /orchestrator/home-session/messages:
// a message into the home session. Autonomous mode gates every trigger but
// "user" (409 while it is off), and the weekly limit gates them all (429 once
// the week's spend, read fresh from the session, has reached it). The
// trigger is required, so a caller that leaves it out is not taken for a
// person.
func (s *Service) HandleHomeSessionMessage(w http.ResponseWriter, r *http.Request) {
	var request homeSessionMessageRequest
	if !decodeBody(w, r, &request, false) {
		return
	}
	if strings.TrimSpace(request.Message) == "" || request.Trigger == "" {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_request", `message and trigger are required; trigger is "user" for a person's message, anything else ("cron") is autonomous`)
		return
	}
	sessionID, messageID, err := s.sendHeldToTheLimits(r.Context(), request.Message, request.Trigger)
	switch {
	case errors.Is(err, errAutonomousModeOff):
		httpjson.WriteJSONError(w, http.StatusConflict, "autonomous_mode_off", fmt.Sprintf("%v (trigger %q)", err, request.Trigger))
	case errors.Is(err, errWeekLimitReached):
		httpjson.WriteJSONError(w, http.StatusTooManyRequests, "week_limit_reached", err.Error())
	case errors.Is(err, errHomeSessionUnavailable):
		httpjson.WriteJSONError(w, http.StatusBadGateway, "home_session_unavailable", err.Error())
	case err != nil:
		writeStoreError(w, err)
	default:
		httpjson.WriteJSON(w, homeSessionMessageAnswer{SessionID: sessionID, MessageID: messageID, Trigger: request.Trigger})
	}
}

// sweepAnswer is POST /orchestrator/sweeps' answer.
type sweepAnswer struct {
	Receipt orchestratorstore.SweepReceipt `json:"receipt"`
	Summary string                         `json:"summary"`
}

// HandleRunSweep serves POST /orchestrator/sweeps: one sweep, answered with
// its receipt. The orchestrator_sweep background work task calls it every
// two hours. It answers 502 when the sweep could not read what finished.
func (s *Service) HandleRunSweep(w http.ResponseWriter, r *http.Request) {
	receipt, err := s.Sweep(r.Context())
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusBadGateway, "sweep_failed", err.Error())
		return
	}
	httpjson.WriteJSON(w, sweepAnswer{Receipt: receipt, Summary: receipt.Summary()})
}

// sweepsAnswer is GET /orchestrator/sweeps' answer.
type sweepsAnswer struct {
	Receipts                []orchestratorstore.SweepReceipt           `json:"receipts"`
	SweepSessionsBeforeCode []orchestratorstore.SweepSessionBeforeCode `json:"sweep_sessions_before_code"`
}

// HandleListSweeps serves GET /orchestrator/sweeps: the newest sweeps'
// receipts, oldest first, and the sweep sessions that ran before the sweep
// moved into code.
func (s *Service) HandleListSweeps(w http.ResponseWriter, r *http.Request) {
	receipts, err := s.store.SweepReceipts(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	before, err := s.store.SweepSessionsBeforeCode(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	httpjson.WriteJSON(w, sweepsAnswer{Receipts: receipts, SweepSessionsBeforeCode: before})
}

// HandleListLeftovers serves GET /orchestrator/leftovers: the leftovers,
// oldest first: the open ones, or those in the states ?state= names
// (repeatable; "all" for every one).
func (s *Service) HandleListLeftovers(w http.ResponseWriter, r *http.Request) {
	states := r.URL.Query()["state"]
	switch {
	case len(states) == 0:
		states = []string{orchestratorstore.LeftoverOpen}
	case len(states) == 1 && states[0] == "all":
		states = nil
	}
	leftovers, err := s.store.Leftovers(r.Context(), states...)
	if errors.Is(err, orchestratorstore.ErrUnknownLeftoverState) {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_request", err.Error()+`; the states are open, dismissed, cleared, or "all"`)
		return
	}
	if err != nil {
		writeStoreError(w, err)
		return
	}
	httpjson.WriteJSON(w, leftovers)
}

// dismissLeftoverRequest is POST /orchestrator/leftovers/{id}/dismiss' body.
type dismissLeftoverRequest struct {
	Because string `json:"because"`
}

// HandleDismissLeftover serves POST /orchestrator/leftovers/{id}/dismiss
// {"because"}: an open leftover marked as meant to stay.
func (s *Service) HandleDismissLeftover(w http.ResponseWriter, r *http.Request) {
	var request dismissLeftoverRequest
	if !decodeBody(w, r, &request, false) {
		return
	}
	leftover, err := s.store.DismissLeftover(r.Context(), r.PathValue("id"), request.Because, time.Now())
	switch {
	case errors.Is(err, orchestratorstore.ErrUnknownLeftover):
		httpjson.WriteJSONError(w, http.StatusNotFound, "unknown_leftover", err.Error())
	case errors.Is(err, orchestratorstore.ErrLeftoverNotOpen):
		httpjson.WriteJSONError(w, http.StatusConflict, "leftover_not_open", err.Error())
	case errors.Is(err, orchestratorstore.ErrDismissalNeedsAReason):
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_request", err.Error())
	case err != nil:
		writeStoreError(w, err)
	default:
		httpjson.WriteJSON(w, leftover)
	}
}

// HandleInputHealth serves GET /orchestrator/input-health: each input's
// health, 200 while every input reads fine and 503 while any is failing or
// stale, for healthcheck to alert on.
func (s *Service) HandleInputHealth(w http.ResponseWriter, r *http.Request) {
	report, err := s.inputReport(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	status := http.StatusOK
	if !report.Healthy {
		status = http.StatusServiceUnavailable
	}
	writeJSONWithStatus(w, status, report)
}

// Remarks are the orchestrator's own notes on sessions, for the person: the
// part of its output that sits beside each chat's brief. The server owns the
// brief and its loose ends, and the remarks live in the orchestrator's
// module; the signals page reads both, joined on the session id.

// HandleListRemarks serves GET /orchestrator/remarks?session_id=…&
// include_closed=true: open remarks, oldest first; session_id repeats.
func (s *Service) HandleListRemarks(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	remarks, err := s.store.Remarks(r.Context(), query["session_id"], query.Get("include_closed") == "true")
	if err != nil {
		writeStoreError(w, err)
		return
	}
	httpjson.WriteJSON(w, remarks)
}

// addRemarkRequest is POST /orchestrator/remarks' body.
type addRemarkRequest struct {
	SessionID string `json:"session_id"`
	Text      string `json:"text"`
}

// HandleAddRemark serves POST /orchestrator/remarks {"session_id","text"}.
func (s *Service) HandleAddRemark(w http.ResponseWriter, r *http.Request) {
	var request addRemarkRequest
	if !decodeBody(w, r, &request, false) {
		return
	}
	remark, err := s.store.AddRemark(r.Context(), request.SessionID, request.Text, time.Now().UTC())
	if errors.Is(err, orchestratorstore.ErrRemarkIncomplete) {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSONWithStatus(w, http.StatusCreated, remark)
}

// closeRemarkRequest is POST /orchestrator/remarks/{id}/close's body, which
// may be empty.
type closeRemarkRequest struct {
	Because string `json:"because"`
}

// HandleCloseRemark serves POST /orchestrator/remarks/{id}/close
// {"because"}.
func (s *Service) HandleCloseRemark(w http.ResponseWriter, r *http.Request) {
	var request closeRemarkRequest
	if !decodeBody(w, r, &request, true) {
		return
	}
	remark, err := s.store.CloseRemark(r.Context(), r.PathValue("id"), request.Because, time.Now().UTC())
	switch {
	case errors.Is(err, orchestratorstore.ErrUnknownRemark):
		httpjson.WriteJSONError(w, http.StatusNotFound, "unknown_remark", err.Error())
	case errors.Is(err, orchestratorstore.ErrRemarkClosed):
		httpjson.WriteJSONError(w, http.StatusConflict, "remark_closed", err.Error())
	case err != nil:
		writeStoreError(w, err)
	default:
		httpjson.WriteJSON(w, remark)
	}
}

// HandleOneShotRuns serves GET /orchestrator/runs?limit=: the one-shot
// `claude -p` runs that came before the home session, newest first (default
// 50). Nothing adds to them.
func (s *Service) HandleOneShotRuns(w http.ResponseWriter, r *http.Request) {
	limit, ok := nonNegativeIntegerOr(w, r, "limit", 50)
	if !ok {
		return
	}
	runs, err := s.store.RecentOneShotRuns(r.Context(), limit)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	httpjson.WriteJSON(w, runs)
}

// homeSessionSpend is the home session's spend as last read.
type homeSessionSpend struct {
	SessionID string    `json:"session_id"`
	SpendUSD  float64   `json:"spend_usd"`
	ReadAt    time.Time `json:"read_at"`
}

// costAnswer is GET /orchestrator/cost's answer.
type costAnswer struct {
	WeekStart          time.Time                               `json:"week_start"`
	WeekResetsAt       time.Time                               `json:"week_resets_at"`
	WeekLimitUSD       float64                                 `json:"week_limit_usd"`
	WeekSpentUSD       float64                                 `json:"week_spent_usd"`
	HomeSession        homeSessionSpend                        `json:"home_session"`
	OneShotRunsHistory map[string]orchestratorstore.CostWindow `json:"claude_p_run_history"`
}

// HandleCost serves GET /orchestrator/cost: the week's spend against its
// limit, the home session's own spend as last read, and the cost windows of
// the one-shot runs that came before the home session.
func (s *Service) HandleCost(w http.ResponseWriter, r *http.Request) {
	week, err := s.store.Week(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	settings, err := s.store.Settings(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	record, _, err := s.store.HomeSession(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	windows, err := s.store.OneShotCostWindows(r.Context(), time.Now(), week.Start)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	httpjson.WriteJSON(w, costAnswer{
		WeekStart:          week.Start,
		WeekResetsAt:       week.Start.AddDate(0, 0, 7),
		WeekLimitUSD:       settings.WeekLimitUSD,
		WeekSpentUSD:       week.SpentUSD,
		HomeSession:        homeSessionSpend{SessionID: record.SessionID, SpendUSD: record.LastSpendUSD, ReadAt: record.LastSpendReadAt},
		OneShotRunsHistory: windows,
	})
}

// HandleContext serves GET /orchestrator/context: the newest version of
// each live context part.
func (s *Service) HandleContext(w http.ResponseWriter, r *http.Request) {
	parts, err := s.currentContextParts(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	httpjson.WriteJSON(w, parts)
}

// HandleContextSnapshot serves POST /orchestrator/context/snapshot: the
// parts read and recorded now, then answered as GET /orchestrator/context.
func (s *Service) HandleContextSnapshot(w http.ResponseWriter, r *http.Request) {
	s.contextParts(r.Context(), "manual snapshot", false)
	s.HandleContext(w, r)
}

// HandleContextHistory serves GET /orchestrator/context/{part}/history?
// limit=: a part's versions, newest first (default 50).
func (s *Service) HandleContextHistory(w http.ResponseWriter, r *http.Request) {
	limit, ok := nonNegativeIntegerOr(w, r, "limit", 50)
	if !ok {
		return
	}
	versions, err := s.store.ContextPartHistory(r.Context(), r.PathValue("part"), limit)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	httpjson.WriteJSON(w, versions)
}

// HandleContextVersion serves GET /orchestrator/context/{part}/version/{id}.
func (s *Service) HandleContextVersion(w http.ResponseWriter, r *http.Request) {
	version, err := s.store.ContextPartVersionByID(r.Context(), r.PathValue("part"), r.PathValue("id"))
	if errors.Is(err, orchestratorstore.ErrUnknownContextPartVersion) {
		httpjson.WriteJSONError(w, http.StatusNotFound, "unknown_context_part_version", err.Error())
		return
	}
	if err != nil {
		writeStoreError(w, err)
		return
	}
	httpjson.WriteJSON(w, version)
}

// configView is the shape bridge-ui reads: the editable settings and the
// week's spend against its limit. The spend is as of the home session's last
// reading, taken at the start of every turn (week_spent_read_at).
type configView struct {
	Enabled         bool      `json:"enabled"`
	WeekLimitUSD    float64   `json:"week_limit_usd"`
	WeekSpentUSD    float64   `json:"week_spent_usd"`
	WeekRemaining   float64   `json:"week_remaining_usd"`
	WeekStart       time.Time `json:"week_start"`
	WeekResetsAt    time.Time `json:"week_resets_at"`
	WeekSpentReadAt time.Time `json:"week_spent_read_at,omitzero"`
	HomeSessionID   string    `json:"home_session_id"`
}

func (s *Service) view(r *http.Request) (configView, error) {
	settings, err := s.store.Settings(r.Context())
	if err != nil {
		return configView{}, err
	}
	week, err := s.store.Week(r.Context())
	if err != nil {
		return configView{}, err
	}
	record, _, err := s.store.HomeSession(r.Context())
	if err != nil {
		return configView{}, err
	}
	return configView{
		Enabled:         settings.Enabled,
		WeekLimitUSD:    settings.WeekLimitUSD,
		WeekSpentUSD:    week.SpentUSD,
		WeekRemaining:   max(settings.WeekLimitUSD-week.SpentUSD, 0),
		WeekStart:       week.Start,
		WeekResetsAt:    week.Start.AddDate(0, 0, 7),
		WeekSpentReadAt: week.ReadAt,
		HomeSessionID:   record.SessionID,
	}, nil
}

// HandleGetConfig serves GET /orchestrator/config.
func (s *Service) HandleGetConfig(w http.ResponseWriter, r *http.Request) {
	view, err := s.view(r)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	httpjson.WriteJSON(w, view)
}

// putConfigRequest is PUT /orchestrator/config's body: either field, or both.
type putConfigRequest struct {
	Enabled      *bool    `json:"enabled"`
	WeekLimitUSD *float64 `json:"week_limit_usd"`
}

// HandlePutConfig serves PUT /orchestrator/config {"enabled",
// "week_limit_usd"}: autonomous mode and the weekly limit.
func (s *Service) HandlePutConfig(w http.ResponseWriter, r *http.Request) {
	var request putConfigRequest
	if !decodeBody(w, r, &request, false) {
		return
	}
	_, err := s.store.UpdateSettings(r.Context(), request.Enabled, request.WeekLimitUSD)
	if errors.Is(err, orchestratorstore.ErrNegativeWeekLimit) {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.writeViewAfterCeilingChange(w, r)
}

// HandleResetWeek serves POST /orchestrator/config/reset-week: the week's
// spend counted again from the home session's spend now.
func (s *Service) HandleResetWeek(w http.ResponseWriter, r *http.Request) {
	// A fresh reading first, so the reset counts from the session's spend now.
	if _, err := s.home.Ensure(r.Context()); err != nil {
		httpjson.WriteJSONError(w, http.StatusBadGateway, "home_session_unavailable", "week not reset: the home session's spend could not be read: "+err.Error())
		return
	}
	if _, err := s.store.ResetWeek(r.Context()); err != nil {
		writeStoreError(w, err)
		return
	}
	s.writeViewAfterCeilingChange(w, r)
}

// ceilingNotSetAnswer is the 502 answer when the settings were saved and the
// home session's ceiling was not moved: the error, and the saved settings.
type ceilingNotSetAnswer struct {
	Error  ceilingNotSetError `json:"error"`
	Config configView         `json:"config"`
}

type ceilingNotSetError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// writeViewAfterCeilingChange gives the home session the ceiling the week now
// calls for, and answers with the view. The settings are saved either way; a
// ceiling that could not be set is a 502 saying so, with the view, since the
// session then still holds the old one.
func (s *Service) writeViewAfterCeilingChange(w http.ResponseWriter, r *http.Request) {
	_, ceilingErr := s.home.Ensure(r.Context())
	view, err := s.view(r)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if ceilingErr != nil {
		writeJSONWithStatus(w, http.StatusBadGateway, ceilingNotSetAnswer{
			Error: ceilingNotSetError{
				Code:    "home_session_ceiling_not_set",
				Message: "settings saved, but the home session's spend ceiling was not updated, so the session still holds the old one: " + ceilingErr.Error(),
			},
			Config: view,
		})
		return
	}
	httpjson.WriteJSON(w, view)
}
