package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/access/grants"
)

// A principal that is not an administrator reaches the multichat routes its
// can_use_messaging grants name and no others, by a login or by its session's
// agent token, and is refused every other operator route, /notes/items among
// them. This is the narrow credential scheduler_job_000142 runs with.
func TestAMessagingCapabilityGrantReachesOnlyTheRoutesItNames(t *testing.T) {
	messagingGrantKey := grants.RelationCanUseMessaging + "/" + grants.ResourceTypeMessagingCapability
	gated := newGatedTestServer(t, map[string]map[string][]string{
		firstTestPrincipalID:  {messagingGrantKey: {grants.MessagingCapabilityReadMessages, grants.MessagingCapabilitySendMessages}},
		secondTestPrincipalID: {},
	})
	cookie := gated.loginAs(t, firstTestPrincipalID)
	session := gated.createSessionAs(t, cookie, "")
	token := gated.sessionAgentTokenFor(t, session)
	ungrantedCookie := gated.loginAs(t, secondTestPrincipalID)

	readMessages := "/messaging/conversations/%21room%3Aexample.test/messages?limit=20"
	reachesTheHandler := func(response interface{ Result() *http.Response }) bool {
		code := response.Result().StatusCode
		return code != http.StatusUnauthorized && code != http.StatusForbidden
	}

	for _, route := range []struct{ method, path string }{{"GET", readMessages}, {"POST", "/messaging/messages/send"}} {
		if response := gated.requestWithBearer(t, token, route.method, route.path); !reachesTheHandler(response) {
			t.Errorf("the grant holder's session token on %s %s = %d %s, want past authorization", route.method, route.path, response.Code, response.Body)
		}
		if response := gated.requestAs(t, cookie, route.method, route.path, nil); !reachesTheHandler(response) {
			t.Errorf("the grant holder's login on %s %s = %d %s, want past authorization", route.method, route.path, response.Code, response.Body)
		}
		if response := gated.requestAs(t, ungrantedCookie, route.method, route.path, nil); response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "grant_required") {
			t.Errorf("a principal with no grant on %s %s = %d %s, want 403 grant_required", route.method, route.path, response.Code, response.Body)
		}
	}

	// A capability it was not granted, and the rest of multichat, stay shut.
	if response := gated.requestWithBearer(t, token, "GET", "/messaging/conversations"); response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "grant_required") {
		t.Errorf("the grant holder on a capability it lacks = %d %s, want 403 grant_required", response.Code, response.Body)
	}
	if response := gated.requestWithBearer(t, token, "GET", "/messaging/contacts"); response.Code != http.StatusUnauthorized {
		t.Errorf("the grant holder's session token on an operator-only multichat route = %d %s, want 401", response.Code, response.Body)
	}
	for _, path := range []string{"/notes/items", "/issues/items", "/scheduler/api/jobs"} {
		if response := gated.requestWithBearer(t, token, "GET", path); response.Code != http.StatusUnauthorized || !strings.Contains(response.Body.String(), "authorization_header_not_accepted") {
			t.Errorf("the grant holder's session token on %s = %d %s, want 401 authorization_header_not_accepted", path, response.Code, response.Body)
		}
		if response := gated.requestAs(t, cookie, "GET", path, nil); response.Code != http.StatusForbidden {
			t.Errorf("the grant holder's login on %s = %d %s, want 403", path, response.Code, response.Body)
		}
	}

	// The token stays on this host.
	if response := gated.requestWithBearerThroughPublicProxy(t, token, "GET", readMessages); response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "session_agent_token_not_public") {
		t.Errorf("the grant holder's session token through the public proxy = %d %s, want 403 session_agent_token_not_public", response.Code, response.Body)
	}

	// An administrator needs no grant.
	if response := gated.requestAsAdministrator(t, "GET", "/messaging/conversations", nil); !reachesTheHandler(response) {
		t.Errorf("an administrator on GET /messaging/conversations = %d %s, want past authorization", response.Code, response.Body)
	}
}
