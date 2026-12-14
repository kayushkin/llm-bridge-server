package chatlinks

import (
	"context"
	"sync"

	"github.com/kayushkin/llm-bridge-server/internal/agents/models/modelrouting"
	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/references"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/sessionanswer"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// Dependencies is what this package's code reads from the server that composes it.
type Dependencies struct {
	Harness           *harness.Manager
	OneShotRouter     func() *modelrouting.Router
	ChatPrincipal     func(context.Context, string, bool) (string, error)
	BroadcastEvent    func(*msg.Event) (int64, error)
	ChatLinks         *ChatLinks
	ReferenceResolver func() *references.Resolver
	Settings          *servicesettings.Registry
	Store             *store.Store
	Sessions          SessionMessenger
}

// SessionMessenger is what this package calls on the server that composes it.
type SessionMessenger interface {
	SendAccountAgentMessage(context.Context, string, msg.SendMessageRequest, string) sessionanswer.Answer
	CreateSessionFromThisServer(context.Context, msg.CreateSessionRequest) (*store.Session, sessionanswer.Answer)
	SendMessageFromThisServer(ctx context.Context, sessionID string, req msg.SendMessageRequest, senderPrincipalID string) sessionanswer.Answer
}

// Service is the package's state and what it was built with.
type Service struct {
	running sync.Map
	Dependencies
}
