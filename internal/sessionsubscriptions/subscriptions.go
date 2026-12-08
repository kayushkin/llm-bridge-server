// Package sessionsubscriptions lets a session wait for a message on the
// incoming messages feed instead of polling for it. A subscription names a
// kind of message and conditions on its fields, the shape of a scheduler event
// trigger (internal/automation/scheduler/eventtriggers), and each message that
// meets them is sent into the session as a bridge report, which starts its
// next turn.
//
// A subscription always ends: once it has sent its maximum (one unless the
// session asks for more, at most 20); when its time runs out (24 hours unless
// asked, at most 7 days), and then the session is told; when the session ends
// it; when the session is stopped for good (aborted, or marked done); or when
// a send is refused. A session that is idle, or was reaped for being quiet,
// keeps its subscriptions: the message wakes it.
//
// Only a session that runs as an administrator, or as no principal, may
// subscribe, since a message can carry what any session, run or chat holds.
//
// One goroutine (Service.Run) reads the feed for each open subscription after
// the position that subscription has checked through, woken by the feed and
// every 30 seconds. A message is sent before its delivery is recorded, so a
// process that stops between the two sends it again after the restart.
package sessionsubscriptions

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/eventtriggers"
	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/sessionanswer"
	"github.com/kayushkin/llm-bridge-server/postgresstorage"
	"github.com/kayushkin/llm-bridge/msg"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Module is the Postgres schema and role the subscriptions live in.
func Module() (postgresstorage.Module, error) {
	migrations, err := postgresstorage.MigrationsFromFiles(migrationFiles, "migrations")
	if err != nil {
		return postgresstorage.Module{}, err
	}
	return postgresstorage.Module{Schema: "session_subscriptions", Role: "session_subscriptions_module", Migrations: migrations}, nil
}

// The bounds a subscription is held to.
const (
	defaultMaximumDeliveries = 1
	maximumDeliveriesLimit   = 20
	defaultLifetime          = 24 * time.Hour
	minimumLifetime          = time.Minute
	maximumLifetime          = 7 * 24 * time.Hour
	maximumNoteCharacters    = 500
	maximumOpenPerSession    = 20
)

// EndReason says why a subscription ended.
type EndReason string

const (
	// EndDeliveredAll: it sent its maximum.
	EndDeliveredAll EndReason = "delivered_all"
	// EndExpired: its time ran out, and the session was told.
	EndExpired EndReason = "expired"
	// EndEndedBySession: the session, or its owner, ended it.
	EndEndedBySession EndReason = "ended_by_session"
	// EndSessionEnded: the session was aborted, marked done, or is gone.
	EndSessionEnded EndReason = "session_ended"
	// EndDeliveryFailed: a send was refused, or failed too often; the detail
	// says how.
	EndDeliveryFailed EndReason = "delivery_failed"
)

// Subscription is one session's wait for a message.
type Subscription struct {
	ID        string `json:"id"`
	SessionID string `json:"session_id"`
	// MessageKind and Conditions are what a message must be to be sent.
	MessageKind string                    `json:"message_kind"`
	Conditions  []eventtriggers.Condition `json:"conditions"`
	// Note is what the session waits for, in its own words; every report
	// repeats it, since the session may have forgotten by then.
	Note              string `json:"note"`
	MaximumDeliveries int    `json:"maximum_deliveries"`
	Deliveries        int    `json:"deliveries"`
	// FailedAttempts counts sends in a row that failed for a reason that may
	// pass (the session could not start); a send that works resets it.
	FailedAttempts int `json:"failed_attempts"`
	// CheckedThrough is the feed position read up to; only later messages
	// can match. A new subscription starts at the newest message of its kind.
	CheckedThrough int64      `json:"checked_through"`
	CreatedBy      string     `json:"created_by"`
	CreatedAt      time.Time  `json:"created_at"`
	ExpiresAt      time.Time  `json:"expires_at"`
	EndedAt        *time.Time `json:"ended_at,omitempty"`
	EndReason      EndReason  `json:"end_reason,omitempty"`
	EndDetail      string     `json:"end_detail,omitempty"`
}

func (subscription Subscription) trigger() eventtriggers.Trigger {
	return eventtriggers.Trigger{MessageKind: subscription.MessageKind, Conditions: subscription.Conditions}
}

// Request is the body of POST /sessions/{id}/subscriptions.
type Request struct {
	MessageKind string                    `json:"message_kind"`
	Conditions  []eventtriggers.Condition `json:"conditions"`
	Note        string                    `json:"note"`
	// MaximumDeliveries is how many messages to send before ending; 0 is 1.
	MaximumDeliveries int `json:"maximum_deliveries,omitempty"`
	// ExpiresInSeconds is how long to wait at most; 0 is a day.
	ExpiresInSeconds int `json:"expires_in_seconds,omitempty"`
}

// Dependencies are what the service reads and writes.
type Dependencies struct {
	// DB is the module's pool.
	DB   *sql.DB
	Feed *incomingmessages.Feed
	// ReadSession reads a session's row; a session with none answers an
	// error wrapping sql.ErrNoRows.
	ReadSession func(sessionID string) (*msg.ManagedSession, error)
	// SendToSession sends a message into a session as the server itself, as
	// POST /sessions/{id}/send would.
	SendToSession func(ctx context.Context, sessionID, message string) sessionanswer.Answer
	// PrincipalIsAdministrator asks principal-store about a principal now.
	PrincipalIsAdministrator func(ctx context.Context, principalID string) (bool, error)
	// Now is the clock; nil is time.Now in UTC.
	Now func() time.Time
}

// Service keeps the subscriptions and sends what they wait for.
type Service struct {
	dependencies Dependencies
	store        store
}

// New makes the service. Nothing is sent until Run is running.
func New(dependencies Dependencies) *Service {
	if dependencies.Now == nil {
		dependencies.Now = func() time.Time { return time.Now().UTC() }
	}
	return &Service{dependencies: dependencies, store: store{db: dependencies.DB}}
}

// refusal is a request the service turns down, with the answer to give.
type refusal struct {
	status  int
	code    string
	message string
}

func (refusal refusal) Error() string { return refusal.message }

func refuse(status int, code, format string, arguments ...any) error {
	return refusal{status: status, code: code, message: fmt.Sprintf(format, arguments...)}
}

// Create records a subscription for the session.
func (service *Service) Create(ctx context.Context, session *msg.ManagedSession, request Request, createdBy string) (Subscription, error) {
	if err := service.checkSubscriber(ctx, session); err != nil {
		return Subscription{}, err
	}
	subscription, err := service.subscriptionFromRequest(session.SessionID, request, createdBy)
	if err != nil {
		return Subscription{}, err
	}
	open, err := service.store.countOpen(ctx, session.SessionID)
	if err != nil {
		return Subscription{}, err
	}
	if open >= maximumOpenPerSession {
		return Subscription{}, refuse(http.StatusConflict, "too_many_subscriptions", "session %s already holds %d open subscriptions, the most it may; end one first", session.SessionID, open)
	}
	if subscription.CheckedThrough, err = service.dependencies.Feed.LastPosition(ctx, subscription.MessageKind); err != nil {
		return Subscription{}, err
	}
	return service.store.create(ctx, subscription)
}

// checkSubscriber refuses a session that may not subscribe.
func (service *Service) checkSubscriber(ctx context.Context, session *msg.ManagedSession) error {
	if session.ControlledBy == msg.ControlledByHarness {
		return refuse(http.StatusConflict, "not_bridge_controlled", "session %s runs inside its parent's harness process and cannot be sent a message; subscribe from the session that started it", session.SessionID)
	}
	if session.PrincipalID == "" {
		return nil
	}
	administrator, err := service.dependencies.PrincipalIsAdministrator(ctx, session.PrincipalID)
	if err != nil {
		return refuse(http.StatusBadGateway, "principal_store_unavailable", "principal-store could not say whether %s is an administrator: %v", session.PrincipalID, err)
	}
	if !administrator {
		return refuse(http.StatusForbidden, "subscriptions_need_an_administrator", "session %s runs as %s, who is not an administrator here; a message can carry what any session holds, so only an administrator's session may subscribe", session.SessionID, session.PrincipalID)
	}
	return nil
}

// subscriptionFromRequest checks the request and fills in its defaults.
func (service *Service) subscriptionFromRequest(sessionID string, request Request, createdBy string) (Subscription, error) {
	conditions := request.Conditions
	if conditions == nil {
		conditions = []eventtriggers.Condition{}
	}
	trigger := eventtriggers.Trigger{MessageKind: request.MessageKind, Conditions: conditions}
	if problem := eventtriggers.CheckTrigger(trigger); problem != "" {
		return Subscription{}, refuse(http.StatusBadRequest, "invalid_subscription", "%s", problem)
	}
	note := strings.TrimSpace(request.Note)
	if note == "" || utf8.RuneCountInString(note) > maximumNoteCharacters {
		return Subscription{}, refuse(http.StatusBadRequest, "invalid_subscription", "note must say, in 1 to %d characters, what you wait for; every report repeats it", maximumNoteCharacters)
	}
	maximum := request.MaximumDeliveries
	if maximum == 0 {
		maximum = defaultMaximumDeliveries
	}
	if maximum < 1 || maximum > maximumDeliveriesLimit {
		return Subscription{}, refuse(http.StatusBadRequest, "invalid_subscription", "maximum_deliveries must be 1 to %d", maximumDeliveriesLimit)
	}
	lifetime := time.Duration(request.ExpiresInSeconds) * time.Second
	if request.ExpiresInSeconds == 0 {
		lifetime = defaultLifetime
	}
	if lifetime < minimumLifetime || lifetime > maximumLifetime {
		return Subscription{}, refuse(http.StatusBadRequest, "invalid_subscription", "expires_in_seconds must be %d to %d", int(minimumLifetime.Seconds()), int(maximumLifetime.Seconds()))
	}
	now := service.dependencies.Now()
	return Subscription{
		SessionID: sessionID, MessageKind: request.MessageKind, Conditions: conditions, Note: note,
		MaximumDeliveries: maximum, CreatedBy: createdBy, CreatedAt: now, ExpiresAt: now.Add(lifetime),
	}, nil
}

// List answers the session's subscriptions, newest first.
func (service *Service) List(ctx context.Context, sessionID string) ([]Subscription, error) {
	return service.store.listForSession(ctx, sessionID)
}

// ErrNotFound is a subscription the session does not hold.
var ErrNotFound = errors.New("subscription not found")

// End ends one of the session's subscriptions at the session's word.
func (service *Service) End(ctx context.Context, sessionID, subscriptionID, endedBy string) (Subscription, error) {
	subscription, err := service.store.get(ctx, sessionID, subscriptionID)
	if err != nil {
		return Subscription{}, err
	}
	if subscription.EndedAt != nil {
		return Subscription{}, refuse(http.StatusConflict, "subscription_already_ended", "%s already ended (%s)", subscription.ID, subscription.EndReason)
	}
	if _, err := service.store.end(ctx, subscription.ID, EndEndedBySession, "ended by "+endedBy, service.dependencies.Now()); err != nil {
		return Subscription{}, err
	}
	return service.store.get(ctx, sessionID, subscriptionID)
}

// FollowsJob reports whether an open subscription waits for a run of the job
// to finish. The scheduler hands a job's finished runs to the feed only when
// something follows the job.
func (service *Service) FollowsJob(ctx context.Context, jobID int64) (bool, error) {
	return service.store.followsJob(ctx, jobID)
}
