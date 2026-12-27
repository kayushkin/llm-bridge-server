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
	"github.com/kayushkin/llm-bridge-server/internal/machines/toolchains"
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

const firstMessagePlacementMaxTokens = 600

// RepositoryForPlacement is one repository as the first-message placement
// reads it from repo-store: its id, its name for the model, and its home
// machine (empty for this server's own machine).
type RepositoryForPlacement struct {
	ID            int64
	Name          string
	HomeMachineID string
}

// firstMessageAnswer is the model's answer.
type firstMessageAnswer struct {
	Needs             []msg.PlacementNeed `json:"needs"`
	RepositoryIDs     []int64             `json:"repository_ids"`
	RelatedSessionIDs []string            `json:"related_session_ids"`
	Reason            string              `json:"reason"`
}

// openChatsLookback is how recently a chat's brief must have changed for the
// model to see it as open work a new session may continue or overlap.
const openChatsLookback = 24 * time.Hour

// openChatsShown caps the open chats the model reads, newest first.
const openChatsShown = 30

// openChat is one open chat the model is shown.
type openChat struct {
	sessionID   string
	machineID   string
	machineName string
	goal        string
	currentStep string
}

// firstMessagePlacementSystemPrompt says what the machines hold. It names no
// machine of any host: the repositories and chats come with each call.
const firstMessagePlacementSystemPrompt = `You decide which machine a new agent session runs on, from the first message a person sent it. The session runs a coding agent that can run shell commands.

This server runs on one machine, the server machine, and can start sessions on other machines too. A session on any machine can call this server's own HTTP routes: its stores (todos, notes, people, calendar records, predictions, skills and the rest), sessions, buttons and shared files. Each listed repository has a home machine where its sessions run, so that its work happens in one copy and not in two; the server sends a session to the home of the repository it works on. Only the server machine has the files in the server's home folder, the services and containers that run beside this server rather than inside it with their logs and units, and the command-line tools installed there.

Answer with:
- repository_ids: every listed repository the task will read or change, the one the work is mainly about first. Empty when it touches none. A repository the message only mentions, as an example or to say which sessions or machines it asks about, is not one the task reads or changes: a question about where sessions run or how busy the machines are touches no repository.
- related_session_ids: every listed open chat the message continues, or that already works on the same task or the same change, so the new session runs beside it and reads it first. A chat the message only asks about, or counts among others, is not one it continues. Empty when none.
- needs: every need that applies, from this list:
%s
- reason: one short sentence.

Name server_machine when the task will read or change anything only the server machine has: a deploy, a running service or its logs, a file or folder on the server outside the listed repositories, or the machine itself. Code in a listed repository goes in repository_ids, not in needs. Name no needs for a question, research on the web, writing or reviewing text the message itself carries, planning or advice, new work in a new folder that need not live in one of the listed repositories, or work only with the server's stores through its routes. When the task touches no listed repository and you cannot tell whether the server machine is needed, name it: a session there can do everything, and a session elsewhere cannot reach what only the server machine has.`

// firstMessagePlacementSchema allows only needs on the vocabulary, and only
// the repositories and chats the model was shown.
func firstMessagePlacementSchema(repositories []RepositoryForPlacement, chats []openChat) (json.RawMessage, error) {
	names := make([]msg.PlacementNeed, 0, len(msg.PlacementNeeds()))
	for _, described := range msg.PlacementNeeds() {
		names = append(names, described.Need)
	}
	repositoryIDs := make([]int64, 0, len(repositories))
	for _, repository := range repositories {
		repositoryIDs = append(repositoryIDs, repository.ID)
	}
	sessionIDs := make([]string, 0, len(chats))
	for _, chat := range chats {
		sessionIDs = append(sessionIDs, chat.sessionID)
	}
	schema := firstMessagePlacementSchemaShape{
		Type: "object",
		Properties: firstMessagePlacementSchemaProperties{
			Needs:             schemaArrayOf("string", names),
			RepositoryIDs:     schemaArrayOf("integer", repositoryIDs),
			RelatedSessionIDs: schemaArrayOf("string", sessionIDs),
			Reason:            schemaString{Type: "string", MaxLength: 300},
		},
		Required:             []string{"needs", "repository_ids", "related_session_ids", "reason"},
		AdditionalProperties: false,
	}
	return json.Marshal(schema)
}

type firstMessagePlacementSchemaShape struct {
	Type                 string                                `json:"type"`
	Properties           firstMessagePlacementSchemaProperties `json:"properties"`
	Required             []string                              `json:"required"`
	AdditionalProperties bool                                  `json:"additionalProperties"`
}

type firstMessagePlacementSchemaProperties struct {
	Needs             schemaArray  `json:"needs"`
	RepositoryIDs     schemaArray  `json:"repository_ids"`
	RelatedSessionIDs schemaArray  `json:"related_session_ids"`
	Reason            schemaString `json:"reason"`
}

type schemaArray struct {
	Type     string     `json:"type"`
	Items    schemaEnum `json:"items"`
	MaxItems *int       `json:"maxItems,omitempty"`
}

type schemaEnum struct {
	Type string          `json:"type"`
	Enum json.RawMessage `json:"enum,omitempty"`
}

type schemaString struct {
	Type      string `json:"type"`
	MaxLength int    `json:"maxLength"`
}

// schemaArrayOf is an array whose items must be one of values. An empty
// list allows no items at all, since a JSON schema enum may not be empty.
func schemaArrayOf[T any](itemType string, values []T) schemaArray {
	if len(values) == 0 {
		none := 0
		return schemaArray{Type: "array", Items: schemaEnum{Type: itemType}, MaxItems: &none}
	}
	enum, err := json.Marshal(values)
	if err != nil {
		// Strings and integers always marshal.
		panic(fmt.Sprintf("marshal a schema enum: %v", err))
	}
	return schemaArray{Type: "array", Items: schemaEnum{Type: itemType, Enum: enum}}
}

func firstMessagePlacementVocabulary() string {
	var b strings.Builder
	for _, described := range msg.PlacementNeeds() {
		fmt.Fprintf(&b, "- %s: %s\n", described.Need, described.Summary)
	}
	return strings.TrimRight(b.String(), "\n")
}

// firstMessagePlacementPrompt is the message, the repositories it may name
// and the open chats it may continue.
func firstMessagePlacementPrompt(message string, repositories []RepositoryForPlacement, chats []openChat) string {
	var b strings.Builder
	b.WriteString("REPOSITORIES (id: name)\n")
	for _, repository := range repositories {
		fmt.Fprintf(&b, "%d: %s\n", repository.ID, repository.Name)
	}
	b.WriteString("\nOPEN CHATS (id | machine | goal | current step)\n")
	if len(chats) == 0 {
		b.WriteString("(none)\n")
	}
	for _, chat := range chats {
		fmt.Fprintf(&b, "%s | %s | %s | %s\n", chat.sessionID, chat.machineName, oneLine(chat.goal, 300), oneLine(chat.currentStep, 200))
	}
	b.WriteString("\nTHE FIRST MESSAGE\n\n")
	if runes := []rune(message); len(runes) > firstMessagePlacementMaximumCharacters {
		b.WriteString(string(runes[:firstMessagePlacementMaximumCharacters]))
		fmt.Fprintf(&b, "\n\n(the message goes on for %d more characters)", len(runes)-firstMessagePlacementMaximumCharacters)
	} else {
		b.WriteString(message)
	}
	return b.String()
}

// oneLine puts text on one line and cuts it at limit characters, for a line
// of the prompt.
func oneLine(text string, limit int) string {
	flat := strings.Join(strings.Fields(text), " ")
	if runes := []rune(flat); len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return flat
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

// askFirstMessage asks modelRole what the message needs, which repositories
// it works on and which open chats it continues, and answers the model that
// said so.
func (s *Service) askFirstMessage(ctx context.Context, modelRole, message string, repositories []RepositoryForPlacement, chats []openChat) (firstMessageAnswer, string, error) {
	schema, err := firstMessagePlacementSchema(repositories, chats)
	if err != nil {
		return firstMessageAnswer{}, "", err
	}
	asking, cancel := context.WithTimeout(ctx, firstMessagePlacementTimeout)
	defer cancel()
	reply, err := s.OneShotRouter().RunRole(asking, msg.OneShotRequest{
		Prompt:       firstMessagePlacementPrompt(message, repositories, chats),
		SystemPrompt: fmt.Sprintf(firstMessagePlacementSystemPrompt, firstMessagePlacementVocabulary()),
		ModelRole:    modelRole,
		Caller:       oneshot.OneShotCallerFirstMessagePlacement,
		Schema:       schema,
		MaxTokens:    firstMessagePlacementMaxTokens,
	})
	if err != nil {
		return firstMessageAnswer{}, "", err
	}
	if len(reply.Parsed) == 0 {
		return firstMessageAnswer{}, reply.Model, fmt.Errorf("%s gave no answer (stop reason %q)", reply.Model, reply.StopReason)
	}
	var answer firstMessageAnswer
	if err := json.Unmarshal(reply.Parsed, &answer); err != nil {
		return firstMessageAnswer{}, reply.Model, fmt.Errorf("decode %s's answer: %w", reply.Model, err)
	}
	if answer.Needs, err = distinctKnownNeeds(answer.Needs); err != nil {
		return firstMessageAnswer{}, reply.Model, fmt.Errorf("%s answered %w", reply.Model, err)
	}
	repositoryIDs := make([]int64, 0, len(repositories))
	for _, repository := range repositories {
		repositoryIDs = append(repositoryIDs, repository.ID)
	}
	if answer.RepositoryIDs, err = distinctShown(answer.RepositoryIDs, repositoryIDs, "repository"); err != nil {
		return firstMessageAnswer{}, reply.Model, fmt.Errorf("%s answered %w", reply.Model, err)
	}
	sessionIDs := make([]string, 0, len(chats))
	for _, chat := range chats {
		sessionIDs = append(sessionIDs, chat.sessionID)
	}
	if answer.RelatedSessionIDs, err = distinctShown(answer.RelatedSessionIDs, sessionIDs, "open chat"); err != nil {
		return firstMessageAnswer{}, reply.Model, fmt.Errorf("%s answered %w", reply.Model, err)
	}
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

// distinctShown refuses a value the model was not shown and drops repeats,
// keeping the model's order.
func distinctShown[T comparable](named, shown []T, kind string) ([]T, error) {
	allowed := make(map[T]bool, len(shown))
	for _, value := range shown {
		allowed[value] = true
	}
	seen := map[T]bool{}
	distinct := []T{}
	for _, value := range named {
		if !allowed[value] {
			return nil, fmt.Errorf("the %s %v, which it was not shown", kind, value)
		}
		if !seen[value] {
			seen[value] = true
			distinct = append(distinct, value)
		}
	}
	return distinct, nil
}

// decideFirstMessagePlacementByNeeds places by what the first message needs.
// A need goes where decidePlacement sends it, so server_machine keeps the
// session here and rust or gpu send it to a runner. A message that needs
// nothing in particular goes to the least loaded runner machine, and to this
// server's machine only when no runner can take it: that keeps this server's
// machine for the work only it can do.
func decideFirstMessagePlacementByNeeds(needs []msg.PlacementNeed, options []placementOption) placementDecision {
	if len(needs) > 0 {
		return decidePlacement(needs, "", options)
	}
	decision, eligible := weighPlacementOptions(nil, options)
	if best, why := leastLoadedRunner(eligible, options); best >= 0 {
		decision.chosen = best
		decision.reason = "it needs nothing only this server's machine has, and of the other machines " + why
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

// placementTarget is the machine an answer points at before its needs: the
// home of the repository the work is mainly about, or else the machine of
// the first open chat it continues.
type placementTarget struct {
	machineID   string
	machineName string
	// repositoryID is the repository whose home the machine is, or 0 when a
	// related chat pointed at it. Only a repository's work can be done in
	// another machine's copy.
	repositoryID int64
	// because says why, as the start of the placement's reason.
	because string
}

// placementTargetOf is the main repository's home, else the first related
// chat's machine, else nil.
func placementTargetOf(repositories []msg.PlacementRepository, related []msg.PlacementRelatedSession) *placementTarget {
	if len(repositories) > 0 {
		home := repositories[0]
		return &placementTarget{machineID: home.HomeMachineID, machineName: home.HomeMachineName, repositoryID: home.RepoID,
			because: fmt.Sprintf("it works on %s, whose home machine is %s", home.Name, home.HomeMachineName)}
	}
	if len(related) > 0 {
		chat := related[0]
		return &placementTarget{machineID: chat.MachineID, machineName: chat.MachineName,
			because: fmt.Sprintf("it continues %s, which runs on %s", chat.SessionID, chat.MachineName)}
	}
	return nil
}

// buildTools are the toolchains a machine must share with a repository's
// home to stand in for it.
var buildTools = []string{toolchains.Cargo, "go", "node"}

// whyCannotStandIn says why the option cannot take a session from a busy
// home, or is empty when it can. It must be a runner machine that holds a
// copy of the repository, meets the session's needs, has every build tool the
// home has, and is known not to be busy. This server's machine never stands
// in: it is kept for the work only it can do.
func (option placementOption) whyCannotStandIn(needs []msg.PlacementNeed, home placementOption, machinesWithCopy map[string]bool) string {
	switch {
	case option.local:
		return "it is this server's machine"
	case !machinesWithCopy[option.instance.MachineID]:
		return "it reported no copy that matches the repository"
	case option.load == nil:
		return "its load is not known"
	}
	if whyNot := option.whyNot(needs); whyNot != "" {
		return whyNot
	}
	if whyBusy := option.whyBusy(); whyBusy != "" {
		return whyBusy
	}
	for _, tool := range buildTools {
		if toolchains.Has(home.toolchains, tool) && !toolchains.Has(option.toolchains, tool) {
			return fmt.Sprintf("a login shell there finds no %s, which %s has", tool, home.machineName)
		}
	}
	return ""
}

// standInForBusyHome is the machine that takes a repository's session while
// its home is busy: the one with the most free memory among those that can
// stand in. It is -1 when none can, with why. Work on the GPU stays at home,
// where the repository's display and drivers are set up, and so does work
// that needs this server's machine.
func standInForBusyHome(needs []msg.PlacementNeed, home int, options []placementOption, machinesWithCopy map[string]bool) (int, string) {
	for _, need := range needs {
		if need == msg.PlacementNeedGPU || need == msg.PlacementNeedServerMachine {
			return -1, fmt.Sprintf("work that needs %s stays at its home", need)
		}
	}
	if options[home].toolchains == nil {
		return -1, "its build tools are not known, so no other machine can be checked for them"
	}
	best := -1
	var refusals []string
	for index, option := range options {
		if index == home {
			continue
		}
		if why := option.whyCannotStandIn(needs, options[home], machinesWithCopy); why != "" {
			refusals = append(refusals, fmt.Sprintf("%s: %s", option.machineName, why))
			continue
		}
		if best < 0 || option.availableMemoryBytes > options[best].availableMemoryBytes {
			best = index
		}
	}
	if best >= 0 {
		return best, ""
	}
	return -1, "no other machine can stand in for it (" + strings.Join(refusals, "; ") + ")"
}

// decideFirstMessagePlacement places at the target whenever the target can
// take the session. A repository's home takes it whatever its needs say: the
// work belongs in the home's copy. A related chat's machine takes it only
// when it also meets the needs: a model names a chat as related far more
// readily than a session needs that chat's files. A home that is busy gives the session to a machine that
// can stand in for it (standInForBusyHome), and keeps it when none can;
// machinesWithCopy is the machines that hold a copy of the target's
// repository. When the target cannot take it — its runner is gone, its
// harness is signed out, the principal may not use it, or it has no instance
// of the session's harness — it places by needs. The answer's second value
// says why the target did not take it, and is empty when it did or there was
// none.
func decideFirstMessagePlacement(needs []msg.PlacementNeed, target *placementTarget, options []placementOption, machinesWithCopy map[string]bool) (placementDecision, string) {
	if target == nil {
		return decideFirstMessagePlacementByNeeds(needs, options), ""
	}
	decision, _ := weighPlacementOptions(nil, options)
	targetWhyNot := fmt.Sprintf("%s has no enabled instance of this session's harness", target.machineName)
	for index, option := range options {
		if option.instance.MachineID != target.machineID {
			continue
		}
		var neededHere []msg.PlacementNeed
		if target.repositoryID == 0 {
			neededHere = needs
		}
		if whyNot := option.whyNot(neededHere); whyNot != "" {
			targetWhyNot = fmt.Sprintf("%s cannot take it: %s", target.machineName, whyNot)
			break
		}
		decision.chosen = index
		decision.reason = target.because
		whyBusy := option.whyBusy()
		if whyBusy == "" || target.repositoryID == 0 {
			return decision, ""
		}
		standIn, whyNone := standInForBusyHome(needs, index, options, machinesWithCopy)
		if standIn < 0 {
			decision.reason = fmt.Sprintf("%s; %s is busy (%s), but %s", target.because, target.machineName, whyBusy, whyNone)
			return decision, ""
		}
		decision.chosen = standIn
		decision.reason = fmt.Sprintf("%s, but %s is busy (%s); %s is not, and has a copy of it and the same build tools",
			target.because, target.machineName, whyBusy, options[standIn].machineName)
		return decision, fmt.Sprintf("%s is busy (%s)", target.machineName, whyBusy)
	}
	fallback := decideFirstMessagePlacementByNeeds(needs, options)
	fallback.reason = fmt.Sprintf("%s, but %s; %s", target.because, targetWhyNot, fallback.reason)
	return fallback, targetWhyNot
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
	stay := func(what string, err error) msg.SessionPlacement {
		log.Printf("[placement] ERROR %s: %s: %v", sess.SessionID, what, err)
		return stayWhereCreated(held, fmt.Sprintf("%s failed (%v), so it stays on %s", what, err, held.MachineName))
	}
	repositories, err := s.repositoriesForPlacement()
	if err != nil {
		return stay("reading repo-store's repositories", err)
	}
	chats, err := s.openChatsForPlacement(sess)
	if err != nil {
		return stay("reading the open chats", err)
	}
	answer, model, err := s.askFirstMessage(ctx, modelRole, message, repositories, chats)
	if err != nil {
		return stay("reading its first message", err)
	}
	placedRepositories, err := s.placementRepositoriesOf(answer.RepositoryIDs, repositories)
	if err != nil {
		return stay("finding the home machines of the repositories it works on", err)
	}
	related := relatedChatsOf(answer.RelatedSessionIDs, chats)
	subject, err := s.grantSubjectOfSession(sess)
	if err != nil {
		return stay("reading the session's principal", err)
	}
	options, err := s.placementOptions(ctx, msg.Harness(sess.Harness), answer.Needs, subject)
	if err != nil {
		return stay("weighing the machines", err)
	}
	target := placementTargetOf(placedRepositories, related)
	machinesWithCopy, err := s.readForStandIn(ctx, target, options)
	if err != nil {
		// The home can still take the session, so this only costs the choice
		// of a calmer machine; the reason then names what was not known.
		log.Printf("[placement] ERROR %s: find a machine to stand in for the busy home: %v", sess.SessionID, err)
	}
	decision, targetWhyNot := decideFirstMessagePlacement(answer.Needs, target, options, machinesWithCopy)
	read := fmt.Sprintf("%s read its first message: %s", model, answer.Reason)
	var placement msg.SessionPlacement
	if decision.chosen < 0 {
		placement = stayWhereCreated(held, fmt.Sprintf("%s; %s, so it stays on %s", read, noMachineCanTakeIt(answer.Needs, targetWhyNot), held.MachineName))
		placement.Needs = answer.Needs
		placement.Candidates = decision.candidates
	} else {
		chosen := options[decision.chosen]
		placement = msg.SessionPlacement{SessionID: sess.SessionID, InstanceID: chosen.instance.ID, MachineID: chosen.instance.MachineID,
			MachineName: chosen.machineName, Needs: answer.Needs, DecidedBy: msg.PlacementDecidedByFirstMessage,
			Reason: read + "; " + decision.reason, Candidates: decision.candidates, DecidedAt: time.Now().UTC()}
	}
	placement.Repositories = placedRepositories
	placement.RelatedSessions = related
	placement.AwayFromHome = len(placedRepositories) > 0 && placement.MachineID != placedRepositories[0].HomeMachineID
	placement.NoteForAgent = placementNoteForAgent(placement, targetWhyNot)
	return placement
}

// readForStandIn reads what only a busy home needs: which machines hold a
// copy of its repository, and, when the home is this server's machine, that
// machine's build tools, which it sets on its option. It reads nothing and
// answers no machine when the target is no repository's home or is not busy.
func (s *Service) readForStandIn(ctx context.Context, target *placementTarget, options []placementOption) (map[string]bool, error) {
	if target == nil || target.repositoryID == 0 {
		return map[string]bool{}, nil
	}
	for index := range options {
		if options[index].instance.MachineID != target.machineID || options[index].whyBusy() == "" {
			continue
		}
		if options[index].local && options[index].toolchains == nil {
			found, err := s.LocalToolchains.read(ctx)
			if err != nil {
				return nil, err
			}
			options[index].toolchains = found
		}
		return s.MachineRoutes.MachinesWithCopyOf(target.repositoryID)
	}
	return map[string]bool{}, nil
}

// noMachineCanTakeIt says why no machine took a session.
func noMachineCanTakeIt(needs []msg.PlacementNeed, targetWhyNot string) string {
	why := "no machine can take it now"
	if len(needs) > 0 {
		why = fmt.Sprintf("it needs %s, which no machine can give it now", describeNeeds(needs))
	}
	if targetWhyNot != "" {
		why = targetWhyNot + ", and " + why
	}
	return why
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
