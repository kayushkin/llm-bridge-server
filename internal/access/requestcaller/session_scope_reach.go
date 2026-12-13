package requestcaller

import "github.com/kayushkin/llm-bridge-server/internal/store"

// SessionLineage is the bridge store as a session scope reads it: a session,
// and the connected server its lineage was started through.
type SessionLineage interface {
	GetSession(sessionID string) (*store.Session, error)
	SessionPeerOriginOfLineage(sessionID string) (store.SessionPeerOrigin, bool, error)
}

// Reaches reports whether a session is one the scope reaches. A lineage that
// cannot be read reaches nothing.
func (scope SessionScope) Reaches(lineage SessionLineage, session *store.Session) bool {
	if session == nil {
		return false
	}
	if scope.PrincipalID != "" && session.PrincipalID == scope.PrincipalID &&
		(scope.ThroughPeerPrincipalID == "" || startedThroughPeer(lineage, session.SessionID, scope.ThroughPeerPrincipalID)) {
		return true
	}
	return scope.AlsoStartedThroughPeerPrincipalID != "" && startedThroughPeer(lineage, session.SessionID, scope.AlsoStartedThroughPeerPrincipalID)
}

// startedThroughPeer reports whether the session's lineage was started through
// the peer principal.
func startedThroughPeer(lineage SessionLineage, sessionID, peerPrincipalID string) bool {
	origin, found, err := lineage.SessionPeerOriginOfLineage(sessionID)
	return err == nil && found && origin.PeerPrincipalID == peerPrincipalID
}

// ReachesSessionID is Reaches for a session id.
func (scope SessionScope) ReachesSessionID(lineage SessionLineage, sessionID string) bool {
	session, err := lineage.GetSession(sessionID)
	return err == nil && scope.Reaches(lineage, session)
}
