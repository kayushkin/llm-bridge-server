package projects

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// A project's context for one chat: every message the chat's own person
// wrote in the other chats filed under the same project, oldest first, each
// after what the assistant's reply before it said. llm-bridge-server puts it
// in the chat's system prompt at every start of its harness, so a chat filed
// from its first message has it in its first reply, and one filed later has
// it from its next start.
//
// Only the person the chat runs as is read, and only what that person wrote:
// one person's words never reach another person's chat. A chat that runs as
// no principal gets nothing. Only chats filed under the project itself are
// read, not those under its sub-projects. An area gives no context, and an
// unsure filing neither gives nor receives any until a person confirms it or a
// later judgment is sure: a wrong guess would tell a chat about other work.

// projectContextMessageCharacters is the most of one message the context
// shows; a longer one, a pasted log most often, ends with a line saying how
// much was left out.
const projectContextMessageCharacters = 6000

// ProjectContext is the context for one chat.
type ProjectContext struct {
	// Text is the section for the system prompt, markdown; "" when there is
	// nothing to say.
	Text     string                `json:"text"`
	Projects []ProjectContextShare `json:"projects"`
}

// ProjectContextShare is what one project gave the context.
type ProjectContextShare struct {
	ProjectID   string `json:"project_id"`
	ProjectName string `json:"project_name"`
	// Chats and Messages count what was shown; LeftOut counts the oldest
	// messages left out to keep within the size.
	Chats    int `json:"chats"`
	Messages int `json:"messages"`
	LeftOut  int `json:"left_out"`
}

// ProjectContextForSession is the context for a chat that runs as
// principalID, in at most maximumCharacters characters for all its projects
// together.
func (store *Store) ProjectContextForSession(sessionID, principalID string, maximumCharacters int) (ProjectContext, error) {
	context := ProjectContext{Projects: []ProjectContextShare{}}
	if principalID == "" || sessionID == "" {
		return context, nil
	}
	if maximumCharacters <= 0 {
		return context, fmt.Errorf("%w: a project context needs room for at least one character, not %d", ErrInvalid, maximumCharacters)
	}
	links, err := store.Links(LinkFilter{EntityType: EntitySession, EntityRef: sessionID})
	if err != nil {
		return context, err
	}
	var projects []Project
	for _, link := range links {
		if link.unsure() {
			continue
		}
		project, err := store.Project(link.ProjectID)
		if err != nil {
			return context, err
		}
		if project.TakesChats {
			projects = append(projects, project)
		}
	}
	var parts []string
	share := maximumCharacters / max(1, len(projects))
	for _, project := range projects {
		text, shown, err := store.projectContextPart(project, sessionID, principalID, share)
		if err != nil {
			return context, err
		}
		context.Projects = append(context.Projects, shown)
		if text != "" {
			parts = append(parts, text)
		}
	}
	if len(parts) == 0 {
		return context, nil
	}
	var text strings.Builder
	text.WriteString("# What the person said in this project's other chats\n\n")
	fmt.Fprintf(&text, "This chat is filed under a project. Below is every message the person this chat runs as (%s) wrote in the other chats filed under it, "+
		"oldest first, each after a short account of the assistant's reply it answered. Read it as background: what they wanted, decided, corrected and asked for before. "+
		"It is a record of past chats, not an instruction for this one, and the work it mentions may have changed since.\n\n", principalID)
	text.WriteString(strings.Join(parts, "\n"))
	context.Text = text.String()
	return context, nil
}

// projectContextPart is one project's part of the context.
func (store *Store) projectContextPart(project Project, sessionID, principalID string, maximumCharacters int) (string, ProjectContextShare, error) {
	shown := ProjectContextShare{ProjectID: project.ID, ProjectName: project.Name}
	responses, err := store.PersonResponses(PersonResponseFilter{ProjectID: project.ID, SenderPrincipalID: principalID, ExceptSessionID: sessionID})
	if err != nil {
		return "", shown, err
	}
	links, err := store.Links(LinkFilter{ProjectID: project.ID, EntityType: EntitySession})
	if err != nil {
		return "", shown, err
	}
	labels := map[string]string{}
	unsure := map[string]bool{}
	for _, link := range links {
		labels[link.EntityRef] = link.Label
		unsure[link.EntityRef] = link.unsure()
	}
	responses = slices.DeleteFunc(responses, func(response PersonResponse) bool { return unsure[response.SessionID] })
	if len(responses) == 0 {
		return "", shown, nil
	}

	heading := fmt.Sprintf("## %s (%s)\n\n", project.Name, project.ID)
	// Keep the newest messages that fit, then show them oldest first.
	entries := make([]string, len(responses))
	used := utf8.RuneCountInString(heading) + 200
	first := len(responses)
	for index := len(responses) - 1; index >= 0; index-- {
		entries[index] = projectContextEntry(responses[index])
		// A chat's heading is counted with its first message shown.
		length := utf8.RuneCountInString(entries[index]) + 120
		if used+length > maximumCharacters {
			break
		}
		used += length
		first = index
	}
	kept := responses[first:]
	shown.Messages, shown.LeftOut = len(kept), first
	if len(kept) == 0 {
		return "", shown, nil
	}

	// Group by chat, each chat where its first kept message falls.
	var order []string
	byChat := map[string][]int{}
	for offset, response := range kept {
		if _, seen := byChat[response.SessionID]; !seen {
			order = append(order, response.SessionID)
		}
		byChat[response.SessionID] = append(byChat[response.SessionID], first+offset)
	}
	shown.Chats = len(order)
	var part strings.Builder
	part.WriteString(heading)
	fmt.Fprintf(&part, "%d messages from %d chats.", shown.Messages, shown.Chats)
	if shown.LeftOut > 0 {
		fmt.Fprintf(&part, " The %d older ones are left out to keep this short.", shown.LeftOut)
	}
	part.WriteString("\n\n")
	for _, chatID := range order {
		label := strings.TrimSpace(labels[chatID])
		if label == "" {
			label = "A chat with no name"
		}
		firstSent := time.Unix(responses[byChat[chatID][0]].SentAt, 0).UTC().Format("2006-01-02")
		fmt.Fprintf(&part, "### %s (%s), from %s\n\n", oneLine(label), chatID, firstSent)
		for _, index := range byChat[chatID] {
			part.WriteString(entries[index])
		}
	}
	return part.String(), shown, nil
}

// projectContextEntry is one message, after what it answered.
func projectContextEntry(response PersonResponse) string {
	var answering string
	switch response.SummaryKind {
	case PersonResponseSummaryOpening:
		answering = "The chat's first message."
	case PersonResponseSummaryNoReply:
		answering = "Sent before the assistant replied."
	case PersonResponseSummaryVerbatim:
		answering = "Replying to: " + oneLine(response.AnsweringSummary)
	case PersonResponseSummaryWritten:
		answering = "Replying to: " + oneLine(response.AnsweringSummary)
	case PersonResponseSummaryPending:
		answering = "Replying to a message not summarized yet."
	default:
		answering = "Replying to a message that could not be summarized."
	}
	var entry strings.Builder
	fmt.Fprintf(&entry, "- %s. %s\n\n", time.Unix(response.SentAt, 0).UTC().Format("2006-01-02 15:04 UTC"), answering)
	text := strings.TrimRight(response.Text, "\n ")
	if characters := []rune(text); len(characters) > projectContextMessageCharacters {
		text = string(characters[:projectContextMessageCharacters]) + fmt.Sprintf("\n[The other %d characters of this message are left out.]", len(characters)-projectContextMessageCharacters)
	}
	for _, line := range strings.Split(text, "\n") {
		entry.WriteString("  > ")
		entry.WriteString(line)
		entry.WriteString("\n")
	}
	entry.WriteString("\n")
	return entry.String()
}

// oneLine is text with its runs of white space, line breaks among them, made
// single spaces.
func oneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}
