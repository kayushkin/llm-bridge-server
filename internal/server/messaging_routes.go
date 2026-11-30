package server

// multichat, gmessages-web-bridge's extension API and the short names
// module, moved in from their standalone services: their routes are mounted
// by internal/messaging/messagingroutes at /messaging/, /google-messages-web/
// and /short-names/. This server's own callers of multichat (the chat links,
// sign-in-store, kanban-store's message triggers and the photo face passes)
// reach it here, with no socket and no token: they ask for the paths they
// always did, under /api.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/ownership"
	"github.com/kayushkin/llm-bridge-server/internal/connectedrecords/people"
	"github.com/kayushkin/llm-bridge-server/internal/inprocesshttp"
	"github.com/kayushkin/llm-bridge-server/internal/messaging/messagingroutes"
	"github.com/kayushkin/llm-bridge-server/internal/references"
	"github.com/kayushkin/llm-bridge/msg"
)

// MessagingRoutes is where main enables the three modules' handlers.
func (s *Server) MessagingRoutes() *messagingroutes.Routes { return s.messagingRoutes }

// messagingConfigured reports whether multichat runs in this server: what
// decides whether the chat links and the other callers of multichat are on.
func messagingConfigured(cfg *config.Config) bool {
	return cfg.MessagingSynapseURL != ""
}

// multichatAPIPrefix is the prefix multichat's standalone service served its
// routes under, which this server's callers of it still name.
const multichatAPIPrefix = "/api"

// multichatInProcessHandler answers multichat's routes under /api, in this
// process, as the internal service: who may call multichat was decided when
// the caller was built.
func (s *Server) multichatInProcessHandler() http.Handler {
	return http.StripPrefix(multichatAPIPrefix, s.messagingRoutes.Messaging())
}

// multichatInProcessClient is an HTTP client whose every request multichat
// answers in this process, at inprocesshttp.BaseURL. timeout bounds each
// call, as the client over the network did.
func (s *Server) multichatInProcessClient(timeout time.Duration) *http.Client {
	client := inprocesshttp.Client(s.multichatInProcessHandler())
	client.Timeout = timeout
	return client
}

// multichatURLForSignIn is where sign-in-store sends a person's link: the
// multichat in this process, or nowhere when it is off.
func (s *Server) multichatURLForSignIn() string {
	if !messagingConfigured(s.cfg) {
		return ""
	}
	return inprocesshttp.BaseURL
}

// multichatClientForSignIn carries sign-in-store's requests to the multichat
// in this process, or is nil when it is off.
func (s *Server) multichatClientForSignIn() *http.Client {
	if !messagingConfigured(s.cfg) {
		return nil
	}
	return s.multichatInProcessClient(15 * time.Second)
}

// PeopleRecords is the people module, which multichat calls in Go as the
// owner of its chat accounts, or nil while it is not open.
func (s *Server) PeopleRecords() *people.Store {
	connected := s.connectedRecords.Load()
	if connected == nil {
		return nil
	}
	return connected.people
}

// MessageStoreHandlerAs is message-store's handler serving every request as
// owner, with no credential headers, as multichat reaches it in this process;
// nil while message-store is not open.
func (s *Server) MessageStoreHandlerAs(owner string) http.Handler {
	stores := s.messageActivityAndTimeLedger.Load()
	if stores == nil {
		return nil
	}
	return asOwner(ownership.Caller{PrincipalID: owner}, stores.messageHandler)
}

// RoutedOneShot is one model call for a model-store role through this
// server's one-shot router, as multichat's short-name pass makes it.
func (s *Server) RoutedOneShot(ctx context.Context, request msg.OneShotRequest) (msg.OneShotResponse, error) {
	encoded, err := s.oneShot.RoutedOneShotJSON(ctx, request)
	if err != nil {
		return msg.OneShotResponse{}, err
	}
	var response msg.OneShotResponse
	if err := json.Unmarshal(encoded, &response); err != nil {
		return msg.OneShotResponse{}, fmt.Errorf("decode the one-shot answer: %w", err)
	}
	return response, nil
}

// readMultichatMessageForReference is multichat's GET /message-log/{ref}, in
// this process: the page holding one logged message, as reference-store's
// type row reads it. Who may see one is decided by the type's grant, as
// before.
func (s *Server) readMultichatMessageForReference(ctx context.Context, reference string, _ references.InProcessAsker) (json.RawMessage, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, inprocesshttp.BaseURL+"/message-log/"+url.PathEscape(reference), nil)
	if err != nil {
		return nil, err
	}
	response, err := inprocesshttp.Client(s.messagingRoutes.Messaging()).Do(request)
	if err != nil {
		return nil, fmt.Errorf("multichat, reading %s: %w", reference, err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, fmt.Errorf("multichat, reading %s: %w", reference, err)
	}
	switch response.StatusCode {
	case http.StatusOK:
		return json.RawMessage(body), nil
	case http.StatusNotFound:
		return nil, references.ErrRecordNotFound
	}
	return nil, fmt.Errorf("multichat answered %d reading %s: %s", response.StatusCode, reference, strings.TrimSpace(string(body)))
}
