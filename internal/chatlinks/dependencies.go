package chatlinks

import (
	"context"
	"errors"
	"sync"

	"github.com/kayushkin/llm-bridge-server/internal/agents/models/modelrouting"
	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/references"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/messagesender"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/sessionanswer"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// ErrChatPrincipalDoesNotQualify is what ChatPrincipal answers for a principal
// that is not what was asked for: one principal-store does not have, a
// disabled one, one that is not a person, or one on the other side of the
// administrator flag. Any other error means principal-store could not say.
var ErrChatPrincipalDoesNotQualify = errors.New("the principal is not an active person of the role asked for")

// Dependencies is what this package's code reads from the server that composes it.
type Dependencies struct {
	Harness       *harness.Manager
	OneShotRouter func() *modelrouting.Router
	// ChatPrincipal answers the display name of an active person: with true,
	// one principal-store marks an administrator, and with false, one it
	// does not. Anyone else is ErrChatPrincipalDoesNotQualify.
	ChatPrincipal     func(ctx context.Context, principalID string, administrator bool) (string, error)
	BroadcastEvent    func(*msg.Event) (int64, error)
	ChatLinks         *ChatLinks
	ReferenceResolver func() *references.Resolver
	Settings          *servicesettings.Registry
	Store             *store.Store
	Sessions          SessionMessenger
}

// SessionMessenger is what this package calls on the server that composes it.
type SessionMessenger interface {
	SendAccountAgentMessage(context.Context, string, msg.SendMessageRequest, messagesender.SenderIDs) sessionanswer.Answer
	CreateSessionFromThisServer(context.Context, msg.CreateSessionRequest) (*store.Session, sessionanswer.Answer)
	SendMessageFromThisServer(ctx context.Context, sessionID string, req msg.SendMessageRequest, sender messagesender.SenderIDs) sessionanswer.Answer
}

// Service is the package's state and what it was built with.
type Service struct {
	running sync.Map
	Dependencies
}
