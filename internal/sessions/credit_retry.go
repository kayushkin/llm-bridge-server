package sessions

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/harnesscatalog"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/harnessconfig"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// Claude Code can report a generic execution error with the provider's
// reason in the result envelope. A 429 alone can mean a short rate limit.
func refusedForCredits(event *msg.Event) bool {
	if event == nil || event.Harness != msg.HarnessClaudeCode {
		return false
	}
	failedResult := event.Type == msg.EventResult && event.Result != nil && event.Result.IsError
	if event.Type != msg.EventError && !failedResult {
		return false
	}
	if event.Error != nil {
		if event.Error.Code == "credits_required" || event.Error.Message == "Usage credits are required for this model." ||
			strings.HasPrefix(event.Error.Message, "Your credit balance is too low to access the Anthropic API") {
			return true
		}
	}
	var refusal struct {
		Code string `json:"api_error_code"`
	}
	return json.Unmarshal(event.Raw, &refusal) == nil && refusal.Code == "credits_required"
}

// Only replay a single untouched prompt. Claude Code reports the same
// message again through telemetry, sometimes after its error frame.
func creditBlockedPrompt(events []store.EventWithID) (msg.SendMessageRequest, error) {
	var prompt msg.SendMessageRequest
	refused := false
	for _, entry := range events {
		var event msg.Event
		if err := json.Unmarshal(entry.Data, &event); err != nil {
			return prompt, err
		}
		switch event.Type {
		case msg.EventUserMessage:
			if event.Result == nil || event.Result.Text == "" || len(event.Result.Blocks) > 0 {
				return prompt, fmt.Errorf("cannot replay a non-text message")
			}
			if string(event.Extensions["source"]) == `"otel"` && prompt.Message == event.Result.Text {
				continue
			}
			if prompt.Message != "" || event.HarnessSessionID != "" {
				return prompt, fmt.Errorf("the chat already has a turn")
			}
			prompt.Message = event.Result.Text
			prompt.ClientRequestID = event.ClientRequestID
		case msg.EventError, msg.EventResult:
			if prompt.Message == "" || !refusedForCredits(&event) {
				return prompt, fmt.Errorf("the chat has another result")
			}
			refused = true
		case msg.EventBlock:
			var envelope struct {
				Message struct {
					Model string `json:"model"`
				} `json:"message"`
			}
			if err := json.Unmarshal(event.Raw, &envelope); err != nil || envelope.Message.Model != "<synthetic>" {
				return prompt, fmt.Errorf("the model already answered")
			}
		case msg.EventSessionInfo, msg.EventSystem, msg.EventSessionState, msg.EventSessionStatus, msg.EventAgentState, msg.EventUsageTotal, msg.EventTurnComplete, msg.EventAPISpendTotal, msg.EventSessionCost, msg.EventSessionFile:
			// These frames carry metadata. None is a model response.
		case msg.EventToolCall, msg.EventToolResult, msg.EventApproval, msg.EventThinking, msg.EventStream, msg.EventPlan, msg.EventAPICall, msg.EventHook, msg.EventSessionAction:
			return prompt, fmt.Errorf("work already started (%s)", event.Type)
		}
	}
	if !refused || prompt.Message == "" {
		return prompt, fmt.Errorf("missing first message or credit refusal")
	}
	return prompt, nil
}

func (s *Service) retryFirstTurnOnCodex(id string) error {
	defer s.lockDelivery(id)()
	session, err := s.Store.GetSession(id)
	if err != nil {
		return err
	}
	if session.Harness != msg.HarnessClaudeCode || session.State != string(msg.SessionError) {
		return nil // A new turn or another refusal already moved it.
	}
	if session.Type != msg.SessionTypeInteractive || session.Purpose != msg.PurposeChat || session.Mode != msg.SessionModeEvents ||
		session.ControlledBy == msg.ControlledByHarness || session.ForkedFromSessionID != "" || session.RefreshedFromSessionID != "" ||
		session.AgentID != "" || session.BundleID != "" || session.SpendUSD != 0 {
		return fmt.Errorf("only a new chat without an agent, bundle or prior work can switch harnesses")
	}
	ctx := context.Background()
	turns, err := s.Harness.SessionEvents().CountUserTurns(id)
	if err != nil {
		return err
	}
	if turns > 2 {
		return fmt.Errorf("the chat already has %d turns", turns)
	}
	events, err := s.Harness.SessionEvents().ListEventsSinceID(id, 0)
	if err != nil {
		return err
	}
	prompt, err := creditBlockedPrompt(events)
	if err != nil {
		return err
	}
	placement, instance, err := s.codexRetryPlacement(ctx, session)
	if err != nil {
		return err
	}
	next, err := s.codexRetrySession(ctx, session, instance)
	if err != nil {
		return err
	}
	if err := s.Harness.KillAndWaitForCleanup(id, harnessCleanupTimeout); err != nil {
		return err
	}
	if err := s.Store.SwitchCreditBlockedSession(session, next, placement); err != nil {
		return err
	}
	log.Printf("[credit retry] %s: %s", id, placement.Reason)
	if _, err := s.Harness.StoreEventWithoutMovingState(&msg.Event{
		BridgeSessionID: id, Type: msg.EventSystem, Timestamp: time.Now(),
		System: &msg.SystemEvent{Subtype: "credit_retry", Message: placement.Reason},
	}); err != nil {
		return fmt.Errorf("record credit retry: %w", err)
	}
	if err := s.startCreditRetry(ctx, next, instance, prompt); err != nil {
		if _, statusErr := s.Harness.ForceSessionStateWithDetail(id, msg.SessionError, msg.ReasonSpawnFailed, err.Error()); statusErr != nil {
			return fmt.Errorf("retry failed (%w), could not record it: %w", err, statusErr)
		}
		return err
	}
	return nil
}

// The original send already recorded the prompt. As on a restart, send it
// directly to the fresh process so the chat shows the person's words once.
func (s *Service) startCreditRetry(ctx context.Context, session *store.Session, instance *msg.Instance, prompt msg.SendMessageRequest) error {
	if _, held, err := s.HoldMessageIfRestartDraining(session.SessionID, prompt, session.PrincipalID, "credit_retry"); err != nil || held {
		return err
	}
	process, started, err := s.startOrReuseProcess(ctx, session, instance)
	if err != nil {
		return fmt.Errorf("start Codex after credit refusal: %w", err)
	}
	if !started {
		return fmt.Errorf("another process started before the credit retry")
	}
	return process.Send(prompt.Message, nil)
}

func (s *Service) codexRetryPlacement(ctx context.Context, session *store.Session) (msg.SessionPlacement, *msg.Instance, error) {
	placement, found, err := s.Store.SessionPlacementOf(session.SessionID)
	if err != nil {
		return placement, nil, err
	}
	if !found || placement.InstanceID != session.InstanceID || placement.AwaitingFirstMessage {
		return placement, nil, fmt.Errorf("no settled placement for %s", session.SessionID)
	}
	subject, err := s.grantSubjectOfSession(session)
	if err != nil {
		return placement, nil, err
	}
	options, err := s.placementOptions(ctx, msg.HarnessCodex, placement.Needs, subject)
	if err != nil {
		return placement, nil, err
	}
	for _, option := range options {
		if option.instance.MachineID != placement.MachineID {
			continue
		}
		if why := option.whyNot(placement.Needs); why != "" {
			return placement, nil, fmt.Errorf("cannot retry on Codex: %s", why)
		}
		placement.DecidedAt = time.Now().UTC()
		placement.DecidedBy = msg.PlacementDecidedByServer
		placement.InstanceID = option.instance.ID
		placement.Candidates = []msg.PlacementCandidate{option.candidate("")}
		placement.Reason = "Claude Code required usage credits. Retrying the first message on Codex on the same machine."
		return placement, &option.instance, nil
	}
	return placement, nil, fmt.Errorf("no enabled Codex instance on machine %s", placement.MachineID)
}

func (s *Service) codexRetrySession(ctx context.Context, session *store.Session, instance *msg.Instance) (*store.Session, error) {
	cfg, err := harnessconfig.Parse(session)
	if err != nil {
		return nil, err
	}
	// Keep permission mode and the spend ceiling. Recompute harness-specific
	// defaults and tool-store rules. Never drop custom tool restrictions.
	if _, ok := cfg[harnessconfig.KeyDisabledTools]; ok && settingLayersPinnedOn(cfg)[msg.EffectiveSettingDisabledTools] != msg.EffectiveLayerToolStore {
		return nil, fmt.Errorf("cannot translate custom tool restrictions to Codex")
	}
	for _, key := range []string{harnessconfig.KeyModel, harnessconfig.KeyModelSelection, harnessconfig.KeySettingLayers, harnessconfig.KeyEffort, harnessconfig.KeyDisabledTools, harnessconfig.KeyDisabledToolsByLayer} {
		delete(cfg, key)
	}
	for key := range cfg {
		if key != "permission_mode" {
			return nil, fmt.Errorf("cannot translate harness setting %q to Codex", key)
		}
	}
	previous, err := s.HarnessStore().GetInstanceWithMachine(session.InstanceID)
	if err != nil {
		return nil, err
	}
	if previous.MachineID != instance.MachineID {
		return nil, fmt.Errorf("retry would change machines")
	}
	next := *session
	next.WorkingDir, _ = harness.WorkingDirForSession(session, previous)
	next.Harness, next.InstanceID, next.HarnessSessionID, next.Info = instance.HarnessType, instance.ID, "", nil
	if err := harnessconfig.Replace(&next, cfg); err != nil {
		return nil, err
	}
	if err := s.snapshotSessionDefaultsIntoSession(ctx, &next, true); err != nil {
		return nil, err
	}
	pinned, err := harnessconfig.Parse(&next)
	if err != nil {
		return nil, err
	}
	var selected msg.ModelSelection
	if err := json.Unmarshal(pinned[harnessconfig.KeyModelSelection], &selected); err != nil {
		return nil, err
	}
	model, err := s.ModelStore().ResolveModel(string(selected.Model))
	if err != nil {
		return nil, err
	}
	if !model.Enabled || !slices.Contains(harnesscatalog.HarnessSupportedProviders[next.Harness], model.Provider) {
		return nil, fmt.Errorf("model %s is disabled or incompatible with Codex", model.ID)
	}
	return &next, nil
}
