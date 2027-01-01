package projects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kayushkin/llm-bridge/msg"
)

// The session filer files chat sessions under projects. A pass lists the
// chats llm-bridge-server changed in a window, leaves alone the ones it already
// judged and has no reason to judge again, and for each of the rest asks a
// model which project the chat belongs to and what kind of chat it is, from
// what the person wrote in it, with the chat's brief when there is one. The
// pick becomes a link at once, marked unsure when the odds are low, so a chat
// is found where it most likely belongs and one click moves it. A chat no
// project covers becomes a proposal a person decides. A chat someone else
// filed is judged for its kind alone. The filer never makes a project.
//
// Nothing tells this service that a brief was written, so a scheduler job
// runs a pass every few minutes; a backfill is the same pass over a longer
// window.

// SessionFilerName is created_by on every link and filing the filer writes.
const SessionFilerName = "project-store session filer"

// SessionFilerCaller is how llm-bridge-server's logs name the filer's model calls.
const SessionFilerCaller = "project-store-session-filer"

// sessionFilerConcurrentModelCalls is how many sessions one pass judges at once.
// Two leaves the providers' limits room for the person's own chats.
const sessionFilerConcurrentModelCalls = 2

// sessionFilerSummaryPageSize is how many chats one page of the bridge's list holds.
const sessionFilerSummaryPageSize = 500

// MaximumSessionFilerWindowDays is the longest window a pass may be asked for.
const MaximumSessionFilerWindowDays = 365

// What llm-bridge-server calls a chat a person has with a harness, and the
// origin of a session it did not start itself.
const (
	bridgeSessionTypeInteractive = "interactive"
	bridgeSessionPurposeChat     = "chat"
	bridgeSessionOriginDiscovery = "discovery"
)

// SessionFiler runs filing passes.
type SessionFiler struct {
	Store  *Store
	Owners *Owners
	// ModelRole is the model-store role asked, through llm-bridge-server's
	// one-shot router. Empty refuses every pass.
	ModelRole string
	// UnsureBelowConfidence is the odds under which a filing is marked unsure,
	// for a person to confirm or move.
	UnsureBelowConfidence float64
	// QuietBeforeFilingWithoutABrief is how long a chat with no brief must
	// have been unchanged before it is judged without one. A chat gets its
	// brief when its first turn ends, so a shorter wait would judge chats
	// whose brief is about to be written.
	QuietBeforeFilingWithoutABrief time.Duration
	// Window is how far back a pass looks when the caller names no window.
	Window time.Duration
	// SessionsPerPass is how many sessions a pass judges when the caller
	// names no limit.
	SessionsPerPass int
	// FirstMessageModelRole is read at each first message: the model-store
	// role asked to file a chat from it, before the chat's harness first
	// starts, so the project's context reaches the first reply. Nil, or an
	// empty answer, files no chat that way; the passes still file it once
	// it has a brief.
	FirstMessageModelRole func() string

	running sync.Mutex
}

// Validate refuses settings no pass could run with, so a bad value stops the
// service at start instead of filing nothing, or everything, later.
func (filer *SessionFiler) Validate() error {
	switch {
	case filer.UnsureBelowConfidence <= 0 || filer.UnsureBelowConfidence > 1:
		return fmt.Errorf("the session filer marks filings unsure below odds of %v; it must be above 0 and at most 1", filer.UnsureBelowConfidence)
	case filer.Window <= 0:
		return fmt.Errorf("the session filer's window is %s; it must be longer than nothing", filer.Window)
	case filer.SessionsPerPass < 1:
		return fmt.Errorf("the session filer judges %d sessions a pass; it must be at least 1", filer.SessionsPerPass)
	case filer.QuietBeforeFilingWithoutABrief < 0:
		return fmt.Errorf("the session filer's wait before filing without a brief is %s; it must not be negative", filer.QuietBeforeFilingWithoutABrief)
	}
	return nil
}

// SessionFilerRunRequest is the body of POST /session-filings/run.
type SessionFilerRunRequest struct {
	// SinceDays is how many days back the pass looks; 0 means the filer's window.
	SinceDays int
	// Limit is the most sessions the pass judges; 0 means the filer's own.
	Limit int
	// JudgedBefore, unix seconds, has the pass judge again every chat in its
	// window whose newest filing is older, whatever that filing said, except
	// one a person decided. Repeating the same call carries on where the last
	// stopped, so a whole history is judged again in passes. 0 means none.
	JudgedBefore int64
}

// chatSessionsChangedSince lists the chats llm-bridge-server changed since
// then, newest first. The bridge pages its list by the text of updated_at,
// which it has stored in more than one time zone, so the pages are only
// roughly in time order: reading goes on until a page ends a day before the
// window, and each row is kept or dropped by its own time.
func (owners *Owners) chatSessionsChangedSince(ctx context.Context, since time.Time) ([]BridgeChatSession, error) {
	bridge, err := owners.bridge("the chat sessions")
	if err != nil {
		return nil, fmt.Errorf("list chat sessions: %w", err)
	}
	var chats []BridgeChatSession
	seen := map[string]bool{}
	cursor := ""
	for {
		page, next, err := bridge.ChatSessions(ctx, cursor, sessionFilerSummaryPageSize)
		if err := askOwner("llm-bridge-server, the chat sessions", err); err != nil {
			return nil, fmt.Errorf("list chat sessions: %w", err)
		}
		for _, chat := range page {
			if chat.UpdatedAt.Before(since) || seen[chat.SessionID] {
				continue
			}
			seen[chat.SessionID] = true
			chats = append(chats, chat)
		}
		if next == "" || len(page) == 0 || next == cursor {
			break
		}
		if page[len(page)-1].UpdatedAt.Before(since.Add(-24 * time.Hour)) {
			break
		}
		cursor = next
	}
	sort.SliceStable(chats, func(i, j int) bool { return chats[i].UpdatedAt.After(chats[j].UpdatedAt) })
	return chats, nil
}

// sessionBriefsChangedSince reads every brief llm-bridge-server changed since
// then, by session id.
func (owners *Owners) sessionBriefsChangedSince(ctx context.Context, since time.Time) (map[string]msg.SessionBriefView, error) {
	bridge, err := owners.bridge("the session briefs")
	if err != nil {
		return nil, fmt.Errorf("read session briefs: %w", err)
	}
	views, err := bridge.SessionBriefsUpdatedSince(ctx, since)
	if err := askOwner("llm-bridge-server, the session briefs", err); err != nil {
		return nil, fmt.Errorf("read session briefs: %w", err)
	}
	briefs := make(map[string]msg.SessionBriefView, len(views))
	for _, view := range views {
		if view.Brief != nil {
			briefs[view.Brief.SessionID] = view
		}
	}
	return briefs, nil
}

// sessionReposSince reads, from work-graph-store, the repos each session moved
// refs in since then, by session id, the most moved first.
func (owners *Owners) sessionReposSince(ctx context.Context, since time.Time) (map[string][]SessionRepo, error) {
	repositories, err := owners.repositories("the repos sessions changed")
	if err != nil {
		return nil, fmt.Errorf("read the repos sessions changed: %w", err)
	}
	rows, err := repositories.SessionRepos(ctx, since.UnixNano())
	if err := askOwner("work-graph-store, the repos sessions changed", err); err != nil {
		return nil, fmt.Errorf("read the repos sessions changed: %w", err)
	}
	repos := map[string][]SessionRepo{}
	for _, row := range rows {
		repos[row.SessionID] = append(repos[row.SessionID], row)
	}
	for _, list := range repos {
		sort.SliceStable(list, func(i, j int) bool { return list[i].RefUpdates > list[j].RefUpdates })
	}
	return repos, nil
}

// sessionFilerSkipReason says why the filer does not file a session, or ""
// when it does. It files the chats a person has through a frontend, and
// nothing a scheduler, an orchestrator sweep, another session or a harness run
// outside the bridge started.
//
// bridge-ui restates this rule as projectFilerFilesSession
// (ui/bridge-ui/src/projects.ts), to tell the chats that wait on a filing from
// the sessions that never get one. Change the two together.
func sessionFilerSkipReason(session BridgeSession) string {
	switch {
	case session.Type != bridgeSessionTypeInteractive:
		return "not a chat: type " + session.Type
	case session.Purpose != bridgeSessionPurposeChat && !msg.SessionCarriesAPersonsOwnWords(session.Purpose, session.Origin):
		return "not a chat: purpose " + session.Purpose
	case session.Origin == bridgeSessionOriginDiscovery:
		return "ran outside the bridge: a one-shot call or a test run found on disk"
	case session.ManagerSessionID != "":
		return "started by another session"
	}
	return ""
}

// judgedAgain says whether a judged session is to be judged again. Four
// things bring one back: its brief records a changed goal after the filing;
// the filer judged it without a brief, nobody has decided on that since, and it
// now has one; the filing was a guess or found nothing, and the person has
// since written as much again as it was judged on; or no project covered it and
// one has been made since, which may be the one it belongs to.
func judgedAgain(filing SessionFiling, brief msg.SessionBriefView, hasBrief bool, personMessageCount, newestProjectCreatedAt int64) bool {
	if filing.Status == SessionFilingProposed && filing.CreatedAt < newestProjectCreatedAt {
		return true
	}
	guessed := filing.Status == SessionFilingProposed || filing.Status == SessionFilingNothingToFile || (filing.Status == SessionFilingFiled && filing.Unsure)
	if guessed && personMessageCount > 0 && personMessageCount >= 2*filing.PersonMessageCount {
		return true
	}
	if !hasBrief {
		return false
	}
	for _, revision := range brief.Revisions {
		if revision.GoalChanged && revision.CreatedAt.Unix() > filing.CreatedAt {
			return true
		}
	}
	undecided := guessed || filing.Status == SessionFilingFiled || filing.Status == SessionFilingLeftAsFiled
	readABrief := filing.Evidence == SessionFilingEvidenceBrief || filing.Evidence == SessionFilingEvidenceMessagesAndBrief
	return undecided && !readABrief
}

// sessionToFile is everything the model is shown about one chat.
type sessionToFile struct {
	Session BridgeSession
	// Goal and CurrentStep are the brief's; both empty when there is none.
	Goal        string
	CurrentStep string
	Evidence    string
	Repos       []SessionRepo
	// Messages are the person's messages the model is shown, oldest first, and
	// MessageCount how many the person wrote in all.
	Messages     []string
	MessageCount int64
	// OtherChatsWithItsOnlyMessage is above 0 for a chat that is one run of a
	// test: how many other chats hold the same single message.
	OtherChatsWithItsOnlyMessage int64
}

const sessionFilerSystemPrompt = `You file one chat between a person and their AI assistants. You are shown the homes a chat can be filed under, grouped by area, and then the chat: what the person wrote in it, and its goal when one is known.

project_id is the one home the chat belongs to. Judge from what the person wanted, not from which repo or machine was touched. When a chat works on one thing in order to serve another (a slow machine because a game's builds fill it), file it under what the person was after. The chat's name was often made from its first message alone, so trust the person's own words over it. Sharing a subject with a home is not belonging to it: its description says what it takes.

Give your best guess even when you are not sure, and say how sure you are in confidence: the odds, from 0 to 1, that the person would file the chat there. An unsure guess is marked for the person to check, so an honest 0.4 is more use to them than an empty answer or an inflated 0.8. Answer with an empty project_id, and confidence 0, only when no home covers the chat at all. Never answer with an id that is not in the list.

runner_up_project_id is the home you would pick if project_id were wrong, or empty when no other comes close.

nothing_to_file is true only when the chat holds nothing the person wanted: a test message ("reply with ok"), a greeting with nothing after it, a chat that never got to a request, or one that only tries the assistant or the system out (its name or words call it a check or say to delete it, or all it holds is a stock task nobody needs done, such as adding two and two or counting to sixty). Then project_id is empty. A chat with any real question or task is never nothing_to_file, however short, and a passing curiosity is a real question.

why is one plain sentence naming the evidence.`

// chatKindDescription is the kinds of chat as the model is told them.
func chatKindDescription() string {
	var parts []string
	for _, info := range ChatKinds {
		parts = append(parts, info.Kind+" ("+info.Meaning+")")
	}
	return "What the person wanted done: " + strings.Join(parts, "; ") + "."
}

func sessionFilerOutputSchema(homes []sessionFilerHome) (json.RawMessage, error) {
	ids := []string{""}
	for _, home := range homes {
		ids = append(ids, home.Project.ID)
	}
	var kinds []string
	for _, info := range ChatKinds {
		kinds = append(kinds, info.Kind)
	}
	noOdds, certain := 0.0, 1.0
	return json.Marshal(modelAnswerSchema{
		Type: "object",
		Properties: map[string]modelAnswerSchema{
			"project_id":           {Type: "string", Enum: ids, Description: "The id of the home the chat belongs to; empty only when none covers it."},
			"runner_up_project_id": {Type: "string", Enum: ids, Description: "The home to pick if project_id were wrong; empty when no other comes close."},
			"nothing_to_file":      {Type: "boolean", Description: "True only for a chat with no aim at all: a test message, a bare greeting."},
			"confidence":           {Type: "number", Minimum: &noOdds, Maximum: &certain, Description: "The odds the person would file the chat under project_id."},
			"chat_kind":            {Type: "string", Enum: kinds, Description: chatKindDescription()},
			"why":                  {Type: "string", Description: "One sentence naming the evidence."},
		},
		Required: []string{"project_id", "runner_up_project_id", "nothing_to_file", "confidence", "chat_kind", "why"},
	})
}

// sessionFilerPrompt lays out the homes and the chat for the model.
func sessionFilerPrompt(homes []sessionFilerHome, session sessionToFile, repoNames map[int64]string) string {
	var prompt strings.Builder
	prompt.WriteString("# Homes\n")
	area := "\x00"
	for _, home := range homes {
		if home.Area != area {
			area = home.Area
			heading := area
			if heading == "" {
				heading = "In no area"
			}
			fmt.Fprintf(&prompt, "\n## %s\n\n", heading)
		}
		fmt.Fprintf(&prompt, "- %s: %s.", home.Project.ID, home.Project.Name)
		if home.PartOf != "" {
			fmt.Fprintf(&prompt, " A part of %s.", home.PartOf)
		}
		scope := home.Project.ChatScope
		if scope == "" {
			scope = home.Project.Goal
		}
		if scope != "" {
			prompt.WriteString(" " + oneLine(scope))
		}
		prompt.WriteString("\n")
	}
	prompt.WriteString("\n# The chat\n\n")
	fmt.Fprintf(&prompt, "Name: %s\n", session.Session.DisplayName)
	if session.Goal != "" {
		fmt.Fprintf(&prompt, "Goal: %s\n", session.Goal)
	}
	if session.CurrentStep != "" {
		fmt.Fprintf(&prompt, "Where it stands: %s\n", session.CurrentStep)
	}
	if len(session.Repos) > 0 {
		var names []string
		for _, repo := range session.Repos {
			names = append(names, repoNames[repo.RepoStoreID])
		}
		fmt.Fprintf(&prompt, "Repos it changed, the most changed first: %s\n", strings.Join(names, ", "))
	}
	switch {
	case session.Evidence == SessionFilingEvidenceFirstMessage && session.MessageCount == 0:
		prompt.WriteString("\nThe chat has just begun. Its first message, which the agent of another chat wrote to start it:\n\n")
	case session.Evidence == SessionFilingEvidenceFirstMessage:
		prompt.WriteString("\nThe chat has just begun. Its first message, as the person wrote it:\n\n")
	case len(session.Messages) == 0:
		prompt.WriteString("\nNo message in it was recorded as the person's own.\n")
	case int64(len(session.Messages)) == session.MessageCount:
		prompt.WriteString("\nEvery message the person wrote in it, oldest first:\n\n")
	default:
		fmt.Fprintf(&prompt, "\n%d of the %d messages the person wrote in it, oldest first, the first and the last among them:\n\n", len(session.Messages), session.MessageCount)
	}
	for _, message := range session.Messages {
		prompt.WriteString(fencedText(message))
	}
	return prompt.String()
}

// How much of what the person wrote the model is shown: the opening message
// says the most about what a chat is for, and a spread of the rest shows where
// it went. A study of 1,128 chats read this much and two models agreed on the
// home of nine in ten.
const (
	filedMessagesShown            = 12
	filedOpeningMessageCharacters = 1500
	filedLaterMessageCharacters   = 350
	filedCodeBlockCharacters      = 300
)

var (
	pastedContentBlock = regexp.MustCompile(`(?s)<pasted_content.*?</pasted_content>`)
	fencedCodeBlock    = regexp.MustCompile("(?s)```.*?```")
)

// messagesForTheFiler picks and shortens what the model is shown of the
// person's messages: the first, the last and an even spread between them.
func messagesForTheFiler(responses []PersonResponse) []string {
	shown := responses
	if len(responses) > filedMessagesShown {
		shown = []PersonResponse{responses[0]}
		rest := responses[1:]
		for index := range filedMessagesShown - 1 {
			shown = append(shown, rest[index*(len(rest)-1)/(filedMessagesShown-2)])
		}
	}
	messages := make([]string, 0, len(shown))
	for index, response := range shown {
		limit := filedLaterMessageCharacters
		if index == 0 {
			limit = filedOpeningMessageCharacters
		}
		text := pastedContentBlock.ReplaceAllString(response.Text, "[pasted text]")
		text = fencedCodeBlock.ReplaceAllStringFunc(text, func(block string) string { return shortened(block, filedCodeBlockCharacters) })
		messages = append(messages, shortened(strings.TrimSpace(text), limit))
	}
	return messages
}

// shortened is text cut to at most limit characters, saying so when it was.
func shortened(text string, limit int) string {
	if cut := firstCharacters(text, limit); cut != text {
		return cut + " …[cut]"
	}
	return text
}

// fencedText is text in a code fence longer than any run of backticks in it,
// so nothing in the text can close the fence.
func fencedText(text string) string {
	longestRun, run := 0, 0
	for _, character := range text {
		if character == '`' {
			run++
			longestRun = max(longestRun, run)
			continue
		}
		run = 0
	}
	fence := strings.Repeat("`", max(3, longestRun+1))
	return fence + "\n" + strings.TrimRight(text, "\n") + "\n" + fence + "\n"
}

// sessionFilerVerdict is the model's answer.
type sessionFilerVerdict struct {
	ProjectID         string  `json:"project_id"`
	RunnerUpProjectID string  `json:"runner_up_project_id"`
	NothingToFile     bool    `json:"nothing_to_file"`
	Confidence        float64 `json:"confidence"`
	ChatKind          string  `json:"chat_kind"`
	Why               string  `json:"why"`
}

// askWhichProject makes the one model call for a session.
func (filer *SessionFiler) askWhichProject(ctx context.Context, prompt string, schema json.RawMessage, modelRole string) (sessionFilerVerdict, string, error) {
	bridge, err := filer.Owners.bridge("a model call")
	if err != nil {
		return sessionFilerVerdict{}, "", fmt.Errorf("ask a model which project the chat belongs to: %w", err)
	}
	modelContext, cancel := context.WithTimeout(ctx, modelCallTimeout)
	defer cancel()
	answer, err := bridge.OneShot(modelContext, msg.OneShotRequest{Prompt: prompt, SystemPrompt: sessionFilerSystemPrompt, ModelRole: modelRole,
		Caller: SessionFilerCaller, Schema: schema})
	if err := askOwner("llm-bridge-server, the one-shot router", err); err != nil {
		return sessionFilerVerdict{}, "", fmt.Errorf("ask a model which project the chat belongs to: %w", err)
	}
	if len(answer.Parsed) == 0 {
		return sessionFilerVerdict{}, answer.Model, fmt.Errorf("%w: the model (%s) answered with no structured output", ErrOwnerUnavailable, answer.Model)
	}
	var verdict sessionFilerVerdict
	if err := json.Unmarshal(answer.Parsed, &verdict); err != nil {
		return sessionFilerVerdict{}, answer.Model, fmt.Errorf("%w: the model's (%s) answer does not fit the schema: %v", ErrOwnerUnavailable, answer.Model, err)
	}
	return verdict, answer.Model, nil
}

// filingFromVerdict turns the model's answer into the filing to record. A
// project the model was not shown, a kind that is not one, or odds outside 0
// to 1, is an error: the filer never files under a project that does not exist.
func (filer *SessionFiler) filingFromVerdict(session sessionToFile, verdict sessionFilerVerdict, model string, homes []sessionFilerHome) (SessionFiling, error) {
	filing := SessionFiling{SessionID: session.Session.SessionID, SessionLabel: session.Session.DisplayName, Evidence: session.Evidence,
		Goal: session.Goal, PersonMessageCount: session.MessageCount, ProjectID: strings.TrimSpace(verdict.ProjectID),
		RunnerUpProjectID: strings.TrimSpace(verdict.RunnerUpProjectID), Confidence: verdict.Confidence, ChatKind: verdict.ChatKind,
		Why: strings.TrimSpace(verdict.Why), Model: model, CreatedBy: SessionFilerName, RepoStoreIDs: []int64{}}
	for _, repo := range session.Repos {
		filing.RepoStoreIDs = append(filing.RepoStoreIDs, repo.RepoStoreID)
	}
	if filing.Confidence < 0 || filing.Confidence > 1 {
		return SessionFiling{}, fmt.Errorf("%w: the model (%s) gave odds of %v, which is not between 0 and 1", ErrOwnerUnavailable, model, verdict.Confidence)
	}
	if verdict.NothingToFile {
		filing.ProjectID, filing.RunnerUpProjectID, filing.ChatKind, filing.Confidence, filing.Status = "", "", "", 0, SessionFilingNothingToFile
		return filing, nil
	}
	if !chatKindKnown(filing.ChatKind) {
		return SessionFiling{}, fmt.Errorf("%w: the model (%s) called it a %q chat, which is not a kind it was shown", ErrOwnerUnavailable, model, filing.ChatKind)
	}
	for _, picked := range []string{filing.ProjectID, filing.RunnerUpProjectID} {
		shown := picked == ""
		for _, home := range homes {
			shown = shown || home.Project.ID == picked
		}
		if !shown {
			return SessionFiling{}, fmt.Errorf("%w: the model (%s) picked %q, which is not a project it was shown", ErrOwnerUnavailable, model, picked)
		}
	}
	if filing.RunnerUpProjectID == filing.ProjectID {
		filing.RunnerUpProjectID = ""
	}
	if filing.ProjectID == "" {
		filing.Confidence = 0
		filing.Status = SessionFilingProposed
		return filing, nil
	}
	filing.Status = SessionFilingFiled
	filing.Unsure = filing.Confidence < filer.UnsureBelowConfidence
	return filing, nil
}

// sessionFilerHome is a project a chat can be filed under, as the model is
// shown it.
type sessionFilerHome struct {
	Project Project
	// Area names the areas it sits in, the outermost first; "" for none.
	Area string
	// PartOf names the project it is a part of, when that one takes chats too.
	PartOf string
}

// homesForTheModel lists the live projects that take chats: those in no area,
// then each area's, every project before its own parts and every area's own
// homes before the areas inside it.
func (filer *SessionFiler) homesForTheModel() ([]sessionFilerHome, error) {
	projects, err := filer.Store.Projects(ProjectFilter{})
	if err != nil {
		return nil, err
	}
	live := map[string]bool{}
	for _, project := range projects {
		live[project.ID] = true
	}
	children := map[string][]Project{}
	for _, project := range projects {
		parent := project.ParentID
		if !live[parent] {
			parent = ""
		}
		children[parent] = append(children[parent], project)
	}
	var homes []sessionFilerHome
	var walk func(parentID, area, partOf string)
	walk = func(parentID, area, partOf string) {
		for _, project := range children[parentID] {
			if project.TakesChats {
				homes = append(homes, sessionFilerHome{Project: project, Area: area, PartOf: partOf})
				walk(project.ID, area, project.Name)
			}
		}
		for _, project := range children[parentID] {
			if !project.TakesChats {
				inside := project.Name
				if area != "" {
					inside = area + " › " + project.Name
				}
				walk(project.ID, inside, "")
			}
		}
	}
	walk("", "", "")
	return homes, nil
}

// repoName reads a repo's name from repo-store once a pass. A repo repo-store
// no longer has is named by its id, so the model still sees that it was changed.
func (filer *SessionFiler) repoName(ctx context.Context, repoStoreID int64, repoNames map[int64]string) (string, error) {
	if name, known := repoNames[repoStoreID]; known {
		return name, nil
	}
	name, err := filer.Owners.RepoName(ctx, repoStoreID)
	if errors.Is(err, ErrNotFound) {
		name, err = fmt.Sprintf("a repo repo-store no longer has (id %d)", repoStoreID), nil
	}
	if err != nil {
		return "", err
	}
	repoNames[repoStoreID] = name
	return name, nil
}

// Run does one filing pass. One pass runs at a time; a second is a conflict.
func (filer *SessionFiler) Run(ctx context.Context, request SessionFilerRunRequest) (SessionFilerReport, error) {
	if filer.ModelRole == "" {
		return SessionFilerReport{}, fmt.Errorf("%w: no model role is set for the session filer (projects.session_filer.model_role)", ErrInvalid)
	}
	if request.SinceDays < 0 || request.SinceDays > MaximumSessionFilerWindowDays {
		return SessionFilerReport{}, fmt.Errorf("%w: since_days must be from 1 to %d", ErrInvalid, MaximumSessionFilerWindowDays)
	}
	if request.Limit < 0 {
		return SessionFilerReport{}, fmt.Errorf("%w: limit must be a positive whole number", ErrInvalid)
	}
	if request.JudgedBefore < 0 {
		return SessionFilerReport{}, fmt.Errorf("%w: judged_before must be a time in unix seconds", ErrInvalid)
	}
	if !filer.running.TryLock() {
		return SessionFilerReport{}, fmt.Errorf("%w: a filing pass is already running", ErrConflict)
	}
	defer filer.running.Unlock()

	now := filer.Owners.now()
	since := now.Add(-filer.Window)
	if request.SinceDays > 0 {
		since = now.AddDate(0, 0, -request.SinceDays)
	}
	limit := filer.SessionsPerPass
	if request.Limit > 0 {
		limit = request.Limit
	}
	report := SessionFilerReport{Since: since.Unix(), AlreadyJudged: map[string]int{}, Skipped: map[string]int{}, Judged: []SessionFiling{}, Failed: []SessionFilerFailure{}}

	chats, err := filer.Owners.chatSessionsChangedSince(ctx, since)
	if err != nil {
		return report, err
	}
	report.ChatSessions = len(chats)
	sessionLinks, err := filer.Store.Links(LinkFilter{EntityType: EntitySession})
	if err != nil {
		return report, err
	}
	filedByOthers := map[string]bool{}
	for _, link := range sessionLinks {
		if link.CreatedBy != SessionFilerName {
			filedByOthers[link.EntityRef] = true
		}
	}
	latest, err := filer.Store.LatestSessionFilings()
	if err != nil {
		return report, err
	}
	personMessageCounts, err := filer.Store.PersonMessageCounts(ctx, time.Time{}, time.Time{})
	if err != nil {
		return report, err
	}
	repeatingOneMessage, err := filer.Store.ChatsRepeatingOneMessage()
	if err != nil {
		return report, err
	}
	briefs, err := filer.Owners.sessionBriefsChangedSince(ctx, since)
	if err != nil {
		return report, err
	}
	homes, err := filer.homesForTheModel()
	if err != nil {
		return report, err
	}
	if len(homes) == 0 {
		return report, fmt.Errorf("%w: there is no project that takes chats, so no chat can be filed", ErrInvalid)
	}
	var newestProjectCreatedAt int64
	for _, home := range homes {
		newestProjectCreatedAt = max(newestProjectCreatedAt, home.Project.CreatedAt)
	}

	// The sessions to look at: the chats changed in the window, then, from
	// any time, the ones whose proposal still waits and may fit a project
	// made since.
	sessionIDs := make([]string, 0, len(chats))
	inWindow := map[string]bool{}
	for _, chat := range chats {
		sessionIDs = append(sessionIDs, chat.SessionID)
		inWindow[chat.SessionID] = true
		if filedByOthers[chat.SessionID] {
			report.FiledByOthers++
		}
	}
	var waitingOnANewProject []string
	for sessionID, filing := range latest {
		if !inWindow[sessionID] && filing.Status == SessionFilingProposed && filing.CreatedAt < newestProjectCreatedAt {
			waitingOnANewProject = append(waitingOnANewProject, sessionID)
		}
	}
	sort.Strings(waitingOnANewProject)
	sessionIDs = append(sessionIDs, waitingOnANewProject...)

	bridge, err := filer.Owners.bridge("the sessions to file")
	if err != nil {
		return report, err
	}
	// Which of them need judging: never judged, or due to be judged again.
	var toJudge []sessionToFile
	earliestCreated := now
	for index, sessionID := range sessionIDs {
		if len(toJudge) == limit {
			report.Remaining = len(sessionIDs) - index
			break
		}
		brief, hasBrief := briefs[sessionID]
		filing, judged := latest[sessionID]
		messageCount := personMessageCounts[sessionID]
		// A person's word on a chat stands, however old it is.
		decided := filing.Status == SessionFilingAccepted || filing.Status == SessionFilingDismissed
		// The first chats of a test run were filed before there were enough of
		// them to show what they are.
		filedATest := repeatingOneMessage[sessionID] > 0 && (filing.Status == SessionFilingFiled || filing.Status == SessionFilingProposed)
		judgeWhatever := judged && !decided && (filing.CreatedAt < request.JudgedBefore || filedATest)
		if judged && !judgeWhatever && !judgedAgain(filing, brief, hasBrief, messageCount, newestProjectCreatedAt) {
			report.AlreadyJudged[filing.Status]++
			continue
		}
		record, err := bridge.Session(ctx, sessionID)
		if err := askOwner("llm-bridge-server, session "+sessionID, err); err != nil {
			report.Failed = append(report.Failed, SessionFilerFailure{SessionID: sessionID, Error: fmt.Sprintf("read the session: %v", err)})
			continue
		}
		// An old row keeps its id in another column; the id this pass files
		// by is the one the bridge listed it under.
		record.SessionID = sessionID
		if reason := sessionFilerSkipReason(record); reason != "" {
			report.Skipped[reason]++
			continue
		}
		if !hasBrief {
			// The brief may be older than the window while the session
			// changed inside it.
			brief, err = bridge.SessionBrief(ctx, sessionID)
			if err := askOwner("llm-bridge-server, the brief of session "+sessionID, err); err != nil {
				report.Failed = append(report.Failed, SessionFilerFailure{SessionID: sessionID, Error: fmt.Sprintf("read the brief: %v", err)})
				continue
			}
			hasBrief = brief.Brief != nil
			if judged && !judgeWhatever && !judgedAgain(filing, brief, hasBrief, messageCount, newestProjectCreatedAt) {
				report.AlreadyJudged[filing.Status]++
				continue
			}
		}
		if !hasBrief && now.Sub(record.UpdatedAt) < filer.QuietBeforeFilingWithoutABrief {
			report.WaitingForABrief++
			continue
		}
		session := sessionToFile{Session: record, Evidence: SessionFilingEvidenceNone, OtherChatsWithItsOnlyMessage: repeatingOneMessage[sessionID]}
		if hasBrief {
			session.Evidence, session.Goal, session.CurrentStep = SessionFilingEvidenceBrief, brief.Brief.OverallGoal, brief.Brief.CurrentStep
		}
		if messageCount > 0 {
			responses, err := filer.Store.PersonResponses(PersonResponseFilter{SessionID: sessionID})
			if err != nil {
				return report, err
			}
			session.Messages, session.MessageCount = messagesForTheFiler(responses), int64(len(responses))
			session.Evidence = SessionFilingEvidenceMessages
			if hasBrief {
				session.Evidence = SessionFilingEvidenceMessagesAndBrief
			}
		}
		if record.CreatedAt.Before(earliestCreated) {
			earliestCreated = record.CreatedAt
		}
		toJudge = append(toJudge, session)
	}
	if len(toJudge) == 0 {
		return report, nil
	}

	// A session cannot have moved a ref before it was created.
	sessionRepos, err := filer.Owners.sessionReposSince(ctx, earliestCreated)
	if err != nil {
		return report, err
	}
	repoNames := map[int64]string{}
	for index := range toJudge {
		toJudge[index].Repos = sessionRepos[toJudge[index].Session.SessionID]
		for _, repo := range toJudge[index].Repos {
			if _, err := filer.repoName(ctx, repo.RepoStoreID, repoNames); err != nil {
				return report, err
			}
		}
	}
	schema, err := sessionFilerOutputSchema(homes)
	if err != nil {
		return report, err
	}

	type outcome struct {
		filing SessionFiling
		err    error
	}
	outcomes := make([]outcome, len(toJudge))
	var workers sync.WaitGroup
	slots := make(chan struct{}, sessionFilerConcurrentModelCalls)
	for index := range toJudge {
		workers.Add(1)
		go func(index int) {
			defer workers.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			outcomes[index].filing, outcomes[index].err = filer.judge(ctx, toJudge[index], homes, repoNames, schema)
		}(index)
	}
	workers.Wait()
	for index, result := range outcomes {
		if result.err != nil {
			report.Failed = append(report.Failed, SessionFilerFailure{SessionID: toJudge[index].Session.SessionID, Error: result.err.Error()})
			continue
		}
		report.Judged = append(report.Judged, result.filing)
	}
	return report, nil
}

// judge decides one session and records the filing.
func (filer *SessionFiler) judge(ctx context.Context, session sessionToFile, homes []sessionFilerHome, repoNames map[int64]string, schema json.RawMessage) (SessionFiling, error) {
	if session.Evidence == SessionFilingEvidenceNone {
		return filer.Store.RecordSessionFiling(SessionFiling{SessionID: session.Session.SessionID, SessionLabel: session.Session.DisplayName, Evidence: SessionFilingEvidenceNone,
			Status: SessionFilingNothingToFile, Why: "No person wrote in it and it has no brief.", CreatedBy: SessionFilerName})
	}
	if session.OtherChatsWithItsOnlyMessage > 0 {
		return filer.Store.RecordSessionFiling(SessionFiling{SessionID: session.Session.SessionID, SessionLabel: session.Session.DisplayName, Evidence: session.Evidence,
			Goal: session.Goal, PersonMessageCount: session.MessageCount, Status: SessionFilingNothingToFile, CreatedBy: SessionFilerName,
			Why: fmt.Sprintf("A test: its only message is also the only message of %d other chats from the same two days.", session.OtherChatsWithItsOnlyMessage)})
	}
	if err := ctx.Err(); err != nil {
		return SessionFiling{}, err
	}
	verdict, model, err := filer.askWhichProject(ctx, sessionFilerPrompt(homes, session, repoNames), schema, filer.ModelRole)
	if err != nil {
		return SessionFiling{}, err
	}
	filing, err := filer.filingFromVerdict(session, verdict, model, homes)
	if err != nil {
		return SessionFiling{}, err
	}
	return filer.Store.RecordSessionFiling(filing)
}

func (handlers *Handlers) RunSessionFiler(writer http.ResponseWriter, request *http.Request) {
	fields, err := decodeFields(request, "since_days", "limit", "judged_before")
	if err != nil {
		writeError(writer, err)
		return
	}
	var run SessionFilerRunRequest
	for name, target := range map[string]*int{"since_days": &run.SinceDays, "limit": &run.Limit} {
		raw, present := fields[name]
		if !present {
			continue
		}
		if err := json.Unmarshal(raw, target); err != nil || *target < 1 {
			writeError(writer, fmt.Errorf("%w: %s must be a positive whole number", ErrInvalid, name))
			return
		}
	}
	if raw, present := fields["judged_before"]; present {
		if err := json.Unmarshal(raw, &run.JudgedBefore); err != nil || run.JudgedBefore < 1 {
			writeError(writer, fmt.Errorf("%w: judged_before must be a time in unix seconds", ErrInvalid))
			return
		}
	}
	if handlers.SessionFiler == nil {
		writeError(writer, fmt.Errorf("%w: this service runs no session filer", ErrInvalid))
		return
	}
	report, err := handlers.SessionFiler.Run(request.Context(), run)
	if err != nil {
		writeError(writer, err)
		return
	}
	// A pass that could not judge some session answers 502 with the whole
	// report, so the job that runs it shows the failure; what it did file
	// stays filed, and the next pass tries the rest again.
	status := http.StatusOK
	if len(report.Failed) > 0 {
		status = http.StatusBadGateway
	}
	writeJSON(writer, status, report)
}
