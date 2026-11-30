package main

import (
	"io"
	"strings"
	"testing"
)

// A job sets its service principal token on purpose, so it wins even where a
// session token is also in the environment, and the session runs as the
// principal the job names.
func TestBridgeCredentialOf_AServicePrincipalTokenWins(t *testing.T) {
	credential, err := bridgeCredentialOf("service-token", "session-token", testSessionPrincipalID)
	if err != nil {
		t.Fatalf("bridgeCredentialOf: %v", err)
	}
	if credential.token != "service-token" || credential.startSessionsAsPrincipalID != testSessionPrincipalID || credential.sessionRunsAsCallingPrincipal {
		t.Errorf("credential = %+v, want the service token, starting sessions as %s", credential, testSessionPrincipalID)
	}
}

// An agent running ask from its session's shell holds only its session's own
// principal token; ask sends that, and a new session runs as that principal.
func TestBridgeCredentialOf_ASessionTokenAloneStartsSessionsAsItsOwnPrincipal(t *testing.T) {
	credential, err := bridgeCredentialOf("", "session-token", "")
	if err != nil {
		t.Fatalf("bridgeCredentialOf: %v", err)
	}
	if credential.token != "session-token" || credential.startSessionsAsPrincipalID != "" || !credential.sessionRunsAsCallingPrincipal {
		t.Errorf("credential = %+v, want the session token, starting sessions as its own principal", credential)
	}
}

// A session token with a principal named still names it: the bridge decides
// whether the token's principal may start sessions as that one.
func TestBridgeCredentialOf_ASessionTokenKeepsANamedPrincipal(t *testing.T) {
	credential, err := bridgeCredentialOf("", "session-token", testSessionPrincipalID)
	if err != nil {
		t.Fatalf("bridgeCredentialOf: %v", err)
	}
	if credential.startSessionsAsPrincipalID != testSessionPrincipalID || credential.sessionRunsAsCallingPrincipal {
		t.Errorf("credential = %+v, want sessions started as %s", credential, testSessionPrincipalID)
	}
}

func TestBridgeCredentialOf_NoTokenIsRefused(t *testing.T) {
	_, err := bridgeCredentialOf("", "", testSessionPrincipalID)
	if err == nil || !strings.Contains(err.Error(), "LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN") || !strings.Contains(err.Error(), "LLM_BRIDGE_PRINCIPAL_TOKEN") {
		t.Fatalf("err = %v, want a refusal naming both variables", err)
	}
}

// With a session's own token, the create names no principal, so the bridge
// starts the session as the token's principal.
func TestRunAsk_WithASessionTokenTheCreateNamesNoPrincipal(t *testing.T) {
	srv := newInstanceServer(t, 200, oneLocalClaudeCode)
	c := newStarter()
	cfg := baseConfig(srv.URL)
	cfg.sessionPrincipalID = ""
	cfg.sessionRunsAsCallingPrincipal = true

	if _, err := runAsk(cfg, c.start, io.Discard); err != nil {
		t.Fatalf("runAsk: %v", err)
	}
	if len(c.turns) != 1 {
		t.Fatalf("started %d turns, want 1", len(c.turns))
	}
	if got := c.turns[0].Create.PrincipalID; got != "" {
		t.Errorf("Create.PrincipalID = %q, want empty so the bridge starts the session as the token's principal", got)
	}
}
