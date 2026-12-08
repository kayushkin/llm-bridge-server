package main

import (
	"context"
	"fmt"
	"log"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
	"github.com/kayushkin/llm-bridge-server/internal/server"
	"github.com/kayushkin/llm-bridge-server/internal/sessionsubscriptions"
	"github.com/kayushkin/llm-bridge-server/postgresstorage"
)

// enableSessionSubscriptions opens the session_subscriptions module and serves
// the sessions' subscriptions from it, after enableIncomingMessages. Like the
// feed it is required. main starts sending what they wait for once sessions
// are resumed. The returned function closes the pool.
func enableSessionSubscriptions(ctx context.Context, cfg *config.Config, srv *server.Server) (func(), error) {
	module, err := sessionsubscriptions.Module()
	if err != nil {
		return nil, fmt.Errorf("session subscriptions: %w", err)
	}
	pool, err := openPostgresModule(ctx, cfg.PostgresURL, module, postgresstorage.ScanTimestampsInUTC)
	if err != nil {
		return nil, fmt.Errorf("session subscriptions: %w", err)
	}
	if err := srv.EnableSessionSubscriptions(pool); err != nil {
		pool.Close()
		return nil, err
	}
	log.Printf("postgres: session_subscriptions open, served at /sessions/{id}/subscriptions")
	return func() {
		if err := pool.Close(); err != nil {
			log.Printf("postgres: closing the session_subscriptions module: %v", err)
		}
	}, nil
}

// enableIncomingMessages opens the incoming_messages module, serves it at
// /incoming-messages/, listens for what arrives, so its readers wake at once,
// and hands it every session that stops working. It is required, like the
// bridge's own records: a server without it would refuse every message
// multichat delivers. The returned function stops listening and closes the
// pool.
func enableIncomingMessages(ctx context.Context, cfg *config.Config, srv *server.Server) (func(), error) {
	module, err := incomingmessages.Module()
	if err != nil {
		return nil, fmt.Errorf("incoming messages: %w", err)
	}
	pool, err := openPostgresModule(ctx, cfg.PostgresURL, module, postgresstorage.ScanTimestampsInUTC)
	if err != nil {
		return nil, fmt.Errorf("incoming messages: %w", err)
	}
	feed := incomingmessages.New(pool)
	listening, stopListening := context.WithCancel(ctx)
	go feed.Listen(listening)
	srv.EnableIncomingMessages(feed)
	if err := srv.StartHandingOverSessionStops(listening); err != nil {
		stopListening()
		pool.Close()
		return nil, err
	}
	log.Printf("postgres: incoming_messages open, served at /incoming-messages/")
	return func() {
		stopListening()
		if err := pool.Close(); err != nil {
			log.Printf("postgres: closing the incoming_messages module: %v", err)
		}
	}, nil
}
