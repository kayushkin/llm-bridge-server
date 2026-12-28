package sessions

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"

	"github.com/kayushkin/llm-bridge/msg"
)

// Canonical types — defined in llm-bridge/msg/server.go.
// DO NOT define new request/response types here. Add them to msg/ instead,
// then run generate-ts.sh so the TypeScript frontend stays in sync.
type (
	BridgePrefs     = msg.BridgePrefs
	HarnessDefaults = msg.HarnessDefaults
)

type BridgePrefsStore struct {
	Mu   sync.RWMutex
	Data BridgePrefs
	path string
}

func NewBridgePrefsStore(path string) *BridgePrefsStore {
	s := &BridgePrefsStore{path: path}
	s.load()
	return s
}

func (s *BridgePrefsStore) load() {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("bridge-prefs load error: %v", err)
		}
		return
	}
	if err := json.Unmarshal(data, &s.Data); err != nil {
		log.Printf("bridge-prefs parse error: %v", err)
		return
	}
	// One-shot legacy migration: bypass_permissions=true → permission_mode=bypass.
	// Only fires when permission_mode is unset; preserves the user's intent
	// and stops writing the legacy field thereafter.
	if s.Data.PermissionMode == "" && s.Data.BypassPermissions {
		s.Data.PermissionMode = msg.PermissionModeBypass
	}
	// Always drop the legacy field on save (next save will be without it).
	s.Data.BypassPermissions = false
}

func (s *BridgePrefsStore) save() {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		log.Printf("bridge-prefs mkdir error: %v", err)
		return
	}
	data, err := json.MarshalIndent(s.Data, "", "  ")
	if err != nil {
		log.Printf("bridge-prefs marshal error: %v", err)
		return
	}
	if err := os.WriteFile(s.path, data, 0644); err != nil {
		log.Printf("bridge-prefs write error: %v", err)
	}
}

func (s *BridgePrefsStore) Get() BridgePrefs {
	s.Mu.RLock()
	defer s.Mu.RUnlock()
	return s.Data
}

// SetPermissionMode writes the global permission_mode unambiguously (no
// merge semantics — every call overwrites). Used by the dedicated
// /bridge/permission-mode endpoint, which needs to set any of the three
// values explicitly without the partial-update logic in set() blanking
// the field when callers send an empty string.
func (s *BridgePrefsStore) SetPermissionMode(mode string) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	s.Data.PermissionMode = mode
	s.Data.BypassPermissions = false // legacy field stops being written
	s.save()
}

// set folds a partial record onto the stored one. Every string field here
// treats "" as "not sent", which is what lets a caller PUT one field without
// blanking the rest.
func (s *BridgePrefsStore) set(prefs BridgePrefs) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if prefs.LastHarness != "" {
		s.Data.LastHarness = prefs.LastHarness
	}
	if prefs.LastInstanceID != "" {
		// The recent list is kept here and nowhere else: a caller's own
		// recent_instance_ids is not read, so two pages writing a pick each
		// cannot overwrite one another's history.
		s.Data.RecentInstanceIDs = msg.RecentInstanceIDsAfterPick(s.Data.RecentInstanceIDs, s.Data.LastInstanceID, prefs.LastInstanceID)
		s.Data.LastInstanceID = prefs.LastInstanceID
		// A pick of an instance is a pick of that instance, even from a page
		// that does not know the New button can also place by first message.
		s.Data.NewChatPlacement = msg.NewChatPlacementInstance
	}
	if prefs.NewChatPlacement != "" {
		s.Data.NewChatPlacement = prefs.NewChatPlacement
	}
	if prefs.LastInstance != nil {
		if s.Data.LastInstance == nil {
			s.Data.LastInstance = make(map[string]string)
		}
		for k, v := range prefs.LastInstance {
			if v == "" {
				delete(s.Data.LastInstance, k)
			} else {
				s.Data.LastInstance[k] = v
			}
		}
	}
	if prefs.LastSession != nil {
		if s.Data.LastSession == nil {
			s.Data.LastSession = make(map[string]string)
		}
		for k, v := range prefs.LastSession {
			if v == "" {
				delete(s.Data.LastSession, k)
			} else {
				s.Data.LastSession[k] = v
			}
		}
	}
	if prefs.Defaults != nil {
		if s.Data.Defaults == nil {
			s.Data.Defaults = make(map[string]HarnessDefaults)
		}
		for k, v := range prefs.Defaults {
			s.Data.Defaults[k] = v
		}
	}
	s.save()
}

// HandleGetBridgePrefs answers the stored record.
func (s *Service) HandleGetBridgePrefs(w http.ResponseWriter, r *http.Request) {
	prefs := s.BridgePrefs.Get()
	if prefs.LastHarness == "" && prefs.LastInstanceID == "" {
		// Nobody has started a chat yet. With no harness to name, the page
		// offers the ones it finds and the person picks.
		if decided, err := s.DefaultHarness(r.Context()); err != nil {
			log.Printf("[bridge-prefs] ERROR no harness to offer for the first chat: %v", err)
		} else {
			prefs.LastHarness = string(decided)
			prefs.NewChatPlacement = msg.NewChatPlacementFirstMessage
		}
	}
	httpjson.WriteJSON(w, prefs)
}

// HandlePutBridgePrefs folds a partial record onto the stored one (set).
func (s *Service) HandlePutBridgePrefs(w http.ResponseWriter, r *http.Request) {
	var prefs BridgePrefs
	if err := json.NewDecoder(r.Body).Decode(&prefs); err != nil {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}
	if prefs.NewChatPlacement != "" && !slices.Contains(msg.NewChatPlacements(), prefs.NewChatPlacement) {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "unknown_new_chat_placement",
			fmt.Sprintf("new_chat_placement %q is not one of %v", prefs.NewChatPlacement, msg.NewChatPlacements()))
		return
	}
	s.BridgePrefs.set(prefs)
	httpjson.WriteJSON(w, bridgePrefsSaved{Status: "ok"})
}

type bridgePrefsSaved struct {
	Status string `json:"status"`
}
