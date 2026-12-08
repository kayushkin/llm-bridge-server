package conversationarchives

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/httproutes"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// Mount registers the conversation archive's routes: a pass, an import, and
// the list of archives. All three are operator routes.
func (s *Service) Mount(mux httproutes.Mux) {
	mux.HandleFunc("POST /conversation-archives/passes", s.handleArchivePass)
	mux.HandleFunc("POST /conversation-archives/imports", s.handleImport)
	mux.HandleFunc("GET /conversation-archives", s.handleListArchives)
}

// ArchivePassesAnswer is one pass per archivable harness.
type ArchivePassesAnswer struct {
	Passes []ArchivePassResult `json:"passes"`
}

// writePassAnswer answers 200 when every conversation was archived or left
// for having changed, and 500 with the same body when any failed or the pass
// stopped early, so a scheduler job that calls this shows the run as failed.
func writePassAnswer(w http.ResponseWriter, answer ArchivePassesAnswer) {
	for _, pass := range answer.Passes {
		if len(pass.Failures) > 0 || pass.StoppedEarly != "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			if err := json.NewEncoder(w).Encode(answer); err != nil {
				log.Printf("[conversation-archive] ERROR write the answer of a failed pass: %v", err)
			}
			return
		}
	}
	httpjson.WriteJSON(w, answer)
}

func writePassError(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrPassAlreadyRunning) {
		httpjson.WriteJSONError(w, http.StatusConflict, "archive_pass_running", err.Error())
		return
	}
	httpjson.WriteJSONError(w, http.StatusInternalServerError, "archive_pass_failed", err.Error())
}

// handleArchivePass archives every conversation on this machine none of
// whose files changed in conversation_archives.untouched_days. It runs
// while the request is open; a caller that goes away stops it between
// conversations, and the next pass carries on.
func (s *Service) handleArchivePass(w http.ResponseWriter, r *http.Request) {
	days := s.Settings.Integer(config.SettingConversationArchiveUntouchedDays)
	if days <= 0 {
		httpjson.WriteJSONError(w, http.StatusConflict, "archive_passes_off",
			fmt.Sprintf("%s is %d; set it to a number of days to archive conversations", config.SettingConversationArchiveUntouchedDays, days))
		return
	}
	now := time.Now().UTC()
	answer := ArchivePassesAnswer{Passes: []ArchivePassResult{}}
	for _, h := range archivableHarnesses {
		result, err := s.runArchivePass(r.Context(), archivePassRequest{harness: h, untouchedSince: now.AddDate(0, 0, -days),
			archivedAt: now, origin: store.ConversationArchiveOriginArchivePass})
		if err != nil {
			writePassError(w, err)
			return
		}
		answer.Passes = append(answer.Passes, result)
	}
	writePassAnswer(w, answer)
}

// ImportRequest names a harness folder unpacked from files moved off this
// machine by another way, and when they were moved.
type ImportRequest struct {
	Harness                msg.Harness `json:"harness"`
	HarnessConfigDirectory string      `json:"harness_config_directory"`
	ArchivedAt             time.Time   `json:"archived_at"`
}

// handleImport archives every conversation in an unpacked folder, with the
// time the files were moved as their archive time. Each conversation's files
// are removed from that folder once archived, so an import cut short is
// carried on by asking again.
func (s *Service) handleImport(w http.ResponseWriter, r *http.Request) {
	var request ImportRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}
	if !harnessIsArchivable(request.Harness) {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "harness_not_archivable", fmt.Sprintf("the harness %q has no archive; these do: %v", request.Harness, archivableHarnesses))
		return
	}
	if request.ArchivedAt.IsZero() {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "archived_at_required", "archived_at must say when the files were moved off this machine")
		return
	}
	if !filepath.IsAbs(request.HarnessConfigDirectory) {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_harness_config_directory", "harness_config_directory must be an absolute path")
		return
	}
	if info, err := os.Stat(request.HarnessConfigDirectory); err != nil || !info.IsDir() {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_harness_config_directory", fmt.Sprintf("%s is not a folder", request.HarnessConfigDirectory))
		return
	}
	result, err := s.runArchivePass(r.Context(), archivePassRequest{harness: request.Harness, untouchedSince: time.Now().UTC(),
		harnessConfigDirectory: request.HarnessConfigDirectory, archivedAt: request.ArchivedAt.UTC(), origin: store.ConversationArchiveOriginImport})
	if err != nil {
		writePassError(w, err)
		return
	}
	writePassAnswer(w, ArchivePassesAnswer{Passes: []ArchivePassResult{result}})
}

// ConversationArchivesAnswer is a page of archives, newest first.
type ConversationArchivesAnswer struct {
	Archives []store.ConversationArchive `json:"archives"`
}

const (
	defaultArchivesListed = 100
	mostArchivesListed    = 1000
)

func (s *Service) handleListArchives(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	filter := store.ConversationArchiveFilter{HarnessSessionID: query.Get("harness_session_id"), Limit: defaultArchivesListed}
	if raw := query.Get("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > mostArchivesListed {
			httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_limit", fmt.Sprintf("limit must be between 1 and %d", mostArchivesListed))
			return
		}
		filter.Limit = limit
	}
	switch query.Get("waiting") {
	case "", "false":
	case "true":
		filter.OnlyWaiting = true
	default:
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_waiting", "waiting must be true or false")
		return
	}
	archives, err := s.Store.ListConversationArchives(filter)
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "list_failed", err.Error())
		return
	}
	httpjson.WriteJSON(w, ConversationArchivesAnswer{Archives: archives})
}
