package projects

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Filing a chat from its first message. llm-bridge-server asks for it when a
// chat's first message arrives, before the chat's harness first starts, so
// the context of the project it is filed under is in the prompt of its first
// reply. The passes file a chat only once its first turn has ended and its
// brief is written, which is too late for that; they judge it again then,
// from the brief, and a filing they make under another project replaces
// this one (RecordSessionFiling).

// FirstMessageFilingMaximumCharacters is how much of the first message the
// model is shown.
const FirstMessageFilingMaximumCharacters = 8000

// FirstMessageFiling is what filing a chat from its first message did:
// Filing is the filing recorded, nil when it was skipped, and Skipped says
// why it was.
type FirstMessageFiling struct {
	Filing  *SessionFiling
	Skipped string
}

// FileSessionFromFirstMessage files one chat from its first message, unless
// no model role is set for it, the chat is filed or judged already, or it is
// not a chat the filer files. The caller bounds how long it may take with
// ctx. writtenByAnotherSession says an agent wrote the message to start the
// chat, so it is no message of the person's.
func (filer *SessionFiler) FileSessionFromFirstMessage(ctx context.Context, sessionID, firstMessage string, writtenByAnotherSession bool) (FirstMessageFiling, error) {
	modelRole := ""
	if filer.FirstMessageModelRole != nil {
		modelRole = filer.FirstMessageModelRole()
	}
	if modelRole == "" {
		return FirstMessageFiling{Skipped: "no model role is set for filing a chat from its first message (projects.first_message_filer.model_role)"}, nil
	}
	if strings.TrimSpace(firstMessage) == "" {
		return FirstMessageFiling{Skipped: "the first message is empty"}, nil
	}
	links, err := filer.Store.Links(LinkFilter{EntityType: EntitySession, EntityRef: sessionID})
	if err != nil {
		return FirstMessageFiling{}, err
	}
	if len(links) > 0 {
		return FirstMessageFiling{Skipped: "the chat is filed already, under " + links[0].ProjectID}, nil
	}
	judged, err := filer.Store.SessionFilings(SessionFilingFilter{SessionID: sessionID, Limit: 1})
	if err != nil {
		return FirstMessageFiling{}, err
	}
	if len(judged) > 0 {
		return FirstMessageFiling{Skipped: "the chat was judged already, as " + judged[0].ID}, nil
	}
	bridge, err := filer.Owners.bridge("the session to file")
	if err != nil {
		return FirstMessageFiling{}, err
	}
	record, err := bridge.Session(ctx, sessionID)
	if err := askOwner("llm-bridge-server, session "+sessionID, err); err != nil {
		return FirstMessageFiling{}, err
	}
	record.SessionID = sessionID
	if reason := sessionFilerSkipReason(record); reason != "" {
		return FirstMessageFiling{Skipped: reason}, nil
	}
	homes, err := filer.homesForTheModel()
	if err != nil {
		return FirstMessageFiling{}, err
	}
	if len(homes) == 0 {
		return FirstMessageFiling{Skipped: "there is no project that takes chats"}, nil
	}
	session := sessionToFile{Session: record, Evidence: SessionFilingEvidenceFirstMessage, MessageCount: 1,
		Messages: []string{firstCharacters(firstMessage, FirstMessageFilingMaximumCharacters)}}
	if writtenByAnotherSession {
		session.MessageCount = 0
	}
	schema, err := sessionFilerOutputSchema(homes)
	if err != nil {
		return FirstMessageFiling{}, err
	}
	verdict, model, err := filer.askWhichProject(ctx, sessionFilerPrompt(homes, session, nil), schema, modelRole)
	if err != nil {
		return FirstMessageFiling{}, err
	}
	filing, err := filer.filingFromVerdict(session, verdict, model, homes)
	if err != nil {
		return FirstMessageFiling{}, err
	}
	recorded, err := filer.Store.RecordSessionFiling(filing)
	if err != nil {
		return FirstMessageFiling{}, fmt.Errorf("record the filing of %s from its first message: %w", sessionID, err)
	}
	return FirstMessageFiling{Filing: &recorded}, nil
}

// firstCharacters is the text cut to at most limit characters, never inside
// one.
func firstCharacters(text string, limit int) string {
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	return string([]rune(text)[:limit])
}
