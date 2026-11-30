package httpjson

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWriteSessionReadErrorAnswers404OnlyForAMissingRow(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		wantStatus int
		wantMiss   bool
	}{
		{"missing row", sql.ErrNoRows, http.StatusNotFound, true},
		{"wrapped missing row", fmt.Errorf("scan: %w", sql.ErrNoRows), http.StatusNotFound, true},
		{"database locked", errors.New("database is locked (5) (SQLITE_BUSY)"), http.StatusInternalServerError, false},
		{"database closed", sql.ErrConnDone, http.StatusInternalServerError, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			WriteSessionReadError(w, "br_1", c.err)
			if w.Code != c.wantStatus {
				t.Fatalf("status %d, want %d", w.Code, c.wantStatus)
			}
			saysMiss := strings.TrimSpace(w.Body.String()) == "session not found"
			if saysMiss != c.wantMiss {
				t.Fatalf("body %q: says session not found = %v, want %v", w.Body.String(), saysMiss, c.wantMiss)
			}
			if !c.wantMiss && !strings.Contains(w.Body.String(), "br_1") {
				t.Fatalf("body %q does not name the session", w.Body.String())
			}
		})
	}
}
