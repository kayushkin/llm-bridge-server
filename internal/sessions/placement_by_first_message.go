package sessions

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/agents/models/oneshot"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// Placement by first message. A session created with place_by_first_message
// holds the place a session with no needs gets until its first message
// arrives. Before its harness first starts, one routed model call reads that
// message and names its needs, and the session moves to the machine they
// choose (decideFirstMessagePlacement). The person's message is sent whatever
// happens here: a decision that cannot be made leaves the session where it
// was created, and its placement record says why.

// firstMessagePlacementTimeout bounds the model call. A send waits for it
// inside its HTTP request, beside the memory wait, under the web proxy's
// 60 s limit.
const firstMessagePlacementTimeout = 12 * time.Second

// firstMessagePlacementMaximumCharacters is how much of the message the model
// reads. The start of a message says what the work is; a long paste after it
// costs tokens and seconds and changes little.
const firstMessagePlacementMaximumCharacters = 8000

const firstMessagePlacementMaxTokens = 400

// firstMessageNeeds is the model's answer.
type firstMessageNeeds struct {
	Needs  []msg.PlacementNeed `json:"needs"`
	Reason string              `json:"reason"`
}

// firstMessagePlacementSystemPrompt says what the machines hold. It names no
// machine of any host: the repositories come from repo-store with each call.
const firstMessagePlacementSystemPrompt = `You decide which machine a new agent session runs on, from the first message a person sent it. The session runs a coding agent that can run shell commands.

This server runs on one machine, the server machine, and can start sessions on other machines too. A session on any machine can call this server's own HTTP routes: its stores (todos, notes, people, calendar records, predictions, skills and the rest), sessions, buttons and shared files. Only the server machine has the repositories listed in the message and their deploys, the files in the server's home folder, the services and containers that run beside this server rather than inside it with their logs and units, and the command-line tools installed there.

Answer with every need that applies, from this list:
%s

Name server_machine when the task will read or change anything only the server machine has: code in one of the listed repositories, a deploy, a running service or its logs, a file or folder on the server, or the machine itself. Name no needs for a question, research on the web, writing or reviewing text the message itself carries, planning or advice, new work in a new folder that need not live in one of the listed repositories, or work only with the server's stores through its routes. When you cannot tell whether the server machine is needed, name it: a session there can do everything, and a session elsewhere cannot reach what only the server machine has. Give the reason in one short sentence.`

// firstMessagePlacementSchema allows only needs on the vocabulary.
func firstMessagePlacementSchema() (json.RawMessage, error) {
	names := make([]msg.PlacementNeed, 0, len(msg.PlacementNeeds()))
	for _, described := range msg.PlacementNeeds() {
		names = append(names, described.Need)
	}
	enum, err := json.Marshal(names)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(fmt.Sprintf(`{
  "type": "object",
  "properties": {
    "needs": {"type": "array", "items": {"type": "string", "enum": %s}},
    "reason": {"type": "string", "maxLength": 300}
  },
  "required": ["needs", "reason"],
  "additionalProperties": false
}`, enum)), nil
}

func firstMessagePlacementVocabulary() string {
	var b strings.Builder
	for _, described := range msg.PlacementNeeds() {
		fmt.Fprintf(&b, "- %s: %s\n", described.Need, described.Summary)
	}
	return strings.TrimRight(b.String(), "\n")
}

// firstMessagePlacementPrompt is the message and the repositories it may name.
func firstMessagePlacementPrompt(message string, repositoryNames []string) string {
	var b strings.Builder
	b.WriteString("Repositories on the server machine: ")
	b.WriteString(strings.Join(repositoryNames, ", "))
	b.WriteString("\n\nTHE FIRST MESSAGE\n\n")
	if runes := []rune(message); len(runes) > firstMessagePlacementMaximumCharacters {
		b.WriteString(string(runes[:firstMessagePlacementMaximumCharacters]))
		fmt.Fprintf(&b, "\n\n(the message goes on for %d more characters)", len(runes)-firstMessagePlacementMaximumCharacters)
	} else {
		b.WriteString(message)
	}
	return b.String()
}

// firstMessageText is the text a send carries: its message, or the text of
// its blocks.
func firstMessageText(req SendMessageRequest) string {
	if req.Message != "" {
		return req.Message
	}
	var parts []string
	for _, block := range req.Blocks {
		if block.Text != nil && block.Text.Text != "" {
			parts = append(parts, block.Text.Text)
		}
	}
	return strings.Join(parts, "\n\n")
}

// askFirstMessageNeeds asks modelRole what the message needs, and answers
// the model that said so.
func (s *Service) askFirstMessageNeeds(ctx context.Context, modelRole, message string) (firstMessageNeeds, string, error) {
	if s.RepositoryNames == nil {
		return firstMessageNeeds{}, "", fmt.Errorf("this server was built without repo-store's list of repositories")
	}
	repositoryNames, err := s.RepositoryNames()
	if err != nil {
		return firstMessageNeeds{}, "", err
	}
	schema, err := firstMessagePlacementSchema()
	if err != nil {
		return firstMessageNeeds{}, "", err
	}
	asking, cancel := context.WithTimeout(ctx, firstMessagePlacementTimeout)
	defer cancel()
	reply, err := s.OneShotRouter().RunRole(asking, msg.OneShotRequest{
		Prompt:       firstMessagePlacementPrompt(message, repositoryNames),
		SystemPrompt: fmt.Sprintf(firstMessagePlacementSystemPrompt, firstMessagePlacementVocabulary()),
		ModelRole:    modelRole,
		Caller:       oneshot.OneShotCallerFirstMessagePlacement,
		Schema:       schema,
		MaxTokens:    firstMessagePlacementMaxTokens,
	})
	if err != nil {
		return firstMessageNeeds{}, "", err
	}
	if len(reply.Parsed) == 0 {
		return firstMessageNeeds{}, reply.Model, fmt.Errorf("%s answered with no needs (stop reason %q)", reply.Model, reply.StopReason)
	}
	var answer firstMessageNeeds
	if err := json.Unmarshal(reply.Parsed, &answer); err != nil {
		return firstMessageNeeds{}, reply.Model, fmt.Errorf("decode %s's answer: %w", reply.Model, err)
	}
	needs, err := distinctKnownNeeds(answer.Needs)
	if err != nil {
		return firstMessageNeeds{}, reply.Model, fmt.Errorf("%s answered %w", reply.Model, err)
	}
	answer.Needs = needs
	return answer, reply.Model, nil
}

// distinctKnownNeeds refuses a need off the vocabulary and drops repeats.
func distinctKnownNeeds(needs []msg.PlacementNeed) ([]msg.PlacementNeed, error) {
	seen := map[msg.PlacementNeed]bool{}
	distinct := []msg.PlacementNeed{}
	for _, need := range needs {
		if !msg.ValidPlacementNeed(need) {
			return nil, fmt.Errorf("the need %q, which is not on the vocabulary", need)
		}
		if !seen[need] {
			seen[need] = true
			distinct = append(distinct, need)
		}
	}
	return distinct, nil
}

// decideFirstMessagePlacement places by what the first message needs. A need
// goes where decidePlacement sends it, so server_machine keeps the session
// here and rust or gpu send it to a runner. A message that needs nothing in
// particular goes to the runner machine with the most free memory, and to
// this server's machine only when no runner can take it: that keeps this
// server's machine for the work only it can do.
func decideFirstMessagePlacement(needs []msg.PlacementNeed, options []placementOption) placementDecision {
	if len(needs) > 0 {
		return decidePlacement(needs, "", options)
	}
	decision, eligible := weighPlacementOptions(nil, options)
	if best := runnerWithMostFreeMemory(eligible, options); best >= 0 {
		decision.chosen = best
		decision.reason = "it needs nothing only this server's machine has, and of the other machines this one has the most free memory"
		return decision
	}
	for _, index := range eligible {
		if options[index].local {
			decision.chosen = index
			decision.reason = "it needs nothing only this server's machine has, but no other machine could take it"
			return decision
		}
	}
	return decision
}

// stayWhereCreated settles a waiting placement where the session was created.
func stayWhereCreated(held msg.SessionPlacement, why string) msg.SessionPlacement {
	held.AwaitingFirstMessage = false
	held.DecidedBy = msg.PlacementDecidedByFirstMessage
	held.Reason = why
	held.DecidedAt = time.Now().UTC()
	return held
}

// placementFromFirstMessage decides where a waiting session runs.
func (s *Service) placementFromFirstMessage(ctx context.Context, sess *store.Session, held msg.SessionPlacement, message string) msg.SessionPlacement {
	modelRole := s.Settings.ModelRole(config.SettingPlacementFirstMessageModelRole)
	if modelRole == "" {
		return stayWhereCreated(held, fmt.Sprintf("placement by first message is off (%s is empty), so it stays on %s",
			config.SettingPlacementFirstMessageModelRole, held.MachineName))
	}
	answer, model, err := s.askFirstMessageNeeds(ctx, modelRole, message)
	if err != nil {
		log.Printf("[placement] ERROR %s: read its first message for its needs: %v", sess.SessionID, err)
		return stayWhereCreated(held, fmt.Sprintf("no model could say what its first message needs (%v), so it stays on %s", err, held.MachineName))
	}
	subject, err := s.grantSubjectOfSession(sess)
	if err != nil {
		log.Printf("[placement] ERROR %s: %v", sess.SessionID, err)
		return stayWhereCreated(held, fmt.Sprintf("%v, so it stays on %s", err, held.MachineName))
	}
	options, err := s.placementOptions(ctx, msg.Harness(sess.Harness), answer.Needs, subject)
	if err != nil {
		log.Printf("[placement] ERROR %s: weigh the machines: %v", sess.SessionID, err)
		return stayWhereCreated(held, fmt.Sprintf("the machines could not be weighed (%v), so it stays on %s", err, held.MachineName))
	}
	decision := decideFirstMessagePlacement(answer.Needs, options)
	read := fmt.Sprintf("%s read its first message: %s", model, answer.Reason)
	if decision.chosen < 0 {
		settled := stayWhereCreated(held, fmt.Sprintf("%s; it needs %s, which no machine can give it now, so it stays on %s",
			read, describeNeeds(answer.Needs), held.MachineName))
		settled.Needs = answer.Needs
		settled.Candidates = decision.candidates
		return settled
	}
	chosen := options[decision.chosen]
	return msg.SessionPlacement{SessionID: sess.SessionID, InstanceID: chosen.instance.ID, MachineID: chosen.instance.MachineID,
		MachineName: chosen.machineName, Needs: answer.Needs, DecidedBy: msg.PlacementDecidedByFirstMessage,
		Reason: read + "; " + decision.reason, Candidates: decision.candidates, DecidedAt: time.Now().UTC()}
}

// placeByFirstMessage moves a session created with place_by_first_message
// to the machine its first message needs, before its harness first starts,
// and answers the session as it now is. Any other session comes back as it
// was.
func (s *Service) placeByFirstMessage(ctx context.Context, sess *store.Session, req SendMessageRequest) (*store.Session, error) {
	held, recorded, err := s.Store.SessionPlacementOf(sess.SessionID)
	if err != nil {
		return nil, err
	}
	if !recorded || !held.AwaitingFirstMessage {
		return sess, nil
	}
	_, spawned, err := s.Store.SessionPostingSpawnKey(sess.SessionID)
	if err != nil {
		return nil, err
	}
	var decided msg.SessionPlacement
	if spawned {
		decided = stayWhereCreated(held, fmt.Sprintf("its harness started before any message was sent, so it stays on %s", held.MachineName))
	} else {
		decided = s.placementFromFirstMessage(ctx, sess, held, firstMessageText(req))
	}
	moved, err := s.Store.PlaceSessionByFirstMessage(decided)
	if err != nil {
		return nil, err
	}
	if moved {
		log.Printf("[placement] %s placed by its first message on %s (%s): %s", sess.SessionID, decided.MachineName, decided.InstanceID, decided.Reason)
	}
	return s.Store.GetSession(sess.SessionID)
}
