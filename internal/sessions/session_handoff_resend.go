package sessions

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	sessionlogstore "github.com/kayushkin/llm-bridge-server/internal/sessionlog/store"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/messagesender"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/sessionanswer"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// A message the provider refused to answer for a usage limit can be sent
// again once the session runs on something else. It goes as a bridge report,
// which chat clients fold: the chat shows the person's words once, where they
// wrote them, and the report's own copy pairs with the harness's telemetry
// like any other message.

// usageLimitRefusing is the limit the provider refused the session's last
// turn for, nil when it did not.
func usageLimitRefusing(session *store.Session) *msg.StatusRateLimit {
	if session.State != string(msg.SessionError) || session.Status == nil || session.Status.RateLimit == nil ||
		session.Status.RateLimit.Status != msg.RateLimitRejected {
		return nil
	}
	return session.Status.RateLimit
}

// describeUsageLimit names a limit in words: "seven day limit".
func describeUsageLimit(limit msg.StatusRateLimit) string {
	switch limit.LimitType {
	case "":
		return "usage limit"
	case msg.RateLimitTypeCreditsRequired:
		return "limit without usage credits"
	}
	return strings.ReplaceAll(limit.LimitType, "_", " ") + " limit"
}

// unansweredMessage is the session's last message, whose turn was refused.
type unansweredMessage struct {
	message sessionlogstore.SessionUserMessage
	// toolCalls is how many the session made after it, before the refusal.
	toolCalls int
	limit     msg.StatusRateLimit
}

// messageRefusedForUsageLimit is the message that waits on an answer, nil
// when the provider refused no turn or the session has no message.
func (s *Service) messageRefusedForUsageLimit(session *store.Session) (*unansweredMessage, error) {
	limit := usageLimitRefusing(session)
	if limit == nil {
		return nil, nil //nolint:nilnil // No refusal means no such message.
	}
	return s.lastMessageRefusedFor(session.SessionID, *limit)
}

// lastMessageRefusedFor passes over the reports earlier handoffs sent, each a
// copy of the message before it: one that was refused too is sent again as
// the person wrote it, not as a report of a report.
func (s *Service) lastMessageRefusedFor(sessionID string, limit msg.StatusRateLimit) (*unansweredMessage, error) {
	var beforeEventID int64
	for {
		messages, err := s.Harness.SessionEvents().NewestUserMessagesOfSession(sessionID, beforeEventID, carriedMessagesReadAtOnce)
		if err != nil {
			return nil, fmt.Errorf("read the last message of %s: %w", sessionID, err)
		}
		if len(messages) == 0 {
			return nil, nil //nolint:nilnil // No message, nothing to send again.
		}
		for _, message := range slices.Backward(messages) {
			if isBridgeReportOfKind(textOfUserMessage(message.Text, message.Blocks), msg.BridgeReportKindHandoff) {
				continue
			}
			toolCalls, err := s.Harness.SessionEvents().CountToolCallsAfter(sessionID, message.EventID)
			if err != nil {
				return nil, fmt.Errorf("count the tool calls of %s: %w", sessionID, err)
			}
			return &unansweredMessage{message: message, toolCalls: toolCalls, limit: limit}, nil
		}
		beforeEventID = messages[0].EventID
	}
}

// sendAgainAfterHandoff sends the message to what the session runs on now.
// Caller holds the session's delivery lock.
func (s *Service) sendAgainAfterHandoff(ctx context.Context, session *store.Session, unanswered unansweredMessage, from, to msg.SessionRunsOn) sessionanswer.Answer {
	report := handoffReport(unanswered, from, to)
	var attachments []msg.ContentBlock
	for _, block := range unanswered.message.Blocks {
		if block.Text == nil {
			attachments = append(attachments, block)
		}
	}
	request := SendMessageRequest{Message: report}
	if len(attachments) > 0 {
		request = SendMessageRequest{Blocks: append([]msg.ContentBlock{{Type: msg.BlockText, Text: &msg.TextBlock{Text: report}}}, attachments...)}
	}
	// No sender: the server sends it, and the person's own copy names them.
	return s.sendUnderDeliveryLock(ctx, session.SessionID, request, messagesender.SenderIDs{})
}

// handoffReport is the message as the harness reads it: what happened to it,
// how much of it was done, and its words.
func handoffReport(unanswered unansweredMessage, from, to msg.SessionRunsOn) string {
	var report strings.Builder
	limit := describeUsageLimit(unanswered.limit)
	if unanswered.toolCalls == 0 {
		fmt.Fprintf(&report, "[llm-bridge] The message below got no answer from %s, which had reached its %s. The chat now runs on %s, so answer it now, as you would have then.\n\n",
			describeRunsOn(from), limit, describeRunsOn(to))
	} else {
		fmt.Fprintf(&report, "[llm-bridge] The message below was still being worked on when %s reached its %s, after %s. The chat now runs on %s, so finish the work. Part of it is done: check the real state of anything it could have changed before you do it again, and do not repeat what is finished.\n\n",
			describeRunsOn(from), limit, countOf(unanswered.toolCalls, "tool call"), describeRunsOn(to))
	}
	fmt.Fprintf(&report, "The message, sent at %s:\n\n", unanswered.message.RecordedAt.UTC().Format(time.RFC3339))
	report.WriteString(textOfUserMessage(unanswered.message.Text, unanswered.message.Blocks))
	return msg.WrapBridgeReport(msg.BridgeReportKindHandoff, report.String())
}

func countOf(count int, noun string) string {
	if count == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", count, noun)
}
