package chatlinks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/agents/models"
	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

var errChatProviderFull = errors.New("provider refused this turn for usage")

type accountAgentConfig struct {
	Model               string `json:"model"`
	Effort              string `json:"effort"`
	PermissionMode      string `json:"permission_mode"`
	AccountInstructions string `json:"account_instructions"`
}

// A fresh worker gives the request a separate ceiling and prevents the
// account holder from sending arbitrary messages to a privileged process.
func (s *Service) accountAgentRequest(turn accountTurn, inst *msg.Instance, req msg.OneShotRequest, ceiling float64) (msg.CreateSessionRequest, error) {
	tools := turn.profile.Tools
	operator, err := s.Store.GetSession(turn.profile.OperatorSessionID)
	if err != nil {
		return msg.CreateSessionRequest{}, err
	}
	if operator.PrincipalID != tools.PrincipalID {
		return msg.CreateSessionRequest{}, errors.New("tool owner changed")
	}
	config, err := json.Marshal(accountAgentConfig{Model: req.Model, Effort: req.Effort, PermissionMode: msg.PermissionModeBypass, AccountInstructions: req.SystemPrompt})
	if err != nil {
		return msg.CreateSessionRequest{}, err
	}
	return msg.CreateSessionRequest{PrincipalID: tools.PrincipalID, ManagerSessionID: tools.SessionID, DisplayName: turn.name + " · Discord", Type: msg.SessionTypeAutonomous,
		Purpose: store.AccountAgentPurpose, Origin: store.AccountChatPurpose, WorkingDir: operator.WorkingDir, InstanceID: inst.ID, Harness: inst.HarnessType,
		HarnessConfig: config, MaxBudget: &ceiling}, nil
}

func (s *Service) callAccountAgent(ctx context.Context, turn accountTurn, inst *msg.Instance, model *models.Model, req msg.OneShotRequest) (msg.OneShotResponse, error) {
	scale := turn.profile.WeeklyListPriceUSD[model.Provider]
	if scale <= 0 || model.InputCost <= 0 || model.OutputCost <= 0 {
		return msg.OneShotResponse{}, errors.New("account tool call has no price or weekly estimate")
	}
	key, remaining, err := s.Store.ReserveAgentReply(turn.principal, turn.delivery, model.ID)
	if err != nil {
		return msg.OneShotResponse{}, err
	}
	meter := agentMeter{model: model, ceiling: remaining * scale / 100}
	response, runErr := s.runAccountAgent(ctx, turn, inst, req, &meter)
	switch {
	case meter.spent > 0:
		if err = s.Store.SettleAccountChat(key, 100*meter.spent/scale); err != nil {
			return msg.OneShotResponse{}, err
		}
	case !meter.dispatched || errors.Is(runErr, errChatProviderFull):
		if err = s.Store.ReleaseUnspentChatAttempt(key); err != nil {
			return msg.OneShotResponse{}, err
		}
	case runErr == nil:
		return msg.OneShotResponse{}, errors.New("agent reported no usage")
	}
	return response, runErr
}

func (s *Service) runAccountAgent(ctx context.Context, turn accountTurn, inst *msg.Instance, req msg.OneShotRequest, meter *agentMeter) (reply msg.OneShotResponse, err error) {
	create, err := s.accountAgentRequest(turn, inst, req, meter.ceiling)
	if err != nil {
		return reply, err
	}
	child, answer := s.Sessions.CreateSessionFromThisServer(ctx, create)
	if child == nil {
		return reply, fmt.Errorf("create account agent: %s", answer.Body)
	}
	id := child.SessionID
	log.Printf("[account-chat] %s: %s running %s", turn.delivery, id, req.Model)
	events := s.Harness.Subscribe(id)
	defer s.Harness.Unsubscribe(id, events)
	defer func() {
		if stopErr := s.Harness.KillAndWaitForCleanup(id, 10*time.Second); stopErr != nil {
			err = fmt.Errorf("close account agent %s: %w", id, stopErr)
		}
	}()
	answer = s.Sessions.SendAccountAgentMessage(ctx, id, msg.SendMessageRequest{Message: req.Prompt, ClientRequestID: "account-agent-" + turn.delivery}, turn.principal)
	if answer.Status != http.StatusOK {
		return reply, fmt.Errorf("account agent send: %d %s", answer.Status, answer.Body)
	}
	meter.dispatched = true
	return meter.wait(ctx, events)
}

type agentMeter struct {
	model                *models.Model
	ceiling, spent       float64
	dispatched, usedTool bool
}

func (m *agentMeter) tokenCost(input, output int) float64 {
	return (float64(input)*m.model.InputCost + float64(output)*m.model.OutputCost) / 1e6
}

func (m *agentMeter) observe(e msg.Event) error {
	if e.ToolCall != nil || e.ToolResult != nil {
		m.usedTool = true
	}
	if call := e.APICall; call != nil {
		cost := call.CostUSD
		if cost <= 0 {
			cost = m.tokenCost(call.InputTokens+call.CacheReadTokens+call.CacheCreationTokens, call.OutputTokens)
		}
		m.spent += cost
	}
	if result := e.Result; e.Type == msg.EventResult && result != nil {
		cost := 0.0
		if result.Cost != nil {
			cost = result.Cost.TotalUSD
		}
		if cost <= 0 {
			u := result.Usage
			cost = m.tokenCost(u.InputTokens+u.CacheReadTokens+u.CacheWriteTokens, u.OutputTokens)
		}
		m.spent = max(m.spent, cost)
	}
	if m.spent >= m.ceiling || e.Error != nil && e.Error.Code == msg.ErrCodeBudgetExceeded {
		return store.ErrChatLimit
	}
	if providerRefusedForUsage(e) {
		if !m.usedTool {
			return errChatProviderFull
		}
		return errors.New("provider limit after tool use, refusing to repeat actions")
	}
	return nil
}

// Codex can put usageLimitExceeded in a nested RPC error without
// an HTTP status. Only inspect provider errors, never a tool or chat body.
func providerRefusedForUsage(e msg.Event) bool {
	if e.System != nil && e.System.RateLimitStatus == msg.RateLimitRejected {
		return true
	}
	if e.Error == nil {
		return false
	}
	if e.Error.StatusCode == http.StatusTooManyRequests {
		return true
	}
	var detail struct {
		Error struct {
			Info    string `json:"codexErrorInfo"`
			Message string `json:"message"`
		} `json:"error"`
	}
	message := e.Error.Message
	if len(e.Raw) > 0 && json.Unmarshal(e.Raw, &detail) == nil {
		if detail.Error.Info == "usageLimitExceeded" {
			return true
		}
		message += " " + detail.Error.Message
	}
	description := strings.ToLower(message)
	return strings.Contains(description, "hit your usage limit") || strings.Contains(description, "usage limit exceeded") || strings.Contains(description, "rate limit exceeded")
}

func (m *agentMeter) wait(ctx context.Context, events <-chan harness.StoredEvent) (msg.OneShotResponse, error) {
	for {
		select {
		case <-ctx.Done():
			return msg.OneShotResponse{}, ctx.Err()
		case event, ok := <-events:
			if !ok {
				return msg.OneShotResponse{}, errors.New("agent event stream closed")
			}
			if err := m.observe(event.Event); err != nil {
				return msg.OneShotResponse{}, err
			}
			if event.Error != nil {
				return msg.OneShotResponse{}, fmt.Errorf("account agent error: %s", event.Error.Code)
			}
			if event.Type != msg.EventResult || event.HarnessParentID != "" {
				continue
			}
			result := event.Result
			if result == nil || result.IsError || strings.TrimSpace(result.Text) == "" {
				return msg.OneShotResponse{}, errors.New("agent did not return a final reply")
			}
			return msg.OneShotResponse{Text: result.Text, Usage: result.Usage, DurationMs: result.DurationMS, Model: result.Model}, nil
		}
	}
}
