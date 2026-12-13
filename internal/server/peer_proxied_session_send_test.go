package server

import (
	"net/http"
	"testing"

	"github.com/kayushkin/llm-bridge/msg"
)

// TestAnAdministratorDrivesTheirSessionThroughAPeerThatIsNoAdministrator is
// an administrator on one server starting a session on another through a
// connection that holds only the run_sessions level there, then sending it a
// message and reading it, all through the connection proxy. The start names
// the administrator to the other server and runs as the principal they are
// mapped to there. The later calls name no user, so they act as the link
// alone, which reaches the sessions any of its users started through it; until
// 2026-12-12 the send answered 404.
func TestAnAdministratorDrivesTheirSessionThroughAPeerThatIsNoAdministrator(t *testing.T) {
	buildMockHarnessOnPath(t)
	accepting, initiating, acceptingID, initiatingID := connectedPairByDialingOut(t)
	decodeAnswer[msg.PeerAccessLevel](t, accepting.requestAsAdministrator(t, "POST", "/peer-access-levels/run_sessions/provision", map[string]any{}),
		http.StatusCreated, "provision run_sessions")
	grant := decodeAnswer[msg.PeerGrant](t, accepting.requestAsAdministrator(t, "POST", "/peer-connections/"+acceptingID+"/grant", map[string]any{"level": "run_sessions"}),
		http.StatusCreated, "grant run_sessions")
	if accepting.directory.isAdministrator(grant.PeerPrincipalID) {
		t.Fatalf("the peer at run_sessions is an administrator: %+v", grant)
	}
	// What the run_sessions level's group holds, as the fake grant store
	// answers only what a test sets.
	accepting.grants.setEffective(grant.PeerPrincipalID, "can_dispatch_on", "instance", "*")
	accepting.grants.setEffective(grant.PeerPrincipalID, "can_run_as", "agent", "*")
	accepting.grants.setEffective(grant.PeerPrincipalID, "can_use", "tool", "*")
	const localOperator = "principal_000620"
	accepting.directory.addPrincipal(localOperator, "human", true)
	decodeAnswer[msg.PeerUserMapping](t, accepting.requestAsAdministrator(t, "POST", "/peer-user-mappings", map[string]any{
		"peer_principal_id": grant.PeerPrincipalID, "remote_principal_id": administratorTestPrincipalID, "local_principal_id": localOperator,
	}), http.StatusCreated, "map the administrator")

	proxy := "/peer-connections/" + initiatingID + "/proxy"
	created := decodeAnswer[msg.ManagedSession](t, initiating.requestAsAdministrator(t, "POST", proxy+"/sessions", map[string]any{
		"type": "interactive", "purpose": "chat", "origin": "test", "harness": "mock", "instance_id": "inst_test",
	}), http.StatusCreated, "start a session through the peer")
	stopHeldPeerRequestSessionAtCleanup(t, accepting, created.SessionID)
	stored, err := accepting.server.store.GetSession(created.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.PrincipalID != localOperator {
		t.Fatalf("the session runs as %q, want %s", stored.PrincipalID, localOperator)
	}
	origin, found, err := accepting.server.store.SessionPeerOriginOfLineage(created.SessionID)
	if err != nil || !found || origin.PeerPrincipalID != grant.PeerPrincipalID || origin.RemotePrincipalID != administratorTestPrincipalID {
		t.Fatalf("the session's peer origin = %+v found=%v err=%v, want the peer %s and the remote administrator %s",
			origin, found, err, grant.PeerPrincipalID, administratorTestPrincipalID)
	}

	sent := initiating.requestAsAdministrator(t, "POST", proxy+"/sessions/"+created.SessionID+"/send", map[string]any{"message": "hang"})
	if sent.Code != http.StatusOK {
		t.Fatalf("sending to the session through the peer = %d %s, want 200", sent.Code, sent.Body)
	}
	if read := initiating.requestAsAdministrator(t, "GET", proxy+"/sessions/"+created.SessionID, nil); read.Code != http.StatusOK {
		t.Fatalf("reading the session through the peer = %d %s, want 200", read.Code, read.Body)
	}
}
