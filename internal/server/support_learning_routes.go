package server

// The support learning store (internal/tasktracking/supportlearning), run in
// this process at /support-learning/: classification learning and support
// intelligence. It keeps its records in its own module and reads boards,
// cards, labels and decisions from issues in Go, so it is enabled after
// issues. Its caller comes from the credential request authorization
// verified, in issues' terms, as for /issues/; its routes and their rules are
// its own (supportlearningapi.Mount).

import (
	"errors"
	"net/http"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	supportlearningapi "github.com/kayushkin/llm-bridge-server/internal/tasktracking/supportlearning/api"
	supportlearningdb "github.com/kayushkin/llm-bridge-server/internal/tasktracking/supportlearning/db"
)

// supportLearningHandler is the store as this server serves it, rooted at
// the path after supportlearningapi.MountPrefix.
type supportLearningHandler struct {
	handler http.Handler
}

// EnableSupportLearning serves the support learning store from store. main
// calls it once, after EnableIssues and before the server listens; until
// then its routes answer 503 support_learning_off.
func (s *Server) EnableSupportLearning(store *supportlearningdb.Store) error {
	issues := s.kanbanStore.Load()
	if issues == nil {
		return errors.New("support learning: EnableIssues has not run, and the store reads its boards, cards and labels from issues")
	}
	storedSwitch := func(key string) supportlearningapi.Switch {
		return supportlearningapi.Switch{Enabled: func() bool { return s.settings.Boolean(key) }, SettingName: key}
	}
	api := supportlearningapi.New(store, issues.api.SupportLearningReads(), issuesModelOperations{server: s}, supportlearningapi.Switches{
		Learning:     storedSwitch(config.SettingSupportLearningClassificationEnabled),
		Promotion:    storedSwitch(config.SettingSupportLearningClassificationPromotionEnabled),
		Intelligence: storedSwitch(config.SettingSupportLearningIntelligenceEnabled),
	})
	s.supportLearning.Store(&supportLearningHandler{handler: api.Handler()})
	return nil
}

// serveSupportLearning answers /support-learning/<rest> with the store's
// /<rest>, as the verified caller.
func (s *Server) serveSupportLearning(w http.ResponseWriter, r *http.Request) {
	served := s.supportLearning.Load()
	if served == nil {
		httpjson.WriteJSONError(w, http.StatusServiceUnavailable, "support_learning_off", "the support learning store is off: EnableSupportLearning was never called on this server")
		return
	}
	s.serveAsIssuesCaller(w, r, supportlearningapi.MountPrefix, "support-learning", served.handler)
}
