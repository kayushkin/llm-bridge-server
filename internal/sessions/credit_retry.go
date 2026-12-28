package sessions

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge-server/internal/usagerefusals"
	"github.com/kayushkin/llm-bridge/msg"
)

// checkOnlyACreditRefusalFollowsTheFirstMessage refuses a chat in which
// anything but the refusal came after its one message. Claude Code reports
// the same message again through telemetry, sometimes after its error frame.
func checkOnlyACreditRefusalFollowsTheFirstMessage(events []store.EventWithID) error {
	message := ""
	refused := false
	for _, entry := range events {
		var event msg.Event
		if err := json.Unmarshal(entry.Data, &event); err != nil {
			return err
		}
		switch event.Type {
		case msg.EventUserMessage:
			if event.Result == nil || event.Result.Text == "" || len(event.Result.Blocks) > 0 {
				return fmt.Errorf("the message is not plain text")
			}
			if string(event.Extensions["source"]) == `"otel"` && message == event.Result.Text {
				continue
			}
			if message != "" || event.HarnessSessionID != "" {
				return fmt.Errorf("the chat already has a turn")
			}
			message = event.Result.Text
		case msg.EventError, msg.EventResult:
			if message == "" || !usagerefusals.ForCredits(&event) {
				return fmt.Errorf("the chat has another result")
			}
			refused = true
		case msg.EventBlock:
			var envelope struct {
				Message struct {
					Model string `json:"model"`
				} `json:"message"`
			}
			if err := json.Unmarshal(event.Raw, &envelope); err != nil || envelope.Message.Model != "<synthetic>" {
				return fmt.Errorf("the model already answered")
			}
		case msg.EventSessionInfo, msg.EventSystem, msg.EventSessionState, msg.EventSessionStatus, msg.EventAgentState, msg.EventUsageTotal, msg.EventTurnComplete, msg.EventAPISpendTotal, msg.EventSessionCost, msg.EventSessionFile:
			// These frames carry metadata. None is a model response.
		case msg.EventToolCall, msg.EventToolResult, msg.EventApproval, msg.EventThinking, msg.EventStream, msg.EventPlan, msg.EventAPICall, msg.EventHook, msg.EventSessionAction:
			return fmt.Errorf("work already started (%s)", event.Type)
		}
	}
	if !refused || message == "" {
		return fmt.Errorf("missing first message or credit refusal")
	}
	return nil
}

// carryOnWithCodexAfterCreditRefusal hands a new chat whose first message the
// provider would not answer without usage credits to Codex on the same
// machine, and sends the message there. It is the one handoff the server
// makes by itself: nothing has been said or done yet, so nothing is lost.
func (s *Service) carryOnWithCodexAfterCreditRefusal(id string) error {
	defer s.lockDelivery(id)()
	session, err := s.Store.GetSession(id)
	if err != nil {
		return err
	}
	if session.Harness != msg.HarnessClaudeCode || session.State != string(msg.SessionError) {
		return nil // A new turn or another refusal already moved it.
	}
	if session.Type != msg.SessionTypeInteractive || session.Purpose != msg.PurposeChat || session.Mode != msg.SessionModeEvents ||
		session.ForkedFromSessionID != "" || session.RefreshedFromSessionID != "" ||
		session.AgentID != "" || session.BundleID != "" || session.SpendUSD != 0 {
		return fmt.Errorf("only a new chat without an agent, bundle or prior work can switch harnesses")
	}
	if err := checkSessionCanBeHandedOff(session); err != nil {
		return err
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
	if err := checkOnlyACreditRefusalFollowsTheFirstMessage(events); err != nil {
		return err
	}
	from, err := s.runsOn(session)
	if err != nil {
		return err
	}
	codexInstanceID, err := s.enabledInstanceOn(from.MachineID, msg.HarnessCodex)
	if err != nil {
		return err
	}
	plan, err := s.planHandoff(ctx, session, from, codexInstanceID, "")
	if err != nil {
		return err
	}
	unanswered, err := s.lastMessageRefusedFor(id, msg.StatusRateLimit{Status: msg.RateLimitRejected, LimitType: msg.RateLimitTypeCreditsRequired})
	if err != nil {
		return err
	}
	if _, err := s.handOff(session, plan, msg.SessionHandoffCreditsRequired, handoffRequester{}, unanswered); err != nil {
		return err
	}
	if sent := s.sendAgainAfterHandoff(ctx, session, *unanswered, plan.from, plan.to); !sent.Sent() {
		err := fmt.Errorf("send the message again (%d): %s", sent.Status, strings.TrimSpace(string(sent.Body)))
		if _, statusErr := s.Harness.ForceSessionStateWithDetail(id, msg.SessionError, msg.ReasonSpawnFailed, err.Error()); statusErr != nil {
			return fmt.Errorf("%w; recording that failed too: %w", err, statusErr)
		}
		return err
	}
	return nil
}

// enabledInstanceOn is the first enabled instance of the harness on the
// machine, by name.
func (s *Service) enabledInstanceOn(machineID string, sessionHarness msg.Harness) (string, error) {
	instances, err := s.HarnessStore().ListInstancesByHarness(sessionHarness)
	if err != nil {
		return "", fmt.Errorf("list the instances of %s: %w", sessionHarness, err)
	}
	for _, instance := range instances {
		if instance.MachineID == machineID {
			return instance.ID, nil
		}
	}
	return "", fmt.Errorf("no enabled %s instance on machine %s", harnessLabel(sessionHarness), machineID)
}
