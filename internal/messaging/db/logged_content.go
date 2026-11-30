package db

import "github.com/kayushkin/llm-bridge-server/internal/messaging/matrix"

// LoggedContentOf picks what the log keeps of a message's content: an edit's
// m.new_content when it has one (the top level is a "* new text" fallback),
// else the content itself. The reply is always the top level's, and so is
// ReplacesEventID.
func LoggedContentOf(facts matrix.MessageContentFacts) matrix.MessageContentFacts {
	if facts.NewContent == nil {
		return facts
	}
	logged := *facts.NewContent
	logged.MsgType = facts.MsgType
	logged.ReplyToEventID = facts.ReplyToEventID
	logged.ReplacesEventID = facts.ReplacesEventID
	logged.NewContent = nil
	return logged
}
