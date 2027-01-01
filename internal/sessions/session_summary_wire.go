package sessions

import (
	"encoding/json"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// The wire types below mirror chat-core/src/net/types.ts EXACTLY (camelCase
// field names, RFC3339+offset timestamps). See docs/WIRE.md — that contract is
// authoritative and these structs must serialize to it. All chat-page endpoints
// are additive; nothing here changes an existing endpoint's shape.

// SessionSummary is the projected sidebar row. Deliberately omits the heavy
// info / harness_config blobs.
type SessionSummary struct {
	SessionID   string `json:"sessionId"`
	State       string `json:"state"`
	Harness     string `json:"harness"`
	InstanceID  string `json:"instanceId"`
	Type        string `json:"type"`
	Purpose     string `json:"purpose"`
	Mode        string `json:"mode"`
	FolderName  string `json:"folderName"`
	DisplayName string `json:"displayName"`
	AgentID     string `json:"agentId"`
	// BundleID is the bundle-store id the session was started with, or ""
	// (see msg.ManagedSession.BundleID).
	BundleID string `json:"bundleId"`
	// ManagerSessionID is the bridge session id of the session that spawned this
	// one; empty for a top-level session. Named exactly as chat-core's
	// SessionSummary already declares it (`managerSessionId`), which the SSE
	// upsert path has always carried — this list is what was missing it.
	ManagerSessionID string `json:"managerSessionId"`
	// SpendUSD is the session's cost estimate so far, in US dollars — every
	// session, oneshot calls included (msg.ManagedSession.SpendUSD).
	SpendUSD float64 `json:"spendUsd"`
	// Status is the session's whole status, exactly as msg.SessionStatus
	// serializes it — the same JSON the session-list stream's upsert carries
	// and the same an EventSessionStatus carries, so a client has one decoder
	// for all three. It is NOT re-keyed to camelCase like the fields around
	// it: a second spelling of one struct is a second thing to keep in step.
	// State above is Status.State, kept for the consumers that filter on it.
	Status    *msg.SessionStatus `json:"status"`
	UpdatedAt string             `json:"updatedAt"`
	CreatedAt string             `json:"createdAt"`
	// WorkingDir is the directory the session was started in, the same
	// value as the full record's working_dir; "" when none was recorded. It
	// lets a list reader place a session by its repo without fetching each
	// session whole.
	WorkingDir string `json:"workingDir"`
	// PrincipalID is who the session was started as, principal-store's id;
	// "" for a session started as no principal. The sidebar's starter marker
	// and its principal filter read it.
	PrincipalID string `json:"principalId"`
	// ControlledBy is msg.ManagedSession.ControlledBy. "harness" is a subagent
	// that runs inside its parent's process, which every direct action is
	// refused on (not_bridge_controlled), so a client offers none.
	ControlledBy string `json:"controlledBy"`

	// PersonaName is the character the chat speaks as; "" for none.
	PersonaName string `json:"personaName"`
}

// SummaryLookupRequest is the POST /sessions/summary body: the same query the
// GET takes on its query string, re-encoded because the id lookups outgrow a
// URL (see HandleSessionsSummaryLookup). List fields are named as the
// collections they are (`types`, `session_ids`), where the GET spells them as
// one repeated singular parameter (`type=a&type=b`) — same values, each
// encoding's own convention.
//
// The two id fields are pointers because absent and present-but-empty mean
// different things here (omitted = don't narrow; empty = a 400), and a plain
// slice cannot carry that distinction through encoding/json.
type SummaryLookupRequest struct {
	Limit  int    `json:"limit,omitempty"`
	Before string `json:"before,omitempty"`

	Harnesses []string `json:"harnesses,omitempty"`
	States    []string `json:"statuses,omitempty"`
	Types     []string `json:"types,omitempty"`
	Purposes  []string `json:"purposes,omitempty"`
	Modes     []string `json:"modes,omitempty"`
	Machines  []string `json:"machines,omitempty"`
	// Principals: an empty string in it asks for sessions started as no principal.
	Principals []string `json:"principals,omitempty"`

	SessionIDs        *[]string `json:"session_ids,omitempty"`
	ManagerSessionIDs *[]string `json:"manager_session_ids,omitempty"`
}

// ValidatorsLookupRequest is the POST /sessions/validators body: the same id
// set the GET takes as `?ids=a,b,c`, as a JSON array. No pointer here, unlike
// SummaryLookupRequest's id fields: absent and empty both mean "check
// nothing" and both answer an empty map, so the distinction JSON loses is one
// this endpoint never had.
type ValidatorsLookupRequest struct {
	IDs []string `json:"ids,omitempty"`
}

// SummaryResponse is the /sessions/summary wire shape. Next is null when there
// are no more pages; Revision doubles as the ETag.
type SummaryResponse struct {
	Sessions []SessionSummary `json:"sessions"`
	Next     *string          `json:"next"`
	Revision string           `json:"revision"`
}

// Validator is the cheap staleness currency (matches types.ts Validator).
type Validator struct {
	MaxEventID int64  `json:"maxEventId"`
	EventCount int    `json:"eventCount"`
	UpdatedAt  string `json:"updatedAt"`
}

// bundleEntry is one session's slot in RecentBundleResponse: its summary plus
// its materialized turn model. Model is carried as raw JSON — the TurnModel
// shape is owned by log-store (which produced it), so bridge-server passes it
// through unchanged rather than re-declaring the type (layers are transparent).
type bundleEntry struct {
	Summary SessionSummary  `json:"summary"`
	Model   json.RawMessage `json:"model"`

	// Stream is where to resume this session's event stream so that the bundled model
	// and the stream meet exactly — the same fact `SessionMessagesResponse` carries, for
	// the same reason. Without it a bundle-warmed session is opened with no resume
	// point, the click path skips its fetch because the model is already in the store,
	// and the server replays the entire current turn at a client that has all of it.
	// That is most sessions on a cold boot, so omitting it here would leave the whole
	// mechanism unreachable for exactly the sessions people open first.
	Stream StreamResumePoint `json:"stream"`
}

// summaryFromRow formats a projected store row into the wire SessionSummary,
// rendering timestamps as RFC3339 with offset.
func summaryFromRow(r store.SessionSummaryRow) SessionSummary {
	return SessionSummary{
		SessionID:   r.SessionID,
		State:       r.State,
		Harness:     r.Harness,
		InstanceID:  r.InstanceID,
		Type:        r.Type,
		Purpose:     r.Purpose,
		Mode:        r.Mode,
		FolderName:  r.FolderName,
		DisplayName: r.DisplayName,
		AgentID:     r.AgentID,
		BundleID:    r.BundleID,
		UpdatedAt:   formatWireTime(r.UpdatedAt),
		CreatedAt:   formatWireTime(r.CreatedAt),

		ManagerSessionID: r.ManagerSessionID,
		SpendUSD:         r.SpendUSD,
		Status:           r.Status,
		WorkingDir:       r.WorkingDir,
		PrincipalID:      r.PrincipalID,
		ControlledBy:     r.ControlledBy,
		PersonaName:      r.PersonaName,
	}
}

// formatWireTime renders a time as RFC3339 with offset, never naive. Zero time
// yields "".
func formatWireTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}
