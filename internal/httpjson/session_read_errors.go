package httpjson

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
)

// WriteSessionReadError answers a failed store.GetSession. Only a missing row
// is the bridge's 404 "session not found": clients such as orchestrator and
// voice-intake read that body as "this session does not exist" and act on it,
// so a locked or closed database must not send it. Any other error is a 500
// that names the session and the error, and is logged.
func WriteSessionReadError(w http.ResponseWriter, sessionID string, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	log.Printf("read session %s: %v", sessionID, err)
	http.Error(w, fmt.Sprintf("read session %s: %v", sessionID, err), http.StatusInternalServerError)
}
