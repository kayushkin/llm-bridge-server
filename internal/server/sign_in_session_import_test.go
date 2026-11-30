package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/access/signin"

	_ "modernc.org/sqlite"
)

// A browser signed in to the standalone sign-in-store before the landing
// stays signed in after it. The standalone store sets cookie sign_in_session
// to a random secret for the whole cookie domain and keeps only the secret's
// SHA-256 in hex; nothing signs the cookie, so no key has to move. The import
// copies the hash byte for byte, and the bridge reads the same cookie name.
func TestASessionTheStandaloneStoreIssuedSignsInThroughTheBridgeAfterTheImport(t *testing.T) {
	test := newAccessTestServer(t)
	ctx := context.Background()

	// The standalone store's own schema, and a session row written the way
	// it writes one: the cookie's value is the secret, the row its hash.
	schema, err := os.ReadFile(filepath.Join("..", "access", "signin", "testdata", "standalone_schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "sign-in-store.db")
	standalone, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := standalone.Exec(string(schema)); err != nil {
		t.Fatalf("standalone schema: %v", err)
	}
	const cookieValue = "a-made-up-session-secret-from-the-standalone-store"
	sum := sha256.Sum256([]byte(cookieValue))
	if _, err := standalone.Exec(`INSERT INTO sign_in_links VALUES (1, 'spent', ?, 'host_shell', '', 1800000000, 1800604800, 1800000100, 'session_000001')`, accessTestMemberID); err != nil {
		t.Fatal(err)
	}
	if _, err := standalone.Exec(`INSERT INTO sessions VALUES (1, ?, ?, 'sign_in_link', 'sign_in_link_000001', 1800000100, 4000000000, 1800000500, 0, '', '', 'Firefox', '203.0.113.7')`,
		hex.EncodeToString(sum[:]), accessTestMemberID); err != nil {
		t.Fatal(err)
	}
	standalone.Close()

	if _, err := signin.ImportStandaloneDatabase(ctx, test.signInDatabase, path); err != nil {
		t.Fatalf("import: %v", err)
	}

	// The cookie as a browser sends it back: name and value, nothing else.
	request := httptest.NewRequest("GET", "/sign-in/session", nil)
	request.Header.Set("Cookie", "sign_in_session="+cookieValue)
	answer := serve(test.server, request)
	if answer.Code != http.StatusOK || !strings.Contains(answer.Body.String(), accessTestMemberID) {
		t.Fatalf("GET /sign-in/session with the standalone store's cookie = %d %s, want 200 naming %s", answer.Code, answer.Body, accessTestMemberID)
	}
	if got := answer.Header().Get(signin.SignedInPrincipalHeader); got != accessTestMemberID {
		t.Fatalf("%s = %q, want %s", signin.SignedInPrincipalHeader, got, accessTestMemberID)
	}
	if signin.SessionCookieName != "sign_in_session" {
		t.Fatalf("the bridge's cookie is %q; the standalone store's is sign_in_session", signin.SessionCookieName)
	}

	// A cookie the standalone store never issued is still refused.
	request = httptest.NewRequest("GET", "/sign-in/session", nil)
	request.Header.Set("Cookie", "sign_in_session=not-a-session")
	if refused := serve(test.server, request); refused.Code != http.StatusUnauthorized {
		t.Fatalf("an unknown cookie = %d %s, want 401", refused.Code, refused.Body)
	}
}
