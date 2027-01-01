package sessionreview

import (
	"context"
	"errors"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// Service runs the turn-end review, the review runs and the proposals'
// decisions. Each part reaches the rest of the server through an interface it
// owns.
type Service struct {
	Store  *Store
	Chats  ChatRecords
	Turns  func() FinishedTurns
	Models Operations
	People People
	// Timings and Sources are what the time profiler and the time table read.
	Timings  func() SessionTimings
	Sources  ProfileSources
	Settings Settings
	Now      func() time.Time
}

// ChatRecords is the bridge's own records the review reads: the session row,
// its brief with its loose ends, and how many chats had a briefed turn.
// *store.Store is one.
type ChatRecords interface {
	GetSession(sessionID string) (*store.Session, error)
	GetSessionBriefView(sessionID string) (msg.SessionBriefView, error)
	CountChatsWithBriefRevisionsBetween(from, to time.Time) (int, error)
}

// FinishedTurns reads a session's newest finished turn from the session log.
type FinishedTurns interface {
	LastFinishedTurn(sessionID, principalID string) (store.FinishedTurn, bool, error)
}

// Operations submits and reads model operations, as the internal service.
type Operations interface {
	Submit(ctx context.Context, intent msg.OperationIntent) (msg.OperationReceipt, error)
	Read(ctx context.Context, operationID string) (msg.OperationReceipt, error)
}

// Refusal is a submission the operations layer refused, with the status and
// code to answer.
type Refusal struct {
	Status  int
	Code    string
	Message string
}

func (refusal *Refusal) Error() string { return refusal.Code + ": " + refusal.Message }

// failureOfSubmission is the failure to record for an operation that was not
// submitted.
func failureOfSubmission(err error) Failure {
	var refused *Refusal
	if errors.As(err, &refused) {
		return Failure{Code: refused.Code, Message: refused.Message}
	}
	return Failure{Code: "operation_not_submitted", Message: err.Error()}
}

// People answers whether a principal is a person who may decide.
type People interface {
	// Person answers principal-store's facts about principalID;
	// ErrPrincipalUnknown when it has no such principal.
	Person(ctx context.Context, principalID string) (PersonFacts, error)
}

// PersonFacts is what deciding needs to know about a principal.
type PersonFacts struct {
	IsHuman  bool
	Disabled bool
}

// ErrPrincipalUnknown is a principal principal-store does not have.
var ErrPrincipalUnknown = errors.New("principal unknown")

// Settings is the session review's stored settings as they are now.
type Settings interface {
	// TurnModelRole is the model-store role that reviews turns; empty
	// switches turn reviews off.
	TurnModelRole() string
	// ProposalModelRole is the role that drafts failure proposals; empty
	// means a run groups failures and drafts no change for them.
	ProposalModelRole() string
	// OrganizationID is the principal-store group the review's operations
	// are charged to; empty switches the model calls off.
	OrganizationID() string
	// TimeProfilesEnabled is whether the time profiler runs.
	TimeProfilesEnabled() bool
}

func (s *Service) now() time.Time {
	return s.Now().UTC()
}
