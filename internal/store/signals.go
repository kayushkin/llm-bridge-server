package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// Signal is the canonical type from llm-bridge/msg/signal.go. As with
// Session, the API type lives in msg/ so the generated TypeScript stays in
// sync; this alias keeps store code reading naturally.
type Signal = msg.Signal

// SignalFilter narrows a ListSignals query. A zero filter lists everything.
type SignalFilter struct {
	SessionID string
	State     msg.SignalState
	Surface   msg.SignalSurface
	Kind      msg.SignalKind
	// Source narrows to the signals one kind of producer raised. Empty means
	// "don't narrow".
	Source msg.SignalSource
	// LinkedTodoID narrows to the signals propagated to one noteboard todo.
	// This is the query a todo surface makes to decide whether to show a
	// badge, so it must never match the unlinked rows: an empty filter means
	// "don't narrow", never "the ones with no link".
	LinkedTodoID string
	// OwnedByPrincipalID narrows to the signals raised by sessions started as
	// one principal. Set by the server from the caller's verified identity
	// by request authorization. Empty means "don't narrow".
	OwnedByPrincipalID string
	// OwnedThroughPeerPrincipalID narrows further to signals of sessions a
	// connected server started through this peer principal for one of its
	// users. Set by the server beside OwnedByPrincipalID.
	OwnedThroughPeerPrincipalID string
	// SessionTypes narrows to the signals raised by sessions of any of these
	// types — the person's own chats (interactive) apart from background
	// agents (autonomous, system, …). Read from the session row, which owns
	// the type; the copy on the signal is what the session was when it raised
	// it. Empty means "don't narrow".
	SessionTypes []msg.SessionType
	// Limit caps the returned rows. Zero means no cap.
	Limit int
}

// signalColumns selects the fields scanSignal reads, in its order.
const signalColumns = `id, session_id, session_type, kind, source, request_id, surface, title, body, options, allow_freeform, allow_multiple_options, answer, severity, state, linked_todo_id, audience, customer_reply_draft, created_at, resolved_at`

func scanSignal(sc interface{ Scan(...any) error }) (*Signal, error) {
	var sig Signal
	var sessionType, kind, source, surface, severity, state, audience string
	var options, answer, customerReplyDraft string
	var resolvedAt sql.NullTime
	err := sc.Scan(
		&sig.ID, &sig.SessionID, &sessionType, &kind, &source, &sig.RequestID,
		&surface, &sig.Title, &sig.Body, &options, &sig.AllowFreeform,
		&sig.AllowMultipleOptions, &answer,
		&severity, &state, &sig.LinkedTodoID, &audience, &customerReplyDraft,
		&sig.CreatedAt, &resolvedAt,
	)
	if err != nil {
		return nil, err
	}
	sig.SessionType = msg.SessionType(sessionType)
	sig.Kind = msg.SignalKind(kind)
	sig.Source = msg.SignalSource(source)
	sig.Surface = msg.SignalSurface(surface)
	sig.Severity = msg.SignalSeverity(severity)
	sig.State = msg.SignalState(state)
	sig.Audience = msg.SignalAudience(audience)
	if customerReplyDraft != "" {
		var parsed msg.SignalCustomerReplyDraft
		if err := json.Unmarshal([]byte(customerReplyDraft), &parsed); err != nil {
			return nil, fmt.Errorf("signal %s: unmarshal customer reply draft: %w", sig.ID, err)
		}
		sig.CustomerReplyDraft = &parsed
	}
	if options != "" {
		if err := json.Unmarshal([]byte(options), &sig.Options); err != nil {
			return nil, fmt.Errorf("signal %s: unmarshal options: %w", sig.ID, err)
		}
	}
	if answer != "" {
		var parsed msg.SignalAnswer
		if err := json.Unmarshal([]byte(answer), &parsed); err != nil {
			return nil, fmt.Errorf("signal %s: unmarshal answer: %w", sig.ID, err)
		}
		sig.Answer = &parsed
	}
	if resolvedAt.Valid {
		t := resolvedAt.Time
		sig.ResolvedAt = &t
	}
	return &sig, nil
}

// CreateSignal persists a new signal. The caller supplies ID; CreatedAt and
// State default to now/open when left zero.
func (s *Store) CreateSignal(sig *Signal) error {
	if sig.ID == "" {
		return fmt.Errorf("signal id is required")
	}
	// A signal belongs to a session, except one a message from a connected
	// server raised, which belongs to no session and names its message in
	// RequestID.
	if sig.SessionID == "" && sig.Source != msg.SignalSourcePeerMessage {
		return fmt.Errorf("signal session_id is required")
	}
	if sig.Source == msg.SignalSourcePeerMessage && sig.RequestID == "" {
		return fmt.Errorf("a peer_message signal names its message in request_id")
	}
	if sig.CreatedAt.IsZero() {
		sig.CreatedAt = time.Now().UTC()
	}
	if sig.State == "" {
		sig.State = msg.SignalStateOpen
	}
	options := ""
	if len(sig.Options) > 0 {
		raw, err := json.Marshal(sig.Options)
		if err != nil {
			return fmt.Errorf("marshal signal options: %w", err)
		}
		options = string(raw)
	}
	answer := ""
	if sig.Answer != nil {
		raw, err := json.Marshal(sig.Answer)
		if err != nil {
			return fmt.Errorf("marshal signal answer: %w", err)
		}
		answer = string(raw)
	}
	customerReplyDraft := ""
	if sig.CustomerReplyDraft != nil {
		raw, err := json.Marshal(sig.CustomerReplyDraft)
		if err != nil {
			return fmt.Errorf("marshal signal customer reply draft: %w", err)
		}
		customerReplyDraft = string(raw)
	}
	var resolvedAt any
	if sig.ResolvedAt != nil {
		resolvedAt = *sig.ResolvedAt
	}
	_, err := s.db.Exec(
		`INSERT INTO signals (`+signalColumns+`) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20)`,
		sig.ID, sig.SessionID, string(sig.SessionType), string(sig.Kind), string(sig.Source),
		sig.RequestID, string(sig.Surface), sig.Title, sig.Body, options, sig.AllowFreeform,
		sig.AllowMultipleOptions, answer, string(sig.Severity), string(sig.State),
		sig.LinkedTodoID, string(sig.Audience), customerReplyDraft, sig.CreatedAt, resolvedAt,
	)
	if err != nil {
		return err
	}
	s.notifySignalsChanged(sig.SessionID)
	return nil
}

// GetSignal looks up one signal by id.
func (s *Store) GetSignal(id string) (*Signal, error) {
	return scanSignal(s.dbRO.QueryRow(`SELECT `+signalColumns+` FROM signals WHERE id=$1`, id))
}

// ListSignals returns signals matching the filter, newest first.
func (s *Store) ListSignals(filter SignalFilter) ([]Signal, error) {
	query := `SELECT ` + signalColumns + ` FROM signals WHERE 1=1`
	var args queryArguments
	if filter.SessionID != "" {
		query += ` AND session_id=` + args.add(filter.SessionID)
	}
	if filter.State != "" {
		query += ` AND state=` + args.add(string(filter.State))
	}
	if filter.Surface != "" {
		query += ` AND surface=` + args.add(string(filter.Surface))
	}
	if filter.Kind != "" {
		query += ` AND kind=` + args.add(string(filter.Kind))
	}
	if filter.Source != "" {
		query += ` AND source=` + args.add(string(filter.Source))
	}
	if filter.LinkedTodoID != "" {
		query += ` AND linked_todo_id=` + args.add(filter.LinkedTodoID)
	}
	if filter.OwnedByPrincipalID != "" {
		query += ` AND session_id IN (SELECT bridge_id FROM sessions WHERE principal_id=` + args.add(filter.OwnedByPrincipalID) + `)`
	}
	if filter.OwnedThroughPeerPrincipalID != "" {
		query += ` AND session_id IN (SELECT session_id FROM session_peer_origins WHERE peer_principal_id=` + args.add(filter.OwnedThroughPeerPrincipalID) + `)`
	}
	if len(filter.SessionTypes) > 0 {
		sessionTypes := make([]string, len(filter.SessionTypes))
		for index, sessionType := range filter.SessionTypes {
			sessionTypes[index] = string(sessionType)
		}
		query += ` AND session_id IN (SELECT bridge_id FROM sessions WHERE type = ANY(` + args.add(sessionTypes) + `))`
	}
	// created_at ties are common (one AskUserQuestion mints a row per
	// question in the same millisecond), so id breaks the tie — without it
	// the database picks, and a LIMIT would drop arbitrary rows.
	query += ` ORDER BY created_at DESC, id`
	if filter.Limit > 0 {
		query += ` LIMIT ` + args.add(filter.Limit)
	}
	rows, err := s.dbRO.Query(query, args...)
	if err != nil {
		return nil, err
	}
	return collectSignals(rows)
}

func collectSignals(rows *sql.Rows) ([]Signal, error) {
	defer rows.Close()
	var signals []Signal
	for rows.Next() {
		sig, err := scanSignal(rows)
		if err != nil {
			return nil, err
		}
		signals = append(signals, *sig)
	}
	return signals, rows.Err()
}

// ListSignalsByRequestID returns the signals minted from one parked hook
// request. A single AskUserQuestion carries an array of questions and mints
// one signal per question, so this is a set, not a single row.
func (s *Store) ListSignalsByRequestID(sessionID, requestID string) ([]Signal, error) {
	if requestID == "" {
		return nil, nil
	}
	rows, err := s.dbRO.Query(
		`SELECT `+signalColumns+` FROM signals WHERE session_id=$1 AND request_id=$2 ORDER BY created_at, id`,
		sessionID, requestID,
	)
	if err != nil {
		return nil, err
	}
	return collectSignals(rows)
}

// ResolveSignal moves a signal out of the open state, stamping the answer
// and resolved_at. Passing a nil answer resolves without one (a dismissal,
// or a notification acknowledgement). Resolving an already-resolved signal
// is a no-op: the first resolution is the one that happened, and a duplicate
// resolve click must not overwrite it.
func (s *Store) ResolveSignal(id string, state msg.SignalState, answer *msg.SignalAnswer) error {
	if state == msg.SignalStateOpen {
		return fmt.Errorf("ResolveSignal: %q is not a resolved state", state)
	}
	payload := ""
	if answer != nil {
		raw, err := json.Marshal(answer)
		if err != nil {
			return fmt.Errorf("marshal signal answer: %w", err)
		}
		payload = string(raw)
	}
	// Read the session before the write: after it, a resolve that changed
	// nothing is indistinguishable from one that did, and the notify below
	// has to name the session either way.
	sig, err := s.GetSignal(id)
	if err != nil {
		return err
	}
	res, err := s.db.Exec(
		`UPDATE signals SET state=$1, answer=$2, resolved_at=$3 WHERE id=$4 AND state=$5`,
		string(state), payload, time.Now().UTC(), id, string(msg.SignalStateOpen),
	)
	if err != nil {
		return err
	}
	// Announce only a real transition. The WHERE clause makes this a no-op
	// when the signal was already resolved — two surfaces resolving the same
	// question race here by design — and announcing a no-op would have every
	// client re-read for nothing.
	if n, err := res.RowsAffected(); err == nil && n > 0 {
		s.notifySignalsChanged(sig.SessionID)
	}
	return nil
}
