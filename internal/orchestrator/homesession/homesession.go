// Package homesession keeps the orchestrator's home session: the one
// long-lived session the orchestrator lives in. The orchestrator creates it
// once, records its id and reuses it until the session disappears or its
// directory, instance or harness changes.
//
// The session runs in a directory the orchestrator owns, outside
// every repo. Codex reads AGENTS.md and gets its turn hook from the bridge.
// Claude Code reads CLAUDE.md and .claude/settings.json.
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
	bridgestore "github.com/kayushkin/llm-bridge-server/internal/store"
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
	Persona    persona.Addresses
	InstanceID string
	Harness    msg.Harness
	Model      string // the model id it is pinned to
	Effort     string // the reasoning effort it is pinned to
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

// TurnHook asks for this session's changes. A resumed old chat must never
// advance the new home session's cursor.
func TurnHook(bridgeURL, format string) PromptHook {
	changesURL := bridgeURL + ChangesPath + "?format=" + format
	command := fmt.Sprintf(`curl -sS --max-time 55 --fail-with-body -H "X-Orchestrator-Session: $LLM_BRIDGE_SESSION_ID" -X POST -H "Authorization: Bearer $LLM_BRIDGE_PRINCIPAL_TOKEN" '%s' || echo 'WARNING: POST %s failed (above); this turn does not carry the changes since the last one.'`, changesURL, ChangesPath)
	return PromptHook{Hooks: []commandHook{{Type: "command", Command: command, Timeout: 60}}}
}

type claudeCodeSettings struct {
	Hooks claudeCodeHooks `json:"hooks"`
}

type claudeCodeHooks struct {
	UserPromptSubmit []PromptHook `json:"UserPromptSubmit"`
}

type PromptHook struct {
	Hooks []commandHook `json:"hooks"`
}

type commandHook struct {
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
	if options.Harness != msg.HarnessClaudeCode {
		if err := os.MkdirAll(options.Directory(), 0o755); err != nil {
			return fmt.Errorf("make the home session directory: %w", err)
		}
		return copyPersona(options)
	}
	if err := os.MkdirAll(filepath.Join(options.Directory(), ".claude"), 0o755); err != nil {
		return fmt.Errorf("make the home session directory: %w", err)
	}
	hook := TurnHook(options.Persona.BridgeURL, "text")
	settings, err := json.MarshalIndent(claudeCodeSettings{Hooks: claudeCodeHooks{UserPromptSubmit: []PromptHook{hook}}}, "", "  ")
	if err != nil {
		return err
	}
	if err := writeIfDifferent(filepath.Join(options.Directory(), ".claude", "settings.json"), settings); err != nil {
		return fmt.Errorf("write the home session's hook: %w", err)
	}
	return copyPersona(options)
}

// CopyPersona renders the persona to the harness's file in the home session's
// directory when the copy differs. A persona that cannot be rendered is an
// error: the session must not quietly run as someone else.
func (m *Manager) CopyPersona(ctx context.Context) error {
	options, err := m.options(ctx)
	if err != nil {
		return err
	}
	return copyPersona(options)
}

var personaFile = map[msg.Harness]string{
	msg.HarnessClaudeCode: "CLAUDE.md",
	msg.HarnessCodex:      "AGENTS.md",
}

func copyPersona(options Options) error {
	name, ok := personaFile[options.Harness]
	if !ok {
		return fmt.Errorf("no home session persona or turn hook for %q", options.Harness)
	}
	rendered, err := persona.Render(options.Persona)
	if err != nil {
		return err
	}
	if err := writeIfDifferent(filepath.Join(options.Directory(), name), rendered); err != nil {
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
		if err == nil && session.WorkingDir == options.Directory() && session.InstanceID == options.InstanceID && session.Harness == string(options.Harness) {
			return session, m.reconcile(ctx, session, options)
		}
		if err == nil {
			// Directory and harness are fixed at creation. Save the final
			// spend before ReplaceHomeSession carries it into the week.
			if err := m.store.RecordHomeSessionSpend(ctx, session.SessionID, session.SpendUSD, time.Now()); err != nil {
				return bridgeclient.Session{}, err
			}
			// The old chat has the new one's name, so it leaves the list of
			// active chats. This comes before the new chat is made: a failure
			// leaves the old one on record, and the next call tries both again.
			if err := m.bridge.SetFolder(ctx, session.SessionID, bridgestore.ArchiveFolder); err != nil {
				return bridgeclient.Session{}, fmt.Errorf("archive the replaced home session %s: %w", session.SessionID, err)
			}
			log.Printf("[orchestrator] archived %s on %s in %s, which stays readable, moving to %s in %s", record.SessionID, session.InstanceID, session.WorkingDir, options.InstanceID, options.Directory())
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
		Harness:       options.Harness,
		InstanceID:    options.InstanceID,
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
