// Package homesession keeps the orchestrator's home session: the one
// long-lived llm-bridge-server session the orchestrator lives in. orchestratord creates it
// once, records its id in the state file and reuses it across restarts. Only
// when llm-bridge-server answers 404 for it does orchestratord create another.
//
// The session runs Claude Code in a directory orchestratord owns, outside every
// repo. orchestratord writes two files there:
//
//   - CLAUDE.md, the persona rendered with the store addresses in force
//     (internal/persona), which Claude Code loads at every spawn of the
//     session. A copy and not a link, so nothing the orchestrator writes there
//     can reach the repo the persona lives in.
//   - .claude/settings.json, a UserPromptSubmit hook that takes the changes
//     since the last turn from orchestratord at the start of every turn, whoever
//     sent the message.
//
// The week's spend is the session's own spend_usd as llm-bridge-server
// reports it; the weekly limit becomes the session's max_budget, so the bridge
// itself stops the session where the week runs out.
package homesession

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/bridgeclient"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/orchestratorstore"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/persona"
	"github.com/kayushkin/llm-bridge/msg"
)

// Origin marks the session as made by orchestratord.
const Origin = "orchestrator"

// ChangesPath is the orchestratord route the hook calls.
const ChangesPath = "/home-session/changes"

// longChangesDirectory is where changes too long for a turn are written,
// under the home session's directory; keptLongChanges is how many are kept.
const (
	longChangesDirectory = "changes"
	keptLongChanges      = 50
)

// Options say how the home session is made.
type Options struct {
	Directory   string // the session's working directory
	PersonaPath string // the persona, rendered to Directory/CLAUDE.md
	// PersonaStores are the store addresses both personas are rendered
	// with, from config.Config.PersonaStores.
	PersonaStores persona.StoreAddresses
	// Who the sessions run as is not an option: it is the one principal
	// orchestratord's can_start_sessions_as grant names, read from
	// grant-store at each create (bridgeclient.PrincipalToStartSessionsAs).
	Model  string // the model id it is pinned to
	Effort string // the reasoning effort it is pinned to
	// PersonaName names the home session in the chat.
	PersonaName string
	// OrchestratorURL is where the hook reaches orchestratord, from OrchestratorURLFromListen.
	OrchestratorURL string
}

// DisplayName is the home session's name in the chat: the persona name
// alone, since the sidebar's orchestrator row already says what it is and is
// too narrow for more.
func (o Options) DisplayName() string { return o.PersonaName }

// Manager creates, reuses and configures the home session.
type Manager struct {
	bridge  *bridgeclient.Client
	store   *orchestratorstore.Store
	options Options
	mu      sync.Mutex
}

func New(bridgeClient *bridgeclient.Client, stateStore *orchestratorstore.Store, options Options) *Manager {
	return &Manager{bridge: bridgeClient, store: stateStore, options: options}
}

// OrchestratorURLFromListen turns orchestratord's listen address into the URL a local
// process reaches it at: ":8310" and "0.0.0.0:8310" are http://localhost:8310.
func OrchestratorURLFromListen(listen string) (string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", fmt.Errorf("listen address %q: %w", listen, err)
	}
	if port == "" {
		return "", fmt.Errorf("listen address %q has no port", listen)
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "localhost"
	}
	return "http://" + net.JoinHostPort(host, port), nil
}

// HookSettings is the .claude/settings.json the home session's directory
// carries. When orchestratord cannot answer, the hook says so in the turn rather
// than leave the turn looking as if nothing changed.
func HookSettings(orchestratorURL string) ([]byte, error) {
	changesURL := orchestratorURL + ChangesPath + "?format=text"
	command := fmt.Sprintf("curl -sS --max-time 55 --fail-with-body -X POST '%s' || echo 'WARNING: orchestratord POST %s failed (above); this turn does not carry the changes since the last one.'", changesURL, ChangesPath)
	settings := map[string]any{
		"hooks": map[string]any{
			"UserPromptSubmit": []any{
				map[string]any{"hooks": []any{map[string]any{"type": "command", "command": command, "timeout": 60}}},
			},
		},
	}
	return json.MarshalIndent(settings, "", "  ")
}

// PrepareDirectory makes the home session's directory and writes its
// settings and its copy of the persona. A hook written here reaches a running
// session only at its next spawn: Claude Code reads hooks when it starts
// (measured 2026-10-15: an edit to the hook mid-process was not run).
func (m *Manager) PrepareDirectory() error {
	if err := os.MkdirAll(filepath.Join(m.options.Directory, ".claude"), 0o755); err != nil {
		return fmt.Errorf("make the home session directory: %w", err)
	}
	settings, err := HookSettings(m.options.OrchestratorURL)
	if err != nil {
		return err
	}
	if err := writeIfDifferent(filepath.Join(m.options.Directory, ".claude", "settings.json"), settings); err != nil {
		return fmt.Errorf("write the home session's hook: %w", err)
	}
	return m.CopyPersona()
}

// CopyPersona renders the persona to CLAUDE.md in the home session's
// directory when the copy differs. A persona that cannot be read or rendered
// is an error: the session must not quietly run as someone else.
func (m *Manager) CopyPersona() error {
	rendered, err := m.renderPersona(m.options.PersonaPath)
	if err != nil {
		return fmt.Errorf("read the persona: %w", err)
	}
	if err := writeIfDifferent(filepath.Join(m.options.Directory, "CLAUDE.md"), rendered); err != nil {
		return fmt.Errorf("copy the persona into the home session directory: %w", err)
	}
	return nil
}

// renderPersona reads the persona at path and renders it with the store
// addresses in force.
func (m *Manager) renderPersona(path string) ([]byte, error) {
	text, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return persona.Render(filepath.Base(path), text, m.options.PersonaStores)
}

func writeIfDifferent(path string, content []byte) error {
	if current, err := os.ReadFile(path); err == nil && bytes.Equal(current, content) {
		return nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, content, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Ensure returns the home session as llm-bridge-server has it now. It creates
// one when none is on record, or when the bridge answers 404 for the one on
// record, and logs that loudly. Any other failure to read it is returned: a
// bridge that cannot answer is not a session that is gone, and creating a
// second session then would leave two.
//
// Every call records a reading of the session's spend and brings its
// max_budget, model and effort into line with the week's limit and Options.
func (m *Manager) Ensure(ctx context.Context) (bridgeclient.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	record, onRecord := m.orchestratorstore.HomeSession()
	if onRecord {
		session, err := m.bridgeclient.Session(ctx, record.SessionID)
		if err == nil && session.WorkingDir == m.options.Directory {
			return session, m.reconcile(ctx, session)
		}
		if err == nil {
			// The hook and the persona copy live in Options.Directory, and the
			// bridge cannot move a session, so one created elsewhere never
			// sees them. It stays in the bridge as history.
			log.Printf("HOME SESSION MOVED: home session %s runs in %s, not %s. Creating a new one there; the old one keeps its conversation but is no longer the home session.", record.SessionID, session.WorkingDir, m.options.Directory)
			return m.create(ctx)
		}
		if !errors.Is(err, bridgeclient.ErrSessionNotFound) {
			return bridgeclient.Session{}, fmt.Errorf("read home session %s: %w", record.SessionID, err)
		}
		log.Printf("HOME SESSION GONE: llm-bridge-server answers 404 for home session %s (created %s). Creating a new one; its conversation is lost, and its first turn gets the whole of every context part.", record.SessionID, record.CreatedAt.Format(time.RFC3339))
	}
	return m.create(ctx)
}

func (m *Manager) create(ctx context.Context) (bridgeclient.Session, error) {
	harnessConfig, err := json.Marshal(map[string]string{"model": m.options.Model, "effort": m.options.Effort})
	if err != nil {
		return bridgeclient.Session{}, err
	}
	principalID, err := m.bridgeclient.PrincipalToStartSessionsAs(ctx)
	if err != nil {
		return bridgeclient.Session{}, fmt.Errorf("create the home session: %w", err)
	}
	session, err := m.bridgeclient.CreateSession(ctx, msg.CreateSessionRequest{
		Harness:       msg.HarnessClaudeCode,
		DisplayName:   m.options.DisplayName(),
		PrincipalID:   principalID,
		WorkingDir:    m.options.Directory,
		Type:          msg.SessionTypeInteractive,
		Purpose:       msg.PurposeChat,
		Origin:        Origin,
		HarnessConfig: harnessConfig,
	})
	if err != nil {
		return bridgeclient.Session{}, fmt.Errorf("create the home session: %w", err)
	}
	if _, err := m.orchestratorstore.ReplaceHomeSession(session.SessionID, time.Now()); err != nil {
		return bridgeclient.Session{}, fmt.Errorf("record home session %s: %w", session.SessionID, err)
	}
	log.Printf("home session %s created as %s in %s on model %s at effort %s", session.SessionID, principalID, m.options.Directory, m.options.Model, m.options.Effort)
	// A name set at create is the bridge's to replace; a rename is a person's.
	if err := m.bridgeclient.Rename(ctx, session.SessionID, m.options.DisplayName()); err != nil {
		return session, fmt.Errorf("name home session %s: %w", session.SessionID, err)
	}
	return session, m.reconcile(ctx, session)
}

// reconcile records the session's spend and sets its ceiling, model and effort.
func (m *Manager) reconcile(ctx context.Context, session bridgeclient.Session) error {
	if err := m.orchestratorstore.RecordHomeSessionSpend(session.SessionID, session.SpendUSD, time.Now()); err != nil {
		return err
	}
	// The sweeps' spend comes off what the home session may spend.
	if err := m.readSweepSpend(ctx); err != nil {
		return err
	}
	ceiling, err := m.orchestratorstore.HomeSessionCeilingUSD()
	if err != nil {
		return err
	}
	if math.Abs(ceiling-session.MaxBudgetUSD) > 1e-9 {
		if err := m.bridgeclient.SetMaxBudget(ctx, session.SessionID, ceiling); err != nil {
			return fmt.Errorf("set home session %s ceiling to $%v: %w", session.SessionID, ceiling, err)
		}
		log.Printf("home session %s ceiling set to $%.6f (was $%.6f; spend $%.4f)", session.SessionID, ceiling, session.MaxBudgetUSD, session.SpendUSD)
	}
	if session.HarnessConfig.Model != m.options.Model {
		if err := m.bridgeclient.SetModel(ctx, session.SessionID, m.options.Model); err != nil {
			return fmt.Errorf("pin home session %s to model %s: %w", session.SessionID, m.options.Model, err)
		}
		log.Printf("home session %s re-pinned from model %q to %s", session.SessionID, session.HarnessConfig.Model, m.options.Model)
	}
	if session.HarnessConfig.Effort != m.options.Effort {
		if err := m.bridgeclient.SetEffort(ctx, session.SessionID, m.options.Effort); err != nil {
			return fmt.Errorf("pin home session %s to effort %s: %w", session.SessionID, m.options.Effort, err)
		}
		log.Printf("home session %s re-pinned from effort %q to %s", session.SessionID, session.HarnessConfig.Effort, m.options.Effort)
	}
	return nil
}

// Send puts message into the home session as a user turn.
func (m *Manager) Send(ctx context.Context, message string) (sessionID, messageID string, err error) {
	session, err := m.Ensure(ctx)
	if err != nil {
		return "", "", err
	}
	messageID, err = m.bridgeclient.Send(ctx, session.SessionID, message)
	if err != nil {
		return session.SessionID, "", fmt.Errorf("send to home session %s: %w", session.SessionID, err)
	}
	return session.SessionID, messageID, nil
}

// readSweepSpend records the spend of every sweep session young enough to
// still be read. One the bridge no longer has keeps its last reading.
func (m *Manager) readSweepSpend(ctx context.Context) error {
	now := time.Now()
	for _, sessionID := range m.orchestratorstore.SweepsToRead(now) {
		session, err := m.bridgeclient.Session(ctx, sessionID)
		if errors.Is(err, bridgeclient.ErrSessionNotFound) {
			log.Printf("sweep session %s is gone from llm-bridge-server; its last spend reading stands", sessionID)
			continue
		}
		if err != nil {
			return fmt.Errorf("read sweep session %s: %w", sessionID, err)
		}
		if err := m.orchestratorstore.RecordSweepSpend(sessionID, session.SpendUSD, now); err != nil {
			return err
		}
	}
	return nil
}
