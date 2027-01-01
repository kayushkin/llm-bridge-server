package sessions

import (
	"context"
	"sync"

	"github.com/kayushkin/llm-bridge-server/internal/harnesscatalog"

	"github.com/kayushkin/llm-bridge-server/internal/sessions/permissiongate"

	"github.com/kayushkin/llm-bridge-server/internal/access/grantcheck"
	"github.com/kayushkin/llm-bridge-server/internal/access/login"
	"github.com/kayushkin/llm-bridge-server/internal/access/principals"
	"github.com/kayushkin/llm-bridge-server/internal/agents"
	"github.com/kayushkin/llm-bridge-server/internal/agents/bundles"
	"github.com/kayushkin/llm-bridge-server/internal/agents/hooks"
	"github.com/kayushkin/llm-bridge-server/internal/agents/models"
	"github.com/kayushkin/llm-bridge-server/internal/agents/models/modelrouting"
	"github.com/kayushkin/llm-bridge-server/internal/chatlinks"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/keepawake"
	"github.com/kayushkin/llm-bridge-server/internal/machines"
	"github.com/kayushkin/llm-bridge-server/internal/machines/machineroutes"
	"github.com/kayushkin/llm-bridge-server/internal/peers"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/briefs"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/goalruns"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/messagesender"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/parkedasks"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/signals"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/issuereads"
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// Dependencies is what this package's code reads from the server that composes it.
type Dependencies struct {
	AgentStore      func() *agents.Store
	BridgePrefs     *BridgePrefsStore
	BriefService    *briefs.Service
	GoalRunService  *goalruns.Service
	BundleStore     func() BundleStore
	CfState         *harnesscatalog.ConformanceState
	Cfg             *config.Config
	ChatLinkService *chatlinks.Service
	// ConversationArchive puts back a conversation the harness would not
	// find on disk before a session on this machine starts.
	ConversationArchive ConversationArchive
	GrantChecker        *grantcheck.Checker
	Harness             *harness.Manager
	HarnessStore        func() *machines.Store
	HookStore           *hooks.Store
	IssueReads          func() *issuereads.Reader
	KeepAwake           func() *keepawake.Controller
	Login               *login.Service
	MachineRoutes       *machineroutes.Service
	MessageSenders      *messagesender.Senders
	ModelStore          func() *models.Store
	OneShotRouter       func() *modelrouting.Router
	ParkedAsks          *parkedasks.Asks
	Peers               *peers.Service
	PermissionGate      *permissiongate.Service
	// PersonaNotes reads the notes of the character that answers a person's
	// chat, nil while the notes module is not open.
	PersonaNotes func() PersonaNotes
	// PrincipalIsAdministrator is whether the principal is an administrator
	// now: marked one, and not disabled.
	PrincipalIsAdministrator func(ctx context.Context, principalID string) (bool, error)
	PrincipalLookupCache     func() PrincipalLookupCache
	PrincipalStore           func() PrincipalStore
	// ProjectFilingAndContext is project-store, nil while it is not open:
	// it files a chat from its first message and gives each start of a
	// chat its project context.
	ProjectFilingAndContext func() ProjectFilingAndContext
	// Repositories is every live (not retired) repository repo-store holds,
	// with its home machine, which the first-message placement shows its
	// model and places by.
	Repositories  func() ([]RepositoryForPlacement, error)
	ResponseCache *ResponseCache
	SessionHub    *SessionHub
	SessionLog    func() *SessionLogModule
	Settings      *servicesettings.Registry
	Signals       *signals.Service
	Store         *store.Store
	ToolRegistry  func() ToolRegistry
	// TurnReviewer is the session review's turn-end pass, nil while its
	// module is off.
	TurnReviewer func() TurnReviewer
}

// ConversationArchive is what this package calls on the conversation
// archive (internal/sessions/conversationarchives).
type ConversationArchive interface {
	EnsureConversationOnDisk(ctx context.Context, sess *store.Session, inst *msg.Instance) error
}

// BundleStore is what this package calls on the server's bundleStore.
type BundleStore interface {
	CheckSessionBundleExists(ctx context.Context, bundleID string) error
	ResolveSessionBundle(ctx context.Context, bundleID string) (*bundles.ResolveResponse, error)
}

// PrincipalLookupCache is what this package calls on the server's principalLookupCache.
type PrincipalLookupCache interface {
	LookUp(ctx context.Context, principalID string) (principals.Principal, error)
}

// PrincipalStore is what this package calls on the server's principalStore.
type PrincipalStore interface {
	Get(ctx context.Context, id string, includeDisabledMemberships bool) (*principals.Principal, error)
}

// Service is the package's state and what it was built with.
type Service struct {
	Dependencies
	deliveryLocks               sync.Map
	DiscoveryMu                 sync.Mutex
	HarnessStartLockBySessionID sync.Map
	// StartsWaitingForMemory holds the id of each session whose start is
	// waiting for this machine to free memory (memory_wait.go), so the
	// watchdog does not take it for a session whose process died.
	StartsWaitingForMemory sync.Map
	RenamesInFlight        sync.Map
	RestartDrain           RestartDrainState
	// LocalToolchains keeps what a login shell on this machine finds, for
	// placement (placement.go).
	LocalToolchains localToolchains
}
