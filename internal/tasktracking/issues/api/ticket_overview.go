package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/db"
)

func (a *API) ticketOverview(w http.ResponseWriter, r *http.Request) {
	overview, err := a.store.TicketOverview(r.PathValue("board"), r.URL.Query().Get("window"), a.clock())
	if errors.Is(err, db.ErrTicketWindow) {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		mapDBErr(w, err)
		return
	}
	body, err := json.Marshal(overview)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// A timestamp alone misses removals, corrections and the rolling cutoff.
	tag := fmt.Sprintf(`"%x"`, sha256.Sum256(body))
	w.Header().Set("ETag", tag)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "application/json")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
}
