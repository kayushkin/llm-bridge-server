// Package homesession keeps the orchestrator's home session: the one
// long-lived session the orchestrator lives in. The orchestrator creates it
// once, records its id in its module and reuses it across restarts. Only when
// the server answers 404 session not found for it, or it runs in another
// directory, does the orchestrator create another.
//
// The session runs Claude Code in a directory the orchestrator owns, outside
// every repo. The orchestrator writes two files there:
//
//   - CLAUDE.md, the persona (internal/orchestrator/persona) rendered with this
//     server's addresses, which Claude Code loads at every spawn of the
//     session.
//   - .claude/settings.json, a UserPromptSubmit hook that takes the changes
//     since the last turn from POST /orchestrator/home-session/changes at the
//     start of every turn, whoever sent the message, with the session's own
//     principal token.
//
// The week's spend is the session's own spend_usd as the server reports it;
// the weekly limit becomes the session's max_budget, so the server itself
// stops the session where the week runs out.
package homesession

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/bridgeclient"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/orchestratorstore"
	"github.com/kayushkin/llm-bridge-server/internal/orchestrator/persona"
	"github.com/kayushkin/llm-bridge/msg"
)

// Origin marks the session as made by the orchestrator.
const Origin = "orchestrator"

// ChangesPath is the route the hook calls, under the server's address.
const ChangesPath = "/orchestrator/home-session/changes"

// Options say how the home session is made, read from the stored settings
// each time they are needed.
type Options struct {
	// Persona holds what the persona names: the server's address, the
	// principal the session runs as, its directory and the changelog.
	Persona persona.Addresses
	Model   string // the model id it is pinned to
	Effort  string // the reasoning effort it is pinned to
	// PersonaName names the home session in the chat.
	PersonaName string
}

// Directory is the session's working directory.
func (o Options) Directory() string { return o.Persona.HomeSessionDirectory }

// DisplayName is the home session's name in the chat: the persona name
// alone, since the sidebar's orchestrator row already says what it is and is
// too narrow for more.
func (o Options) DisplayName() string { return o.PersonaName }

// Manager creates, reuses and configures the home session.
type Manager struct {
	bridge  *bridgeclient.Client
	store   *orchestratorstore.Store
	options func(ctx context.Context) (Options, error)
	mu      sync.Mutex
}

// New keeps the home session through bridgeClient, with its record in
// store, made as options says at the time.
func New(bridgeClient *bridgeclient.Client, store *orchestratorstore.Store, options func(ctx context.Context) (Options, error)) *Manager {
	return &Manager{bridge: bridgeClient, store: store, options: options}
}

// HookSettings is the .claude/settings.json the home session's directory
// carries. When the orchestrator cannot answer, the hook says so in the turn
// rather than leave the turn looking as if nothing changed.
func HookSettings(bridgeURL string) ([]byte, error) {
	changesURL := bridgeURL + ChangesPath + "?format=text"
	command := fmt.Sprintf(`curl -sS --max-time 55 --fail-with-body -X POST -H "Authorization: Bearer $LLM_BRIDGE_PRINCIPAL_TOKEN" '%s' || echo 'WARNING: POST %s failed (above); this turn does not carry the changes since the last one.'`, changesURL, ChangesPath)
	settings := claudeCodeSettings{Hooks: claudeCodeHooks{UserPromptSubmit: []claudeCodeHookMatcher{{Hooks: []claudeCodeHook{{Type: "command", Command: command, Timeout: 60}}}}}}
	return json.MarshalIndent(settings, "", "  ")
}

type claudeCodeSettings struct {
	Hooks claudeCodeHooks `json:"hooks"`
}

type claudeCodeHooks struct {
	UserPromptSubmit []claudeCodeHookMatcher `json:"UserPromptSubmit"`
}

type claudeCodeHookMatcher struct {
	Hooks []claudeCodeHook `json:"hooks"`
}

type claudeCodeHook struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

// PrepareDirectory makes the home session's directory and writes its
// settings and its copy of the persona. A hook written here reaches a running
// session only at its next spawn: Claude Code reads hooks when it starts
// (measured 2026-10-15: an edit to the hook mid-process was not run).
func (m *Manager) PrepareDirectory(ctx context.Context) error {
	options, err := m.options(ctx)
	if err != nil {
		return err
	}
	return prepareDirectory(options)
}

func prepareDirectory(options Options) error {
	if err := os.MkdirAll(filepath.Join(options.Directory(), ".claude"), 0o755); err != nil {
		return fmt.Errorf("make the home session directory: %w", err)
	}
	settings, err := HookSettings(options.Persona.BridgeURL)
	if err != nil {
		return err
	}
	if err := writeIfDifferent(filepath.Join(options.Directory(), ".claude", "settings.json"), settings); err != nil {
		return fmt.Errorf("write the home session's hook: %w", err)
	}
	return copyPersona(options)
}

// CopyPersona renders the persona to CLAUDE.md in the home session's
// directory when the copy differs. A persona that cannot be rendered is an
// error: the session must not quietly run as someone else.
func (m *Manager) CopyPersona(ctx context.Context) error {
	options, err := m.options(ctx)
	if err != nil {
		return err
	}
	return copyPersona(options)
}

func copyPersona(options Options) error {
	rendered, err := persona.Render(options.Persona)
	if err != nil {
		return err
	}
	if err := writeIfDifferent(filepath.Join(options.Directory(), "CLAUDE.md"), rendered); err != nil {
		return fmt.Errorf("copy the persona into the home session directory: %w", err)
	}
	return nil
}

func writeIfDifferent(path string, content []byte) error {
	if current, err := os.ReadFile(path); err == nil && bytes.Equal(current, content) {
		return nil
	}
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, content, 0o644); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

// Ensure returns the home session as the server has it now. It creates
// one when none is on record, or when the bridge answers 404 for the one on
// record, and logs that loudly. Any other failure to read it is returned: a
// server that cannot answer is not a session that is gone, and creating a
// second session then would leave two.
//
// Every call rewrites the directory's hook and persona when they changed,
// records a reading of the session's spend, and brings its max_budget, model
// and effort into line with the week's limit and Options.
func (m *Manager) Ensure(ctx context.Context) (bridgeclient.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	options, err := m.options(ctx)
	if err != nil {
		return bridgeclient.Session{}, err
	}
	if err := prepareDirectory(options); err != nil {
		return bridgeclient.Session{}, err
	}
	record, onRecord, err := m.store.HomeSession(ctx)
	if err != nil {
		return bridgeclient.Session{}, err
	}
	if onRecord {
		session, err := m.bridge.Session(ctx, record.SessionID)
		if err == nil && session.WorkingDir == options.Directory() {
			return session, m.reconcile(ctx, session, options)
		}
		if err == nil {
			// The hook and the persona copy live in the options' directory,
			// and the server cannot move a session, so one created elsewhere
			// never sees them. It stays as history.
			log.Printf("[orchestrator] HOME SESSION MOVED: home session %s runs in %s, not %s. Creating a new one there; the old one keeps its conversation but is no longer the home session.", record.SessionID, session.WorkingDir, options.Directory())
			return m.create(ctx, options)
		}
		if !errors.Is(err, bridgeclient.ErrSessionNotFound) {
			return bridgeclient.Session{}, fmt.Errorf("read home session %s: %w", record.SessionID, err)
		}
		log.Printf("[orchestrator] HOME SESSION GONE: the server answers 404 for home session %s (created %s). Creating a new one; its conversation is lost, and its first turn gets the whole of every context part.", record.SessionID, record.CreatedAt.Format(time.RFC3339))
	}
	return m.create(ctx, options)
}

// harnessSettings are the harness settings the home session is made with.
type harnessSettings struct {
	Model  string `json:"model"`
	Effort string `json:"effort"`
}

func (m *Manager) create(ctx context.Context, options Options) (bridgeclient.Session, error) {
	harnessConfig, err := json.Marshal(harnessSettings{Model: options.Model, Effort: options.Effort})
	if err != nil {
		return bridgeclient.Session{}, err
	}
	principalID := options.Persona.HomeSessionPrincipalID
	session, err := m.bridge.CreateSession(ctx, msg.CreateSessionRequest{
		Harness:       msg.HarnessClaudeCode,
		DisplayName:   options.DisplayName(),
		PrincipalID:   principalID,
		WorkingDir:    options.Directory(),
		Type:          msg.SessionTypeInteractive,
		Purpose:       msg.PurposeChat,
		Origin:        Origin,
		HarnessConfig: harnessConfig,
	})
	if err != nil {
		return bridgeclient.Session{}, fmt.Errorf("create the home session: %w", err)
	}
	if _, err := m.store.ReplaceHomeSession(ctx, session.SessionID, time.Now()); err != nil {
		return bridgeclient.Session{}, fmt.Errorf("record home session %s: %w", session.SessionID, err)
	}
	log.Printf("[orchestrator] home session %s created as %s in %s on model %s at effort %s", session.SessionID, principalID, options.Directory(), options.Model, options.Effort)
	// A name set at create is the server's to replace; a rename is a person's.
	if err := m.bridge.Rename(ctx, session.SessionID, options.DisplayName()); err != nil {
		return session, fmt.Errorf("name home session %s: %w", session.SessionID, err)
	}
	return session, m.reconcile(ctx, session, options)
}

// reconcile records the session's spend and sets its ceiling, model and effort.
func (m *Manager) reconcile(ctx context.Context, session bridgeclient.Session, options Options) error {
	if err := m.store.RecordHomeSessionSpend(ctx, session.SessionID, session.SpendUSD, time.Now()); err != nil {
		return err
	}
	ceiling, err := m.store.HomeSessionCeilingUSD(ctx)
	if err != nil {
		return err
	}
	if math.Abs(ceiling-session.MaxBudgetUSD) > 1e-9 {
		if err := m.bridge.SetMaxBudget(ctx, session.SessionID, ceiling); err != nil {
			return fmt.Errorf("set home session %s ceiling to $%v: %w", session.SessionID, ceiling, err)
		}
		log.Printf("[orchestrator] home session %s ceiling set to $%.6f (was $%.6f; spend $%.4f)", session.SessionID, ceiling, session.MaxBudgetUSD, session.SpendUSD)
	}
	if session.HarnessConfig.Model != options.Model {
		if err := m.bridge.SetModel(ctx, session.SessionID, options.Model); err != nil {
			return fmt.Errorf("pin home session %s to model %s: %w", session.SessionID, options.Model, err)
		}
		log.Printf("[orchestrator] home session %s re-pinned from model %q to %s", session.SessionID, session.HarnessConfig.Model, options.Model)
	}
	if session.HarnessConfig.Effort != options.Effort {
		if err := m.bridge.SetEffort(ctx, session.SessionID, options.Effort); err != nil {
			return fmt.Errorf("pin home session %s to effort %s: %w", session.SessionID, options.Effort, err)
		}
		log.Printf("[orchestrator] home session %s re-pinned from effort %q to %s", session.SessionID, session.HarnessConfig.Effort, options.Effort)
	}
	return nil
}

// Send puts message into the home session as a user turn.
func (m *Manager) Send(ctx context.Context, message string) (sessionID, messageID string, err error) {
	session, err := m.Ensure(ctx)
	if err != nil {
		return "", "", err
	}
	messageID, err = m.bridge.Send(ctx, session.SessionID, message)
	if err != nil {
		return session.SessionID, "", fmt.Errorf("send to home session %s: %w", session.SessionID, err)
	}
	return session.SessionID, messageID, nil
}
