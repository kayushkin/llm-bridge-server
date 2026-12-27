// Package bridgeclient is the orchestrator's client of llm-bridge-server's
// own routes, called in process: it reads sessions, this server's and those
// on the servers connected to it, reads chat briefs and model roles, and
// creates, messages and configures the orchestrator's home session.
package bridgeclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/kayushkin/llm-bridge/msg"
)

// SessionInfo is the subset of a session's info blob the orchestrator cares
// about (the full blob also carries the system prompt, tools, etc.).
type SessionInfo struct {
	Model      string `json:"model"`
	WorkingDir string `json:"working_dir"`
}

// Session mirrors the fields llm-bridge-server returns from GET /sessions that
// the Orchestrator cares about. Unknown fields are ignored.
type Session struct {
	SessionID        string      `json:"session_id"`
	InstanceID       string      `json:"instance_id"`
	HarnessSessionID string      `json:"harness_session_id"`
	DisplayName      string      `json:"display_name"`
	Harness          string      `json:"harness"`
	State            string      `json:"state"` // running | idle | error | ...
	PID              int         `json:"pid"`
	Purpose          string      `json:"purpose"`  // autoworker | subagent | chat | renamer | ...
	Type             string      `json:"type"`     // interactive | autonomous | system | herald
	Origin           string      `json:"origin"`   // frontend | scheduler | llm-bridge-* | ask | ...
	AgentID          string      `json:"agent_id"` // e.g. session-renamer, when spawned as a worker
	CreatedAt        string      `json:"created_at"`
	UpdatedAt        string      `json:"updated_at"`
	Info             SessionInfo `json:"info"`
	PrincipalID      string      `json:"principal_id"`
	// WorkingDir is the directory the session's harness runs in, fixed when
	// the session is created.
	WorkingDir string `json:"working_dir"`
	// SpendUSD is the session's total spend across every harness process it
	// has run in, as llm-bridge-server derives it; MaxBudgetUSD its ceiling,
	// zero for none.
	SpendUSD     float64 `json:"spend_usd"`
	MaxBudgetUSD float64 `json:"max_budget_usd"`
	// HarnessConfig carries the model and the effort the session is pinned to.
	HarnessConfig struct {
		Model  string `json:"model"`
		Effort string `json:"effort"`
	} `json:"harness_config"`
}

// Terminal reports whether the session is done with its current turn. A worker
// "finished" when it transitions from a non-terminal state into a terminal one.
func (s Session) Terminal() bool {
	switch s.State {
	case "idle", "done", "complete", "completed", "error", "failed",
		"stopped", "aborted", "cancelled", "canceled":
		return true
	default:
		return false
	}
}

// Client calls this server's own routes. The orchestrator runs inside
// llm-bridge-server, so its client reaches the routes in process as the
// server itself (the internal service): no token, no socket.
type Client struct {
	BaseURL string
	HTTP    *http.Client
}

// New builds a client whose requests go to baseURL through httpClient: the
// in-process client the server hands its own background work.
func New(baseURL string, httpClient *http.Client) *Client {
	return &Client{BaseURL: baseURL, HTTP: httpClient}
}

// Model is the part of model-store's model row the home session is pinned
// with.
type Model struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Name     string `json:"name"`
}

// ModelOfRole reads the first model of a model-store role
// (GET /models/api/roles/{role}). A role that names no model with an id is an
// error: the home session must never run on a guessed model.
func (c *Client) ModelOfRole(ctx context.Context, role string) (Model, error) {
	var out Model
	if err := c.do(ctx, http.MethodGet, "/models/api/roles/"+url.PathEscape(role), nil, &out); err != nil {
		return Model{}, fmt.Errorf("model-store role %q: %w", role, err)
	}
	if out.ID == "" {
		return Model{}, fmt.Errorf("model-store role %q answered a model with no id", role)
	}
	return out, nil
}

// LocalHomeInstance reads the instance with its machine so the home session can
// check that the harness will see the files on this server.
func (c *Client) LocalHomeInstance(ctx context.Context, id string) (msg.Instance, error) {
	var instance msg.Instance
	if err := c.do(ctx, http.MethodGet, "/instances/"+url.PathEscape(id), nil, &instance); err != nil {
		return msg.Instance{}, fmt.Errorf("read home session instance %q: %w", id, err)
	}
	if instance.ID != id || !instance.Enabled || instance.Machine == nil || instance.Machine.Transport != msg.TransportLocal {
		return msg.Instance{}, fmt.Errorf("home session needs an enabled local instance, check %q", id)
	}
	return instance, nil
}

// StatusError is an answer from the bridge outside 2xx, with the body it sent.
type StatusError struct {
	Method string
	Path   string
	Status int
	Body   string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("bridge %s %s: status %d: %s", e.Method, e.Path, e.Status, e.Body)
}

// ErrSessionNotFound is llm-bridge-server's own 404 for one session: the
// session does not exist there.
var ErrSessionNotFound = errors.New("session not found in llm-bridge-server")

// bridgeSessionNotFoundBody is what llm-bridge-server writes with its 404 for
// a session it does not have (http.Error, so plain text; the trailing newline
// is trimmed). Any other 404, such as Go's "404 page not found" for a route
// the server does not have, means the bridge URL or path is wrong.
const bridgeSessionNotFoundBody = "session not found"

// Session reads one session. A session the bridge does not have is
// ErrSessionNotFound; any other failure, including a 404 with any other body,
// is an error of its own, never read as "gone".
func (c *Client) Session(ctx context.Context, sessionID string) (Session, error) {
	var out Session
	err := c.do(ctx, http.MethodGet, "/sessions/"+sessionID, nil, &out)
	var statusError *StatusError
	if errors.As(err, &statusError) && statusError.Status == http.StatusNotFound && statusError.Body == bridgeSessionNotFoundBody {
		return Session{}, fmt.Errorf("%s: %w", sessionID, ErrSessionNotFound)
	}
	if err != nil {
		return Session{}, err
	}
	return out, nil
}

// CreateSession creates a session and returns it as the bridge stored it.
func (c *Client) CreateSession(ctx context.Context, request msg.CreateSessionRequest) (Session, error) {
	var out Session
	if err := c.do(ctx, http.MethodPost, "/sessions", request, &out); err != nil {
		return Session{}, err
	}
	if out.SessionID == "" {
		return Session{}, fmt.Errorf("bridge POST /sessions answered with no session_id")
	}
	return out, nil
}

// Send puts a message into a session as a user turn and returns the bridge's
// message id. The bridge answers once the message is delivered, before the
// turn has run.
func (c *Client) Send(ctx context.Context, sessionID, message string) (string, error) {
	var out struct {
		MessageID string `json:"message_id"`
	}
	err := c.do(ctx, http.MethodPost, "/sessions/"+sessionID+"/send", msg.SendMessageRequest{Message: message}, &out)
	return out.MessageID, err
}

// Rename sets a session's display name as chosen by a person, which stops the
// bridge's renamer from replacing it.
func (c *Client) Rename(ctx context.Context, sessionID, displayName string) error {
	err := c.do(ctx, http.MethodPost, "/sessions/"+sessionID+"/rename", msg.RenameSessionRequest{DisplayName: displayName}, nil)
	return err
}

// SetFolder files a session in a folder. Filing leaves the session's open
// signals and loose ends as they are, in the Archive folder too, unlike
// POST /sessions/{id}/mark-done, which dismisses the signals.
func (c *Client) SetFolder(ctx context.Context, sessionID, folder string) error {
	return c.do(ctx, http.MethodPut, "/sessions/"+sessionID+"/folder", msg.SetSessionFolderRequest{Folder: folder}, nil)
}

// The bodies of POST /sessions/{id}/config this client sends, one setting
// each.
type (
	maxBudgetConfig struct {
		MaxBudget float64 `json:"max_budget"`
	}
	modelConfig struct {
		Model string `json:"model"`
	}
	effortConfig struct {
		Effort string `json:"effort"`
	}
)

// SetMaxBudget sets the session's spend ceiling; zero removes it.
func (c *Client) SetMaxBudget(ctx context.Context, sessionID string, maxBudgetUSD float64) error {
	err := c.do(ctx, http.MethodPost, "/sessions/"+sessionID+"/config", maxBudgetConfig{MaxBudget: maxBudgetUSD}, nil)
	return err
}

// SetModel pins the session to a model id.
func (c *Client) SetModel(ctx context.Context, sessionID, model string) error {
	err := c.do(ctx, http.MethodPost, "/sessions/"+sessionID+"/config", modelConfig{Model: model}, nil)
	return err
}

// SetEffort pins the session's reasoning effort ("low" … "max"); the bridge
// applies it to a running process and to every later spawn.
func (c *Client) SetEffort(ctx context.Context, sessionID, effort string) error {
	err := c.do(ctx, http.MethodPost, "/sessions/"+sessionID+"/config", effortConfig{Effort: effort}, nil)
	return err
}

// do sends one request and decodes a 2xx answer into out (when out is not
// nil). Any other status is a *StatusError carrying the bridge's own words,
// so a caller can tell a 404 from the rest.
func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("bridge %s %s: encode: %w", method, path, err)
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("bridge %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("bridge %s %s: read answer: %w", method, path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &StatusError{Method: method, Path: path, Status: resp.StatusCode, Body: strings.TrimSpace(string(answer))}
	}
	if out != nil {
		if err := json.Unmarshal(answer, out); err != nil {
			return fmt.Errorf("bridge %s %s: decode: %w", method, path, err)
		}
	}
	return nil
}

// PeerConnections lists this bridge's connections to other llm-bridge-servers,
// removed ones included, as the bridge answers GET /peer-connections.
func (c *Client) PeerConnections(ctx context.Context) ([]msg.PeerConnectionView, error) {
	var out []msg.PeerConnectionView
	err := c.do(ctx, http.MethodGet, "/peer-connections", nil, &out)
	return out, err
}

// PeerSessions reads GET /sessions on the server at the other end of the
// connection, through this bridge's proxy. Every id in the answer is that
// server's, never this one's.
func (c *Client) PeerSessions(ctx context.Context, connectionID string) ([]Session, error) {
	var out []Session
	err := c.do(ctx, http.MethodGet, "/peer-connections/"+connectionID+"/proxy/sessions", nil, &out)
	return out, err
}

// SessionBriefs reads the briefs of the named sessions with their open loose
// ends (GET /session-briefs). A session no turn has briefed is simply absent.
func (c *Client) SessionBriefs(ctx context.Context, sessionIDs []string) ([]msg.SessionBriefView, error) {
	if len(sessionIDs) == 0 {
		return []msg.SessionBriefView{}, nil
	}
	query := url.Values{"loose_end_state": {string(msg.LooseEndOpen)}}
	for _, id := range sessionIDs {
		query.Add("session_id", id)
	}
	var out []msg.SessionBriefView
	err := c.do(ctx, http.MethodGet, "/session-briefs?"+query.Encode(), nil, &out)
	return out, err
}
