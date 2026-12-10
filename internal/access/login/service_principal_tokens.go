package login

// Service principal tokens: how a program on this host calls this server as a
// principal of its own (principal-store's kind service), held to the route
// rules and to its grants like a person signed in as it, instead of with the
// unrestricted service token.
//
// An administrator issues one with POST /service-principal-tokens for a
// principal whose kind principal-store says holds_service_principal_tokens.
// The token is answered once and kept only as its SHA-256. The program sends it
// as "Authorization: Bearer llm-bridge-service-principal-token-v1.…" on any
// route; principalOfRequest resolves it to its principal, and from there it is
// a principal like any other. It is never accepted through the public reverse
// proxy: it is for this host's own programs.
//
// A service may also start sessions that run as another principal, when it
// holds can_start_sessions_as on that principal (handleCreateSession). The
// session's starter is recorded in session_starters, and the starter may drive
// it while the grant stands (CallerStartedSessionAndMayDriveIt). PUT
// /sessions/{id}/starter records one for a session created before starters
// were recorded.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/grantcheck"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"

	"github.com/kayushkin/llm-bridge-server/internal/access/principals"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// ServicePrincipalTokenPrefix starts every service principal token, so a
// bearer is told apart from a session agent token and a posting token before
// anything is looked up.
const ServicePrincipalTokenPrefix = "llm-bridge-service-principal-token-v1"

// StartSessionsAsRelation is grant-store's relation for starting sessions that
// run as another principal. Holding none allows nothing, whatever the kind.
const StartSessionsAsRelation = "can_start_sessions_as"

func IsServicePrincipalToken(token string) bool {
	return strings.HasPrefix(token, ServicePrincipalTokenPrefix+".")
}

func hashOfServicePrincipalToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func mintServicePrincipalToken() (string, error) {
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", fmt.Errorf("read random bytes for a service principal token: %w", err)
	}
	return ServicePrincipalTokenPrefix + "." + base64.RawURLEncoding.EncodeToString(random), nil
}

// PrincipalOfServicePrincipalToken verifies a presented token and returns the
// principal it acts as.
func (s *Service) PrincipalOfServicePrincipalToken(ctx context.Context, r *http.Request, token string) (string, *requestcaller.CredentialError) {
	if requestcaller.RequestCameThroughPublicProxy(r) {
		return "", requestcaller.NewCredentialError(http.StatusForbidden, "service_principal_token_not_public",
			"a service principal token is accepted only from this host, never through the public proxy")
	}
	record, err := s.Store.ServicePrincipalTokenByHash(hashOfServicePrincipalToken(token))
	if errors.Is(err, store.ErrServicePrincipalTokenNotFound) {
		return "", requestcaller.NewCredentialError(http.StatusUnauthorized, "invalid_service_principal_token",
			"no service principal token matches the one presented")
	}
	if err != nil {
		return "", requestcaller.NewCredentialError(http.StatusInternalServerError, "store_failed", err.Error())
	}
	if record.RevokedAt != nil {
		return "", requestcaller.NewCredentialError(http.StatusUnauthorized, "service_principal_token_revoked", fmt.Sprintf(
			"service principal token %s was revoked at %s by %s: %s", record.ID, record.RevokedAt.Format(time.RFC3339), record.RevokedBy, record.RevokeReason))
	}
	principal, credentialError := s.PrincipalThatHoldsServicePrincipalTokens(ctx, record.PrincipalID)
	if credentialError != nil {
		return "", credentialError
	}
	if err := s.Store.TouchServicePrincipalToken(record.ID, time.Now()); err != nil {
		log.Printf("[service-principal-token] ERROR record use of %s: %v", record.ID, err)
	}
	return principal.ID, nil
}

// PrincipalThatHoldsServicePrincipalTokens reads a principal and refuses one
// whose kind principal-store says may not hold a service principal token.
func (s *Service) PrincipalThatHoldsServicePrincipalTokens(ctx context.Context, principalID string) (principals.Principal, *requestcaller.CredentialError) {
	principal, err := s.PrincipalLookupCache().LookUp(ctx, principalID)
	if errors.Is(err, principals.ErrNotFound) {
		return principals.Principal{}, requestcaller.NewCredentialError(http.StatusBadRequest, "unknown_principal", fmt.Sprintf(
			"principal %s is not in principal-store", principalID))
	}
	if err != nil {
		return principals.Principal{}, requestcaller.NewCredentialError(http.StatusBadGateway, "principal_store_unavailable", err.Error())
	}
	if !principal.HoldsServicePrincipalTokens {
		return principals.Principal{}, requestcaller.NewCredentialError(http.StatusForbidden, "principal_does_not_hold_service_principal_tokens", fmt.Sprintf(
			"principal %s is a %s, and principal-store says only a kind with holds_service_principal_tokens (a service) may hold a service principal token", principalID, principal.Kind))
	}
	return principal, nil
}

// administratorMakingServicePrincipalChange returns the principal a token or
// starter change is recorded as.
func administratorMakingServicePrincipalChange(w http.ResponseWriter, r *http.Request) (string, bool) {
	principalID, identified := requestcaller.PrincipalIdentityOfRequest(r)
	if !identified {
		httpjson.WriteJSONError(w, http.StatusForbidden, "service_principal_change_requires_a_principal", fmt.Sprintf(
			"a change to service principal tokens or session starters records which administrator made it; send %s with the service token", requestcaller.PrincipalIdentityHeader))
		return "", false
	}
	return principalID, true
}

func decodeStrictJSONBody(w http.ResponseWriter, r *http.Request, target any) bool {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return false
	}
	return true
}

// IssuedServicePrincipalToken is the answer to POST /service-principal-tokens:
// the token, shown this once, and its record.
type IssuedServicePrincipalToken struct {
	Token  string                      `json:"token"`
	Record store.ServicePrincipalToken `json:"record"`
}

// HandleIssueServicePrincipalToken: POST /service-principal-tokens
// {"principal_id","description"}.
func (s *Service) HandleIssueServicePrincipalToken(w http.ResponseWriter, r *http.Request) {
	administratorID, ok := administratorMakingServicePrincipalChange(w, r)
	if !ok {
		return
	}
	var request struct {
		PrincipalID string `json:"principal_id"`
		Description string `json:"description"`
	}
	if !decodeStrictJSONBody(w, r, &request) {
		return
	}
	request.Description = strings.TrimSpace(request.Description)
	if !strings.HasPrefix(request.PrincipalID, "principal_") || request.Description == "" {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_request",
			"principal_id (a principal-store id, principal_000001) and description (what will hold the token) are both required")
		return
	}
	issued, credentialError := s.IssueServicePrincipalToken(r.Context(), store.ServicePrincipalToken{
		PrincipalID: request.PrincipalID, Description: request.Description, CreatedBy: administratorID})
	if credentialError != nil {
		credentialError.Write(w)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusCreated)
	httpjson.WriteJSON(w, issued)
}

// IssueServicePrincipalToken checks that principal-store lets the record's
// principal hold a service principal token and that it is not disabled, mints
// a token, and records it by its hash with the record's description, issuer
// and background work task. POST /service-principal-tokens and the server's
// own background work both issue through it, so a token is made and checked
// one way. The token is answered once and never logged.
func (s *Service) IssueServicePrincipalToken(ctx context.Context, record store.ServicePrincipalToken) (IssuedServicePrincipalToken, *requestcaller.CredentialError) {
	principal, credentialError := s.PrincipalThatHoldsServicePrincipalTokens(ctx, record.PrincipalID)
	if credentialError != nil {
		return IssuedServicePrincipalToken{}, credentialError
	}
	if principal.DisabledAt != 0 {
		return IssuedServicePrincipalToken{}, requestcaller.NewCredentialError(http.StatusBadRequest, "principal_disabled", fmt.Sprintf("principal %s is disabled", principal.ID))
	}
	token, err := mintServicePrincipalToken()
	if err != nil {
		return IssuedServicePrincipalToken{}, requestcaller.NewCredentialError(http.StatusInternalServerError, "token_not_minted", err.Error())
	}
	if err := s.Store.InsertServicePrincipalToken(&record, hashOfServicePrincipalToken(token)); err != nil {
		return IssuedServicePrincipalToken{}, requestcaller.NewCredentialError(http.StatusInternalServerError, "store_failed", err.Error())
	}
	log.Printf("[service-principal-token] %s issued %s for %s (%s)", record.CreatedBy, record.ID, record.PrincipalID, record.Description)
	return IssuedServicePrincipalToken{Token: token, Record: record}, nil
}

// HandleListServicePrincipalTokens: GET /service-principal-tokens.
func (s *Service) HandleListServicePrincipalTokens(w http.ResponseWriter, r *http.Request) {
	tokens, err := s.Store.ListServicePrincipalTokens()
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "store_failed", err.Error())
		return
	}
	httpjson.WriteJSON(w, tokens)
}

// HandleRevokeServicePrincipalToken: POST /service-principal-tokens/{id}/revoke
// {"reason"}.
func (s *Service) HandleRevokeServicePrincipalToken(w http.ResponseWriter, r *http.Request) {
	administratorID, ok := administratorMakingServicePrincipalChange(w, r)
	if !ok {
		return
	}
	var request struct {
		Reason string `json:"reason"`
	}
	if !decodeStrictJSONBody(w, r, &request) {
		return
	}
	if strings.TrimSpace(request.Reason) == "" {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_request", "reason is required: it says why the token stopped working")
		return
	}
	record, err := s.Store.RevokeServicePrincipalToken(r.PathValue("id"), administratorID, strings.TrimSpace(request.Reason))
	switch {
	case errors.Is(err, store.ErrServicePrincipalTokenNotFound):
		httpjson.WriteJSONError(w, http.StatusNotFound, "service_principal_token_not_found", "no service principal token has id "+r.PathValue("id"))
		return
	case errors.Is(err, store.ErrServicePrincipalTokenAlreadyRevoked):
		httpjson.WriteJSONError(w, http.StatusConflict, "service_principal_token_already_revoked", fmt.Sprintf("%s was revoked at %s", record.ID, record.RevokedAt.Format(time.RFC3339)))
		return
	case err != nil:
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "store_failed", err.Error())
		return
	}
	log.Printf("[service-principal-token] %s revoked %s for %s: %s", administratorID, record.ID, record.PrincipalID, record.RevokeReason)
	httpjson.WriteJSON(w, record)
}

// MayStartSessionsAs reports whether the subject holds can_start_sessions_as
// on principalID. Holding none allows nothing, whatever the kind.
func (s *Service) MayStartSessionsAs(ctx context.Context, subject grantcheck.Subject, principalID string) (bool, error) {
	granted, err := s.GrantChecker.GrantedResourcesOf(ctx, subject, StartSessionsAsRelation, "principal")
	if err != nil {
		return false, err
	}
	return granted.RequiresAGrantAndNames(principalID), nil
}

// CallerStartedSessionAndMayDriveIt reports whether the caller started this
// session as its principal and still holds can_start_sessions_as on it.
func (s *Service) CallerStartedSessionAndMayDriveIt(ctx context.Context, caller requestcaller.Caller, session *store.Session) (bool, error) {
	if session == nil || caller.PrincipalID == "" || session.PrincipalID == "" || caller.Peer != nil {
		return false, nil
	}
	starter, found, err := s.Store.SessionStarterOf(session.SessionID)
	if err != nil {
		return false, fmt.Errorf("read who started session %s: %w", session.SessionID, err)
	}
	if !found || starter.PrincipalID != caller.PrincipalID {
		return false, nil
	}
	return s.MayStartSessionsAs(ctx, grantcheck.SubjectOfCaller(caller), session.PrincipalID)
}

// CallerStartedSessionIDAndMayDriveIt is CallerStartedSessionAndMayDriveIt
// for a session id; a session this server does not have is false.
func (s *Service) CallerStartedSessionIDAndMayDriveIt(ctx context.Context, caller requestcaller.Caller, sessionID string) (bool, error) {
	session, err := s.Store.GetSession(sessionID)
	if err != nil {
		return false, nil
	}
	return s.CallerStartedSessionAndMayDriveIt(ctx, caller, session)
}

// HandleRecordSessionStarter: PUT /sessions/{id}/starter {"principal_id"}, for
// a session created before starters were recorded. The starter must hold
// can_start_sessions_as on the session's principal now, or the record would
// give it nothing.
func (s *Service) HandleRecordSessionStarter(w http.ResponseWriter, r *http.Request) {
	administratorID, ok := administratorMakingServicePrincipalChange(w, r)
	if !ok {
		return
	}
	var request struct {
		PrincipalID string `json:"principal_id"`
	}
	if !decodeStrictJSONBody(w, r, &request) {
		return
	}
	session, err := s.Store.GetSession(r.PathValue("id"))
	if err != nil {
		httpjson.WriteSessionReadError(w, r.PathValue("id"), err)
		return
	}
	if session.PrincipalID == "" || request.PrincipalID == "" || request.PrincipalID == session.PrincipalID {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf(
			"a starter is another principal than the one session %s runs as (%q); principal_id %q is not one", session.SessionID, session.PrincipalID, request.PrincipalID))
		return
	}
	if existing, found, err := s.Store.SessionStarterOf(session.SessionID); err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "store_failed", err.Error())
		return
	} else if found {
		httpjson.WriteJSONError(w, http.StatusConflict, "session_starter_already_recorded", fmt.Sprintf(
			"session %s's starter is already recorded as %s", session.SessionID, existing.PrincipalID))
		return
	}
	allowed, err := s.MayStartSessionsAs(r.Context(), grantcheck.Subject{PrincipalID: request.PrincipalID}, session.PrincipalID)
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusBadGateway, "grant_store_unavailable", err.Error())
		return
	}
	if !allowed {
		httpjson.WriteJSONError(w, http.StatusConflict, "not_granted", fmt.Sprintf(
			"%s holds no %s grant on %s, so recording it as session %s's starter would let it do nothing", request.PrincipalID, StartSessionsAsRelation, session.PrincipalID, session.SessionID))
		return
	}
	starter := store.SessionStarter{SessionID: session.SessionID, PrincipalID: request.PrincipalID, RecordedBy: administratorID, Backfilled: true}
	if err := s.Store.RecordSessionStarter(starter); err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "store_failed", err.Error())
		return
	}
	recorded, _, err := s.Store.SessionStarterOf(session.SessionID)
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "store_failed", err.Error())
		return
	}
	log.Printf("[service-principal-token] %s recorded %s as the starter of session %s (runs as %s)", administratorID, request.PrincipalID, session.SessionID, session.PrincipalID)
	httpjson.WriteJSON(w, recorded)
}

// HandleSelf: GET /self. Who the request acts as, so a service learns its own
// principal id from its token rather than from a setting beside it.
func (s *Service) HandleSelf(w http.ResponseWriter, r *http.Request) {
	caller, ok := requestcaller.FromRequest(r)
	if !ok || caller.PrincipalID == "" {
		httpjson.WriteJSON(w, msg.CallerSelf{InternalService: true})
		return
	}
	httpjson.WriteJSON(w, msg.CallerSelf{PrincipalID: caller.PrincipalID, IsAdministrator: caller.IsAdministrator})
}
