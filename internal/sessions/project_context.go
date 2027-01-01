package sessions

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/sessions/messagesender"
	"github.com/kayushkin/llm-bridge-server/internal/store"
)

// A chat's project: project-store files a chat under one from its first
// message, before the chat's harness first starts, and every start of its
// harness puts the project's context in its system prompt: what the person it
// runs as wrote in the project's other chats. So the first reply already has
// it, and a chat filed later has it from its next start.

// ProjectFilingAndContext is project-store as the session core reads it.
type ProjectFilingAndContext interface {
	// FileSessionFromFirstMessage files a chat from its first message,
	// within ctx, and answers in a sentence what it did, for the log.
	FileSessionFromFirstMessage(ctx context.Context, sessionID, firstMessage string, writtenByAnotherSession bool) (string, error)
	// ProjectContextForSession is the section a chat's system prompt gets,
	// with a sentence saying what is in it; an empty section for none.
	ProjectContextForSession(sessionID, principalID string) (ProjectContextSection, error)
}

// ProjectContextSection is one chat's project context.
type ProjectContextSection struct {
	Text        string
	Description string
}

// firstMessageFilingTimeout bounds how long a first message waits for its
// chat to be filed, as firstMessagePlacementTimeout bounds its placement; the
// two run at once.
const firstMessageFilingTimeout = 12 * time.Second

// startFirstMessageFiling starts filing the chat from this message when it is
// the session's first, and answers a function that waits until the filing
// ends. A filing that fails is logged and the chat starts unfiled: the
// session filer files it once its brief is written.
func (s *Service) startFirstMessageFiling(ctx context.Context, sess *store.Session, req SendMessageRequest, sender messagesender.SenderIDs) func() {
	nothingToWaitFor := func() {}
	if s.ProjectFilingAndContext == nil {
		return nothingToWaitFor
	}
	projects := s.ProjectFilingAndContext()
	if projects == nil {
		return nothingToWaitFor
	}
	earlier, err := s.Harness.SessionEvents().FirstUserMessage(sess.SessionID)
	if err != nil {
		log.Printf("[project-filing] ERROR session %s: could not tell whether this is its first message, so it is not filed from it: %v", sess.SessionID, err)
		return nothingToWaitFor
	}
	text := firstMessageText(req)
	if earlier != "" || strings.TrimSpace(text) == "" {
		return nothingToWaitFor
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		filingContext, cancel := context.WithTimeout(ctx, firstMessageFilingTimeout)
		defer cancel()
		started := time.Now()
		outcome, err := projects.FileSessionFromFirstMessage(filingContext, sess.SessionID, text, sender.SessionID != "")
		if err != nil {
			log.Printf("[project-filing] ERROR session %s starts unfiled after %s: %v", sess.SessionID, time.Since(started).Round(time.Millisecond), err)
			return
		}
		log.Printf("[project-filing] session %s, from its first message in %s: %s", sess.SessionID, time.Since(started).Round(time.Millisecond), outcome)
	}()
	return func() { <-done }
}

// projectContextOfSession is the project context the session's system prompt
// gets, "" for none. A context that cannot be read is logged and the session
// starts without it, as without its host prompt.
func (s *Service) projectContextOfSession(sess *store.Session) string {
	if s.ProjectFilingAndContext == nil {
		return ""
	}
	projects := s.ProjectFilingAndContext()
	if projects == nil {
		return ""
	}
	section, err := projects.ProjectContextForSession(sess.SessionID, sess.PrincipalID)
	if err != nil {
		log.Printf("[context] ERROR session %s starts WITHOUT its project context: %v", sess.SessionID, err)
		return ""
	}
	if section.Text != "" {
		log.Printf("[context] session %s starts with its project context: %s", sess.SessionID, section.Description)
	}
	return section.Text
}

// withProjectContext puts the project context after the rest of the prompt.
// The section carries its own heading.
func withProjectContext(prompt, section string) string {
	if section == "" {
		return prompt
	}
	if prompt == "" {
		return section
	}
	return prompt + "\n\n" + section
}
