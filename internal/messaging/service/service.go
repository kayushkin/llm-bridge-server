// Package service runs multichat inside this server: its routes, the
// conversation list it keeps in memory, and, when background work is on, the
// sync worker, the auto-reactor, the bot accounts' gateway connections and
// the passes that link accounts and rooms.
//
// Synapse and the mautrix bridges stay outside, in Docker: the service talks
// to Synapse's client API and reads the bridges' SQLite files, as the
// standalone multichat did. What it needs of this server it calls in Go or
// through a store's own handler with no socket: the messaging module, the
// people records and message-store as the owner of the chat accounts, the
// short names module, the one-shot model router, and incoming_messages,
// where each message a person sends is kept for the chat links, the
// scheduler's event triggers and the auto-reactor.
package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/api"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/botaccounts"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/config"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/db"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/discordbridge"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/inbound"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/matrix"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/people"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/shortnamer"
)

// IncomingMessages is this server's incoming_messages module: where a message
// a person sent is kept, and how a reader follows them.
type IncomingMessages interface {
	Accept(ctx context.Context, kind string, body []byte, deliveredBy string) (incomingmessages.Acceptance, error)
	Follow(ctx context.Context, follower incomingmessages.Follower, position int64)
	LastPosition(ctx context.Context, kind string) (int64, error)
}

// Dependencies are what the service reads and reaches.
type Dependencies struct {
	// Database is the messaging module's pool.
	Database *sql.DB
	Config   config.Config
	// People is the people records of the owner of the chat accounts.
	People people.Directory
	// ShortNames, ShortNamesService and ShortNamerModel are what the
	// short-name pass and the room-name routes reach.
	ShortNames        shortnamer.Store
	ShortNamesService api.InProcessService
	ShortNamerModel   shortnamer.Model
	// MessageStore is message-store's handler, as the owner of the chat
	// accounts: the bot accounts, the bot DMs filed there, and the Messages
	// pages' reads of it.
	MessageStore api.InProcessService
	// IncomingMessages keeps the messages people send.
	IncomingMessages IncomingMessages
	// BackgroundWorkEnabled runs the sync worker, the auto-reactor, the bot
	// accounts and the linking passes. Off, the routes answer and the
	// conversation list is kept, and nothing writes to Matrix, connects to
	// Discord or keeps a message.
	BackgroundWorkEnabled bool
	// SendingEnabled lets multichat change anything on Synapse. Off, the
	// Matrix client refuses every write before it leaves this process.
	SendingEnabled bool
}

// Service is multichat in this server.
type Service struct {
	dependencies Dependencies
	matrix       *matrix.Client
	// router is set once the start has read who we are; until then every
	// route answers 503 messaging_starting.
	router atomic.Pointer[api.Router]
	// startError is the last reason the start could not finish.
	startError atomic.Pointer[string]
}

// startRetryDelay is how long a start that could not finish waits before it
// tries again.
const startRetryDelay = 30 * time.Second

// Start begins the service. The routes answer 503 until it has read our own
// accounts from Synapse, the bridges' files and the people records; a step
// that fails is logged and tried again every 30 seconds, so a Synapse that is
// down does not stop this server. ctx ends the background work.
func Start(ctx context.Context, dependencies Dependencies) (*Service, error) {
	if dependencies.Database == nil {
		return nil, errors.New("messaging: no messaging module")
	}
	if !dependencies.Config.MatrixConfigured() {
		return nil, errors.New("messaging: messaging.synapse_url and messaging.matrix_token are both needed")
	}
	if dependencies.People == nil {
		return nil, errors.New("messaging: the people records are not open; multichat's accounts and contacts are people there")
	}
	if dependencies.BackgroundWorkEnabled && dependencies.IncomingMessages == nil {
		return nil, errors.New("messaging: background work is on, and nothing keeps the messages people send")
	}
	if dependencies.BackgroundWorkEnabled && !dependencies.SendingEnabled {
		return nil, errors.New("messaging: background work is on and sending is off (messaging.sending.enabled); the sync worker, the auto-reactor and the bot accounts write to Matrix")
	}
	service := &Service{dependencies: dependencies, matrix: matrix.NewClient(dependencies.Config.SynapseURL, dependencies.Config.MatrixToken)}
	if !dependencies.SendingEnabled {
		service.matrix.RefuseWrites("messaging.sending.enabled is off")
		log.Printf("[messaging] sending is off (messaging.sending.enabled): nothing is sent, reacted, redacted or joined on Matrix")
	}
	go service.start(ctx)
	return service, nil
}

func (service *Service) start(ctx context.Context) {
	for {
		err := service.readOwnAccounts()
		if err == nil {
			break
		}
		message := err.Error()
		service.startError.Store(&message)
		log.Printf("[messaging] ERROR: start: %v; trying again in %s", err, startRetryDelay)
		select {
		case <-ctx.Done():
			return
		case <-time.After(startRetryDelay):
		}
	}
	router := api.NewRouter(api.Options{
		Database: service.dependencies.Database, Matrix: service.matrix, Config: service.dependencies.Config,
		People: service.dependencies.People, ShortNames: service.dependencies.ShortNames,
		ShortNamesService: service.dependencies.ShortNamesService, ShortNamerModel: service.dependencies.ShortNamerModel,
		MessageStore: service.dependencies.MessageStore,
	})
	// Read every room now, so the first conversation list does not wait.
	service.matrix.KeepConversationsCurrent()
	if service.dependencies.BackgroundWorkEnabled {
		if err := service.startBackgroundWork(ctx, router); err != nil {
			message := err.Error()
			service.startError.Store(&message)
			log.Printf("[messaging] ERROR: background work: %v; the routes stay off", err)
			return
		}
	} else {
		log.Printf("[messaging] background work is off (messaging.background_work.enabled): no sync worker, auto-reactor, bot accounts or linking passes run")
	}
	service.router.Store(router)
	service.startError.Store(nil)
	log.Printf("[messaging] started: %d accounts of ours", len(matrix.SelfUserIDs))
}

// ServeHTTP answers multichat's routes, rooted at /.
func (service *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	router := service.router.Load()
	if router == nil {
		reason := "multichat is starting: it has not yet read our own accounts"
		if startError := service.startError.Load(); startError != nil {
			reason = "multichat could not start, and tries again every 30 seconds: " + *startError
		}
		httpjson.WriteJSONError(w, http.StatusServiceUnavailable, "messaging_starting", reason)
		return
	}
	router.ServeHTTP(w, r)
}

// startBackgroundWork starts what writes: the sync worker, the
// auto-reactor, the bot accounts and the linking passes.
func (service *Service) startBackgroundWork(ctx context.Context, router *api.Router) error {
	dependencies := service.dependencies
	if path := dependencies.Config.DiscordBridgeDatabasePath; path != "" {
		// Live Discord rows in the message log carry the Discord message id
		// the bridge mapped their event to, copied before a delete on
		// Discord removes the bridge's row.
		bridgeDB, err := discordbridge.Open(path)
		if err != nil {
			return err
		}
		recorder := discordbridge.DiscordMessageIDRecorder{Multichat: dependencies.Database, Bridge: bridgeDB, Every: 15 * time.Second, RecentWindow: time.Hour}
		if err := recorder.BackfillAll(); err != nil {
			return fmt.Errorf("copy Discord message ids from %s: %w", path, err)
		}
		go recorder.Run()
	}
	go everyTenMinutes(ctx, "Google Messages links", func() error {
		result, err := router.LinkGoogleMessagesTwins()
		if err == nil && (result.Linked > 0 || result.LeftApart > 0) {
			log.Printf("[messaging] Google Messages links: %d conversations carried by two rooms; linked %d, left %d apart", result.Conversations, result.Linked, result.LeftApart)
		}
		return err
	})
	go everyTenMinutes(ctx, "contact links: phone-number pass", func() error {
		result, err := router.LinkByPhoneNumber()
		if err == nil && (result.Linked > 0 || result.Skipped > 0) {
			log.Printf("[messaging] contact links: phone-number pass attached %d accounts, %d refused, left %d numbers on two or more people", result.Linked, result.Refused, result.Skipped)
		}
		return err
	})
	deliverer := incomingMessageDeliverer{incoming: dependencies.IncomingMessages}
	go func() {
		for {
			err := (&inbound.SyncWorker{Context: ctx, Matrix: service.matrix, Database: dependencies.Database, Deliverer: deliverer}).Run()
			if ctx.Err() != nil {
				return
			}
			log.Printf("[messaging] ERROR: the sync worker stopped: %v; starting it again from its saved token in %s", err, startRetryDelay)
			select {
			case <-ctx.Done():
				return
			case <-time.After(startRetryDelay):
			}
		}
	}()
	if err := service.followForAutoReactions(ctx); err != nil {
		return err
	}
	if dependencies.MessageStore.Client != nil {
		bots := &botaccounts.Manager{
			Accounts:     botaccounts.MessageStoreAccounts{BaseURL: dependencies.MessageStore.BaseURL, HTTPClient: dependencies.MessageStore.Client},
			Tokens:       botaccounts.AuthStoreTokens{BaseURL: dependencies.Config.AuthStoreURL, Token: dependencies.Config.AuthStoreToken, HTTPClient: &http.Client{Timeout: 30 * time.Second}},
			NewGateway:   botaccounts.NewDiscordGateway,
			RefreshEvery: 10 * time.Minute, RetryEvery: 30 * time.Second, RetryAtMost: 10 * time.Minute,
			Deliverer: deliverer, DeliveryAttempts: 5, Sleep: time.Sleep, Now: time.Now,
		}
		router.SetBotAccounts(bots)
		go bots.Run()
	}
	return nil
}

func everyTenMinutes(ctx context.Context, name string, pass func() error) {
	for {
		if err := pass(); err != nil {
			log.Printf("[messaging] ERROR: %s failed: %v", name, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Minute):
		}
	}
}

// incomingMessageDeliverer keeps each message a person sent in
// incoming_messages, delivered by this server itself.
type incomingMessageDeliverer struct {
	incoming IncomingMessages
}

func (deliverer incomingMessageDeliverer) Deliver(ctx context.Context, message incomingmessages.ChatMessageReceived) error {
	body, err := json.Marshal(message)
	if err != nil {
		return fmt.Errorf("encode %s: %w", message.EventID, err)
	}
	if _, err := deliverer.incoming.Accept(ctx, incomingmessages.ChatMessageReceivedKind, body, ""); err != nil {
		return err
	}
	return nil
}

// followForAutoReactions reads the messages people send for the
// auto-reactor, from the position it saved in the messaging module, or from
// the newest message the first time it runs.
func (service *Service) followForAutoReactions(ctx context.Context) error {
	database := service.dependencies.Database
	position, saved, err := db.IncomingMessageReaderPosition(database, inbound.AutoReactorReaderName)
	if err != nil {
		return err
	}
	if !saved {
		if position, err = service.dependencies.IncomingMessages.LastPosition(ctx, incomingmessages.ChatMessageReceivedKind); err != nil {
			return err
		}
		if err := db.SaveIncomingMessageReaderPosition(database, inbound.AutoReactorReaderName, position); err != nil {
			return err
		}
	}
	reactor := &inbound.AutoReactor{Database: database, Matrix: service.matrix}
	go service.dependencies.IncomingMessages.Follow(ctx, incomingmessages.Follower{
		Name: inbound.AutoReactorReaderName, Kind: incomingmessages.ChatMessageReceivedKind,
		BatchSize: 100, SweepInterval: time.Minute, RetryDelay: 5 * time.Second,
		Handle: func(_ context.Context, messages []incomingmessages.Message) error {
			for _, message := range messages {
				var received incomingmessages.ChatMessageReceived
				if err := json.Unmarshal(message.Body, &received); err != nil {
					log.Printf("[messaging] auto-reactor: message %d does not decode: %v", message.Position, err)
					continue
				}
				// A refusal is kept on its rule; an error here is the
				// database's, logged as the JetStream consumer logged it.
				if err := reactor.React(received); err != nil {
					log.Printf("[messaging] auto-reactor: %s: %v", received.EventID, err)
				}
			}
			return db.SaveIncomingMessageReaderPosition(database, inbound.AutoReactorReaderName, messages[len(messages)-1].Position)
		},
	}, position)
	return nil
}

// readOwnAccounts fills matrix.SelfUserIDs: the Matrix account multichat
// acts as, our puppet on each bridge from the bridges' files, and every
// account the people records give the person who owns those.
func (service *Service) readOwnAccounts() error {
	self, err := service.matrix.WhoAmI()
	if err != nil {
		return fmt.Errorf("ask Synapse who we are: %w", err)
	}
	_, serverName, found := strings.Cut(self, ":")
	if !found || serverName == "" {
		return fmt.Errorf("Synapse names us %q, which has no server name", self)
	}
	accounts, err := ownPuppetUserIDs(service.dependencies.Config, serverName)
	if err != nil {
		return err
	}
	accounts[self] = true
	identities, err := service.dependencies.People.MatrixUserIdentities()
	if err != nil {
		return fmt.Errorf("read our own accounts from the people records: %w", err)
	}
	personID, linked, err := people.OperatorAccounts(identities, accounts)
	if err != nil {
		return err
	}
	for _, account := range linked {
		accounts[account] = true
	}
	for account := range accounts {
		matrix.SelfUserIDs[account] = true
	}
	log.Printf("[messaging] the people records give our own accounts to %q, with %d bridge accounts; %d accounts of ours in all", personID, len(linked), len(accounts))
	return nil
}
