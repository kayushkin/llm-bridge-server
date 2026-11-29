package main

import (
	"context"
	"fmt"
	"log"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/incomingmessages"
	"github.com/kayushkin/llm-bridge-server/internal/server"
	"github.com/kayushkin/llm-bridge-server/postgresstorage"
)

// enableIncomingMessages opens the incoming_messages module, serves it at
// /incoming-messages/, and listens for what arrives, so the chat links and the
// scheduler's event triggers wake at once. It is required, like the bridge's
// own records: a server without it would refuse every message multichat
// delivers. The returned function stops listening and closes the pool.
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
	log.Printf("postgres: incoming_messages open, served at /incoming-messages/")
	return func() {
		stopListening()
		if err := pool.Close(); err != nil {
			log.Printf("postgres: closing the incoming_messages module: %v", err)
		}
	}, nil
}
