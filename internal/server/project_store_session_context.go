package server

// project-store as the session core reads it: filing a chat from its first
// message, and the project context each start of a chat is given.

import (
	"context"
	"fmt"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/sessions"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/projects"
)

// projectFilingAndContext is project-store's handlers, nil until
// EnableProjects, or when it runs no filer or no recorder.
func (s *Server) projectFilingAndContext() sessions.ProjectFilingAndContext {
	handlers := s.projectStore.Load()
	if handlers == nil || handlers.SessionFiler == nil || handlers.PersonResponses == nil {
		return nil
	}
	return projectStoreSessionContext{handlers: handlers}
}

type projectStoreSessionContext struct {
	handlers *projects.Handlers
}

func (projectStore projectStoreSessionContext) FileSessionFromFirstMessage(ctx context.Context, sessionID, firstMessage string, writtenByAnotherSession bool) (string, error) {
	outcome, err := projectStore.handlers.SessionFiler.FileSessionFromFirstMessage(ctx, sessionID, firstMessage, writtenByAnotherSession)
	if err != nil {
		return "", err
	}
	if outcome.Filing == nil {
		return "not filed: " + outcome.Skipped, nil
	}
	filing := outcome.Filing
	switch filing.Status {
	case projects.SessionFilingFiled:
		return fmt.Sprintf("filed under %s at odds %.2f by %s (%s): %s", filing.ProjectID, filing.Confidence, filing.Model, filing.ID, filing.Why), nil
	case projects.SessionFilingProposed:
		return fmt.Sprintf("not filed: %s found no project that covers it, so a person decides (%s): %s", filing.Model, filing.ID, filing.Why), nil
	}
	return fmt.Sprintf("not filed: %s judged it %s (%s): %s", filing.Model, filing.Status, filing.ID, filing.Why), nil
}

func (projectStore projectStoreSessionContext) ProjectContextForSession(sessionID, principalID string) (sessions.ProjectContextSection, error) {
	projectContext, err := projectStore.handlers.PersonResponses.ContextForSession(sessionID, principalID)
	if err != nil {
		return sessions.ProjectContextSection{}, err
	}
	var parts []string
	for _, share := range projectContext.Projects {
		parts = append(parts, fmt.Sprintf("%s, %d messages from %d chats, %d older left out", share.ProjectID, share.Messages, share.Chats, share.LeftOut))
	}
	return sessions.ProjectContextSection{Text: projectContext.Text,
		Description: fmt.Sprintf("%d characters: %s", len([]rune(projectContext.Text)), strings.Join(parts, "; "))}, nil
}
