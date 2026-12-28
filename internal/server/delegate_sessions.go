package server

// Delegates: sessions a session's own agent starts under itself and drives,
// as bridge-agent does, with nothing but the session posting token every
// local and runner harness child already holds.
//
// Until 2026-10-27 an agent did this by signing in through POST
// /auth/demo-login as whichever principal it named, which also let it act as
// anyone. With the posting token the agent proves only which session it runs
// in, and acts with exactly what that session has:
//
//   - POST /sessions creates a session whose manager_session_id is the agent's
//     session and whose principal is that session's principal. A body naming
//     another manager or another principal is refused, never rewritten.
//   - GET /sessions/{id}, POST …/send, POST …/stop and GET …/events reach a
//     session only when the agent's session manages it (GET also the agent's
//     own session); anything else is 404, the answer for a missing session.
//   - GET /instances, which a start needs, reads as the session's principal.
//   - GET /sessions, GET /sessions/search and /sessions/deep-search, and
//     GET /sessions/{id} with its /messages and /continuations read as the
//     session's principal (serveSessionReadingAgent),
//     so an agent can find and read past sessions on its own server.
//
// The routes that take this are marked by sessionAgentAccess on their rule in
// RouteAccessRules. Every other route refuses the token as before.

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/server/routeaccess"

	"github.com/kayushkin/llm-bridge-server/internal/access/login"

	"github.com/kayushkin/llm-bridge-server/internal/access/requestcaller"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"

	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// serveDelegatingAgent authorizes a request carrying a session posting token
// on a route whose rule names sessionAgentAccess, and dispatches it.
func (s *Server) serveDelegatingAgent(w http.ResponseWriter, r *http.Request, pattern string, rule routeaccess.RouteAccessRule) {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(token) == "" {
		httpjson.WriteJSONError(w, http.StatusUnauthorized, "invalid_session_posting_token",
			"the Authorization header must be \"Bearer <session posting token>\"")
		return
	}
	agentSession, credentialError := s.login.VerifiedPostingSession(token)
	if credentialError != nil {
		credentialError.Write(w)
		return
	}
	agentSessionID := agentSession.SessionID
	// An agent whose session has ended has no business driving anything: a
	// token left in its transcript must not start, send to, stop or read its
	// delegates. A run_command button a person pressed is the exception while
	// it runs: its shell holds the session's token (runShellForSessionAction),
	// and a chat session sits in completed between turns, which is when
	// buttons are pressed.
	if slices.Contains(login.SessionStatesThatEndSessionAgentTokens, msg.SessionState(agentSession.State)) {
		buttonRunning, err := s.store.SessionHasRunningCommandAction(agentSessionID)
		if err != nil {
			httpjson.WriteJSONError(w, http.StatusInternalServerError, "session_actions_unreadable", fmt.Sprintf(
				"could not read whether session %s has a button running: %v", agentSessionID, err))
			return
		}
		if !buttonRunning {
			httpjson.WriteJSONError(w, http.StatusForbidden, "delegating_session_ended", fmt.Sprintf(
				"session %s is %s, so its agent may not start or drive delegates", agentSessionID, agentSession.State))
			return
		}
	}

	caller := requestcaller.Caller{}
	if agentSession.PrincipalID != "" {
		principalCaller, credentialError := s.CallerForPrincipalID(r.Context(), agentSession.PrincipalID, "the session the posting token names runs as")
		if credentialError != nil {
			credentialError.Write(w)
			return
		}
		caller, credentialError = s.administratorOnlyIfSessionPeerIsOne(r.Context(), principalCaller, agentSessionID)
		if credentialError != nil {
			credentialError.Write(w)
			return
		}
	}
	if rule.SessionAgentAccess == routeaccess.SessionAgentReadsSessions {
		s.serveSessionReadingAgent(w, r, pattern, rule, agentSession, caller)
		return
	}
	caller.DelegatingAgentOfSessionID = agentSessionID

	switch rule.SessionAgentAccess {
	case routeaccess.SessionAgentCreatesItsDelegate:
	case routeaccess.SessionAgentReachesItsDelegate, routeaccess.SessionAgentReachesItsDelegateOrItself:
		targetSessionID, err := pathValueForPattern(pattern, r.URL.EscapedPath(), rule.OwnedResourcePathValueName)
		if err != nil {
			httpjson.WriteJSONError(w, http.StatusInternalServerError, "route_rule_invalid", err.Error())
			return
		}
		ownSession := rule.SessionAgentAccess == routeaccess.SessionAgentReachesItsDelegateOrItself && targetSessionID == agentSessionID
		if !ownSession && !s.sessionIsDelegateOf(targetSessionID, agentSessionID) {
			http.Error(w, "session not found", http.StatusNotFound)
			return
		}
	case routeaccess.SessionAgentReadsCatalog:
	case routeaccess.SessionAgentUsesPeerMessaging:
		if requestcaller.RequestCameThroughPublicProxy(r) {
			httpjson.WriteJSONError(w, http.StatusForbidden, "session_posting_token_not_public", fmt.Sprintf(
				"%s takes a session posting token only from this server's own harness children, never through the public proxy", pattern))
			return
		}
		if agentSession.PrincipalID != "" && !caller.IsAdministrator {
			httpjson.WriteJSONError(w, http.StatusForbidden, "peer_messaging_needs_an_administrator", fmt.Sprintf(
				"session %s runs as %s, who is not an administrator here, so its agent may not message connected servers", agentSessionID, agentSession.PrincipalID))
			return
		}
	default:
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "route_rule_invalid", fmt.Sprintf(
			"route %q lets a session's agent in with a kind of access this server does not handle", pattern))
		return
	}
	s.mux.ServeHTTP(w, requestcaller.WithCaller(r, caller))
}

// sessionIsDelegateOf reports whether the session exists and managerSessionID
// started it under itself.
func (s *Server) sessionIsDelegateOf(sessionID, managerSessionID string) bool {
	session, err := s.store.GetSession(sessionID)
	return err == nil && session.ManagerSessionID == managerSessionID
}

// serveSessionReadingAgent answers a read-only session route for a session's
// agent. Who the agent reads as is decided the way every other caller's is:
//
//   - a session that runs with no principal — every session on a server one
//     operator runs alone — reads as the internal service, as the operator's
//     own tools do: every session, and search across them;
//   - a session with a principal reads through serveAsCaller as that
//     principal, carrying the connected server it was started through when it
//     was, so the session scope and observe grants apply exactly as they do to
//     that principal's own requests, and search (which cannot be narrowed) is
//     refused unless the principal is an administrator.
//
// The token reaches this server only from its own harness children, so a
// request that came through the public reverse proxy is refused before
// anything is read.
func (s *Server) serveSessionReadingAgent(w http.ResponseWriter, r *http.Request, pattern string, rule routeaccess.RouteAccessRule, agentSession *store.Session, caller requestcaller.Caller) {
	if requestcaller.RequestCameThroughPublicProxy(r) {
		httpjson.WriteJSONError(w, http.StatusForbidden, "session_posting_token_not_public", fmt.Sprintf(
			"%s takes a session posting token only from this server's own harness children, never through the public proxy", pattern))
		return
	}
	if agentSession.PrincipalID == "" {
		s.mux.ServeHTTP(w, requestcaller.WithCaller(r, requestcaller.Caller{}))
		return
	}
	origin, throughPeer, err := s.store.SessionPeerOriginOfLineage(agentSession.SessionID)
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "session_peer_origin_unreadable", err.Error())
		return
	}
	if throughPeer {
		peer, credentialError := s.CallerForPrincipalID(r.Context(), origin.PeerPrincipalID, "the peer session "+agentSession.SessionID+" was started through is")
		if credentialError != nil {
			credentialError.Write(w)
			return
		}
		caller.Peer = &requestcaller.Peer{
			PeerPrincipalID:       origin.PeerPrincipalID,
			PeerIsAdministrator:   peer.IsAdministrator,
			RemoteUserPrincipalID: origin.RemotePrincipalID,
		}
	}
	s.serveAsCaller(w, r, pattern, rule, caller)
}

// administratorOnlyIfSessionPeerIsOne holds a caller acting for a session's
// agent to the peer that session was started through, if any. A session a
// connected server started for one of its users acts within the peer's grants
// as well as its principal's, so its agent is an administrator here only when
// both are: a peer user mapped to a local administrator through a peer that is
// not one gets no administrator's reach through its agent's token.
func (s *Server) administratorOnlyIfSessionPeerIsOne(ctx context.Context, caller requestcaller.Caller, agentSessionID string) (requestcaller.Caller, *requestcaller.CredentialError) {
	if !caller.IsAdministrator {
		return caller, nil
	}
	origin, throughPeer, err := s.store.SessionPeerOriginOfLineage(agentSessionID)
	if err != nil {
		return requestcaller.Caller{}, requestcaller.NewCredentialError(http.StatusInternalServerError, "session_peer_origin_unreadable", err.Error())
	}
	if throughPeer {
		peer, credentialError := s.CallerForPrincipalID(ctx, origin.PeerPrincipalID, "the peer session "+agentSessionID+" was started through is")
		if credentialError != nil {
			return requestcaller.Caller{}, credentialError
		}
		caller.IsAdministrator = peer.IsAdministrator
	}
	return caller, nil
}
