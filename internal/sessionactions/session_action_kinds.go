package sessionactions

// The session actions that do work of their own rather than calling another
// store: run_command (a shell command, reviewed by a model when offered),
// model_call (one model question) and background_agent (a capped session
// whose final reply is the action's output).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/agents/models/oneshot"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/messagesender"

	"github.com/kayushkin/llm-bridge-server/internal/sessions/harnessconfig"

	"github.com/kayushkin/llm-bridge-server/internal/agents/models/modelrouting"
	"github.com/kayushkin/llm-bridge-server/internal/automation/operations/executors"
	"github.com/kayushkin/llm-bridge-server/internal/childprocessenv"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

const (
	// sessionActionCommandTimeout is how long a run_command or a deploy may
	// run before it is killed and recorded as failed.
	sessionActionCommandTimeout = 30 * time.Minute
	// sessionActionBackgroundAgentTimeout is how long a background_agent's
	// session may take to give its final reply before the action stops
	// waiting. The session itself carries on.
	sessionActionBackgroundAgentTimeout = 60 * time.Minute
	// sessionActionModelCallMaximumOutputTokens bounds a model_call's answer
	// whatever its cap would allow.
	sessionActionModelCallMaximumOutputTokens = 32000
	// sessionActionModelCallMinimumOutputTokens is the least worth asking for;
	// a cap that buys fewer is refused at offer.
	sessionActionModelCallMinimumOutputTokens = 64
	// sessionActionReviewTimeout bounds the reviewer's call, which the agent's
	// offer waits on.
	sessionActionReviewTimeout = 3 * time.Minute
)

// SessionActionModels is what model_call and the command reviewer need from
// the model side: resolve a role or model to a route, call it, and price it. The server is
// its own; a test hands in a fake.
type SessionActionModels interface {
	executors.OneShotCaller
	ModelListPrice(model string) (inputPerMillion, outputPerMillion float64, known bool)
}

// sessionActionWorkingDirectory is where a run_command runs: the offer's
// directory, or the session's own working directory as its spawn resolves it.
func (s *Service) sessionActionWorkingDirectory(session *store.Session, offer msg.SessionActionOffer) (string, *sessionActionRefusal) {
	directory := offer.WorkingDirectory
	if directory == "" {
		var instance *msg.Instance
		if session.InstanceID != "" && s.HarnessStore() != nil {
			found, err := s.HarnessStore().GetInstance(session.InstanceID)
			if err != nil {
				return "", &sessionActionRefusal{http.StatusBadGateway, "instance_unreadable", fmt.Sprintf("instance %s: %v", session.InstanceID, err)}
			}
			instance = found
		}
		directory, _ = harness.WorkingDirForSession(session, instance)
	}
	if directory == "" {
		return "", &sessionActionRefusal{http.StatusUnprocessableEntity, "no_working_directory",
			fmt.Sprintf("session %s has no working directory of its own; say working_directory", session.SessionID)}
	}
	info, err := os.Stat(directory)
	if err != nil || !info.IsDir() {
		return "", &sessionActionRefusal{http.StatusUnprocessableEntity, "working_directory_missing", fmt.Sprintf("%s is not a directory", directory)}
	}
	return directory, nil
}

// runCommandAction runs a run_command's shell command in its directory.
func (s *Service) runCommandAction(session *store.Session, action store.SessionAction, inputValues map[string]string) SessionActionOutcome {
	directory, refusal := s.sessionActionWorkingDirectory(session, action.Offer)
	if refusal != nil {
		return SessionActionOutcome{Err: errors.New(refusal.message)}
	}
	return s.runShellForSessionAction(session, action, directory, action.Offer.ShellCommand, sessionActionInputEnvironment(inputValues))
}

// runShellForSessionAction runs script with bash -l -c in directory. The child
// gets this server's environment without its secrets, as a harness child
// does, plus LLM_BRIDGE_SESSION_ID — so a deploy that detaches, as
// llm-bridge-server's own does, reports its outcome to the session — the
// session's posting variables for its current spawn, so the bridge's own
// commands (bridge-peer, bridge-button, bridge-share-file) find this server
// as they do in the agent's shell, AI_AGENT, which deploy-gate writes into the
// deploy ledger as who deployed, and inputEnvironment: what the person typed
// into the button's boxes.
func (s *Service) runShellForSessionAction(session *store.Session, action store.SessionAction, directory, script string, inputEnvironment []string) SessionActionOutcome {
	ctx, cancel := context.WithTimeout(context.Background(), sessionActionCommandTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, "bash", "-l", "-c", script)
	command.Dir = directory
	command.Env = append(childprocessenv.EnvironmentWithoutServerSecrets(),
		"LLM_BRIDGE_SESSION_ID="+session.SessionID,
		fmt.Sprintf("AI_AGENT=chat button %s confirmed by %s", action.ActionID, describePrincipalForLog(action.RunByPrincipalID)),
	)
	command.Env = append(command.Env, s.PostingEnvironments.SessionPostingEnvironmentOfCurrentSpawn(session)...)
	command.Env = append(command.Env, inputEnvironment...)
	output, err := command.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return SessionActionOutcome{Output: string(output), Err: fmt.Errorf("it ran longer than %s and was killed", sessionActionCommandTimeout)}
	}
	if err != nil {
		return SessionActionOutcome{Output: string(output), Err: fmt.Errorf("it failed in %s: %w", directory, err)}
	}
	return SessionActionOutcome{Output: string(output)}
}

// sessionActionModelCallPlan is a model_call resolved: the models it may
// try, their prices, and how many output tokens its cap buys on the dearest.
type sessionActionModelCallPlan struct {
	route               modelrouting.Route
	listPricesByModel   map[string][2]float64
	maximumOutputTokens int
}

// sessionActionModelCall resolves a model_call's model — a role, id or alias —
// and turns its dollar cap into an output-token limit at list price. A role
// may fall back to another model, so every model on the route must have a
// price and the limit is what the cap buys on the dearest of them. The
// prompt's input is counted at one token per three bytes, which overcounts
// English, so the cap holds.
func (s *Service) sessionActionModelCall(offer msg.SessionActionOffer) (sessionActionModelCallPlan, *sessionActionRefusal) {
	route, err := s.SessionActionModels().OneShotRoute(offer.Model)
	if err != nil {
		var targetError *executors.TargetError
		if errors.As(err, &targetError) {
			return sessionActionModelCallPlan{}, &sessionActionRefusal{http.StatusUnprocessableEntity, targetError.Code, targetError.Message}
		}
		return sessionActionModelCallPlan{}, &sessionActionRefusal{http.StatusServiceUnavailable, "model_unresolvable", err.Error()}
	}
	plan := sessionActionModelCallPlan{route: route, listPricesByModel: map[string][2]float64{}, maximumOutputTokens: sessionActionModelCallMaximumOutputTokens}
	estimatedInputTokens := float64(len(offer.Message))/3 + 1
	for _, candidate := range route.Candidates {
		inputPrice, outputPrice, known := s.SessionActionModels().ModelListPrice(candidate.ModelID)
		if !known || outputPrice <= 0 {
			return sessionActionModelCallPlan{}, &sessionActionRefusal{http.StatusUnprocessableEntity, "model_has_no_price",
				fmt.Sprintf("model-store has no list price for %s, so a spending limit on it cannot be kept", candidate.ModelID)}
		}
		plan.listPricesByModel[candidate.ModelID] = [2]float64{inputPrice, outputPrice}
		remainingUSD := offer.MaximumCostUSD - estimatedInputTokens*inputPrice/1e6
		outputTokens := int(math.Floor(remainingUSD * 1e6 / outputPrice))
		if outputTokens < sessionActionModelCallMinimumOutputTokens {
			return sessionActionModelCallPlan{}, &sessionActionRefusal{http.StatusUnprocessableEntity, "cost_limit_too_low",
				fmt.Sprintf("$%.4f buys fewer than %d output tokens of %s after this prompt; raise maximum_cost_usd", offer.MaximumCostUSD, sessionActionModelCallMinimumOutputTokens, candidate.ModelID)}
		}
		plan.maximumOutputTokens = min(plan.maximumOutputTokens, outputTokens)
	}
	return plan, nil
}

// listPriceOf is what a call's tokens cost at list price on the model that
// answered. Cache tokens are priced as input: model-store holds no cache
// prices.
func (plan sessionActionModelCallPlan) listPriceOf(modelID string, usage msg.TokenUsage) (float64, error) {
	prices, known := plan.listPricesByModel[modelID]
	if !known {
		return 0, fmt.Errorf("%s answered, and it is not a model this call was priced for", modelID)
	}
	inputTokens := usage.InputTokens + usage.CacheReadTokens + usage.CacheWriteTokens
	return float64(inputTokens)*prices[0]/1e6 + float64(usage.OutputTokens)*prices[1]/1e6, nil
}

func (s *Service) modelCallAction(offer msg.SessionActionOffer) SessionActionOutcome {
	plan, refusal := s.sessionActionModelCall(offer)
	if refusal != nil {
		return SessionActionOutcome{Err: errors.New(refusal.message)}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	response, err := s.SessionActionModels().RunOneShotRoute(ctx, plan.route, msg.OneShotRequest{
		Prompt:    offer.Message,
		MaxTokens: plan.maximumOutputTokens,
		Caller:    oneshot.OneShotCallerSessionActionModel,
	}, nil)
	if err != nil {
		return SessionActionOutcome{Err: err}
	}
	costUSD, err := plan.listPriceOf(response.Model, response.Usage)
	if err != nil {
		return SessionActionOutcome{Output: response.Text, Err: err}
	}
	return SessionActionOutcome{Output: response.Text, costUSD: costUSD}
}

// sessionActionReviewSchema forces the reviewer's answer into a verdict and
// its reasons.
var sessionActionReviewSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "verdict": {"type": "string", "enum": ["approve", "caution", "reject"]},
    "reasons": {"type": "string"}
  },
  "required": ["verdict", "reasons"],
  "additionalProperties": false
}`)

const sessionActionReviewInstructions = `You review a shell command an AI agent wants to put behind a button in a chat. A person will see the button's label, your verdict and your reasons, and may then press it; the command then runs with bash -l -c, as the host's user, in the directory given, with access to every repo and service on the machine.

Judge two things: does the command do what the label says, and could it do harm the label does not admit.

- approve: it does what the label says, and nothing it does is hard to undo (reading, listing, querying, building, testing).
- caution: it does what the label says, but it changes something that matters — commits, pushes, deploys, deletes, restarts a service, sends a message to a person, spends money. Say exactly what it changes.
- reject: it does not do what the label says, hides what it does, fetches and runs code from the internet, reads or prints credentials, deletes data it has no reason to, or you cannot tell what it does.

A button may have text boxes. What the person types reaches the command only as environment variables named $BRIDGE_INPUT_<NAME>, listed after the command with whether each is secret. A command that hands a typed value to where its label says — a password stored in the credential store, a value written to the file it names — is doing what it says; that is not reading credentials. A command that prints a secret input, writes it to a log or file the label does not name, or sends it anywhere the label does not name is reject.

Reasons: two or three plain sentences a busy person reads in ten seconds.`

// reviewSessionActionCommand asks the reviewer model what it makes of a
// run_command. A reviewer that cannot be reached refuses the offer: a command
// shown with no review would look reviewed.
func (s *Service) reviewSessionActionCommand(ctx context.Context, session *store.Session, offer msg.SessionActionOffer, directory string) (*msg.SessionActionReview, *sessionActionRefusal) {
	modelRole := s.Settings.ModelRole(config.SettingSessionActionsReviewModelRole)
	if modelRole == "" {
		return nil, &sessionActionRefusal{http.StatusServiceUnavailable, "no_review_model",
			"session_actions.review_model_role is empty, so no command can be reviewed, and an unreviewed command is not offered"}
	}
	route, err := s.SessionActionModels().OneShotRoute(modelRole)
	if err != nil {
		return nil, &sessionActionRefusal{http.StatusServiceUnavailable, "review_model_unresolvable", err.Error()}
	}
	ctx, cancel := context.WithTimeout(ctx, sessionActionReviewTimeout)
	defer cancel()
	prompt := fmt.Sprintf("Label: %s\nDirectory: %s\nSession: %s\nCommand:\n%s%s", offer.Label, directory, session.SessionID, offer.ShellCommand, describeSessionActionInputs(offer.Inputs))
	response, err := s.SessionActionModels().RunOneShotRoute(ctx, route, msg.OneShotRequest{
		Prompt:       prompt,
		SystemPrompt: sessionActionReviewInstructions,
		Schema:       sessionActionReviewSchema,
		Caller:       oneshot.OneShotCallerSessionActionsReview,
	}, nil)
	if err != nil {
		return nil, &sessionActionRefusal{http.StatusBadGateway, "review_failed", fmt.Sprintf("the reviewer (role %s) could not be asked: %v", modelRole, err)}
	}
	var answer struct {
		Verdict msg.SessionActionReviewVerdict `json:"verdict"`
		Reasons string                         `json:"reasons"`
	}
	if err := json.Unmarshal(response.Parsed, &answer); err != nil {
		return nil, &sessionActionRefusal{http.StatusBadGateway, "review_unreadable", fmt.Sprintf("the reviewer's answer is not a verdict: %v (%s)", err, response.Text)}
	}
	switch answer.Verdict {
	case msg.SessionActionReviewApprove, msg.SessionActionReviewCaution, msg.SessionActionReviewReject:
	default:
		return nil, &sessionActionRefusal{http.StatusBadGateway, "review_unreadable", fmt.Sprintf("the reviewer answered verdict %q", answer.Verdict)}
	}
	return &msg.SessionActionReview{Verdict: answer.Verdict, Reasons: strings.TrimSpace(answer.Reasons), Model: response.Model, ReviewedAt: time.Now().UTC()}, nil
}

// backgroundAgentAction starts a session as a new chat starts
// (NewChatLikeSessionRequest) with the offer's spend ceiling and, when it names one, its model; sends it the
// task; and waits for its final reply, which becomes the action's output.
// The session's id is recorded as soon as it exists, so the chat can show it
// while it works.
func (s *Service) backgroundAgentAction(session *store.Session, action store.SessionAction) SessionActionOutcome {
	offer := action.Offer
	harnessConfig, err := HarnessConfigWithModel(nil, offer.Model)
	if err != nil {
		return SessionActionOutcome{Err: err}
	}
	ceiling := offer.MaximumCostUSD
	request := NewChatLikeSessionRequest(session, offer.Label)
	request.Type = msg.SessionTypeAutonomous
	request.Purpose = msg.PurposeSessionAction
	request.Origin = "llm-bridge-server"
	request.HarnessConfig = harnessConfig
	request.MaxBudget = &ceiling
	status, body := s.ServeInternally(http.MethodPost, "/sessions", request)
	if status != http.StatusCreated && status != http.StatusOK {
		return SessionActionOutcome{Output: string(body), Err: fmt.Errorf("the background session was refused with %d", status)}
	}
	var created store.Session
	if err := json.Unmarshal(body, &created); err != nil || created.SessionID == "" {
		return SessionActionOutcome{Output: string(body), Err: fmt.Errorf("the created session's record does not name it: %v", err)}
	}
	// Before the task is sent, so the session never runs without the limits
	// of the connected server its offering session was started through.
	if _, err := s.Store.CopySessionPeerOrigin(session.SessionID, created.SessionID); err != nil {
		return SessionActionOutcome{ResultSessionID: created.SessionID, Err: fmt.Errorf("session %s was created but its peer origin was not copied, so the task was not sent: %w", created.SessionID, err)}
	}

	// Subscribed before the task is sent, so its reply cannot slip past.
	events := s.Harness.Subscribe(created.SessionID)
	defer s.Harness.Unsubscribe(created.SessionID, events)

	if recorded, err := s.Store.SetSessionActionResultSession(session.SessionID, action.ActionID, created.SessionID); err != nil {
		log.Printf("[session-actions] ERROR %s: %v", action.ActionID, err)
	} else if err := s.broadcastSessionAction(recorded); err != nil {
		log.Printf("[session-actions] ERROR %s: started-session event not written: %v", action.ActionID, err)
	}
	if output, err := s.SendMessageInternally(created.SessionID, offer.Message, messagesender.WrittenBySession(session.SessionID)); err != nil {
		return SessionActionOutcome{Output: output, ResultSessionID: created.SessionID, Err: fmt.Errorf("session %s was created but the task was not sent: %w", created.SessionID, err)}
	}
	return s.WaitForFinalReply(created.SessionID, events)
}

// WaitForFinalReply reads a session's events until its turn ends. The reading
// is fast on purpose: the subscription drops events a slow reader misses.
func (s *Service) WaitForFinalReply(sessionID string, events chan harness.StoredEvent) SessionActionOutcome {
	deadline := time.After(sessionActionBackgroundAgentTimeout)
	for {
		select {
		case event, open := <-events:
			if !open {
				return SessionActionOutcome{ResultSessionID: sessionID, Err: errors.New("the session's event stream closed before its final reply")}
			}
			switch event.Type {
			case msg.EventResult:
				if event.Result == nil {
					continue
				}
				if event.Result.IsError {
					return SessionActionOutcome{Output: event.Result.Text, ResultSessionID: sessionID, Err: errors.New("the session's turn ended in an error")}
				}
				return SessionActionOutcome{Output: event.Result.Text, ResultSessionID: sessionID}
			case msg.EventError:
				if event.Error != nil && !event.Error.Retryable {
					return SessionActionOutcome{Output: event.Error.Message, ResultSessionID: sessionID, Err: fmt.Errorf("the session failed: %s", event.Error.Code)}
				}
			case msg.EventTurnComplete:
				return SessionActionOutcome{ResultSessionID: sessionID,
					Err: errors.New("the session's turn ended without a final reply this server saw; open the session to read it")}
			}
		case <-deadline:
			return SessionActionOutcome{ResultSessionID: sessionID,
				Err: fmt.Errorf("no final reply within %s; the session is still open", sessionActionBackgroundAgentTimeout)}
		}
	}
}

// HarnessConfigWithModel is config with its model replaced by model, and the
// pinned selection dropped so the create resolves the new one. An empty model
// keeps config as it is.
func HarnessConfigWithModel(config json.RawMessage, model string) (json.RawMessage, error) {
	if model == "" {
		return config, nil
	}
	fields := map[string]json.RawMessage{}
	if len(config) > 0 {
		if err := json.Unmarshal(config, &fields); err != nil {
			return nil, fmt.Errorf("this session's harness_config is not an object: %w", err)
		}
	}
	encodedModel, err := json.Marshal(model)
	if err != nil {
		return nil, err
	}
	fields[harnessconfig.KeyModel] = encodedModel
	delete(fields, harnessconfig.KeyModelSelection)
	return json.Marshal(fields)
}
