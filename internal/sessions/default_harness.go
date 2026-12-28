package sessions

import (
	"context"
	"errors"
	"fmt"

	"github.com/kayushkin/llm-bridge-server/internal/agents/models"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// The harness of a session whose creator named neither a harness nor an
// instance follows the model: the first model of what it asked to run on, or
// of the registry's default role, that has an instance and whose subscription
// is not used up (Router.ChooseForSession). So changing the default role moves
// the work nobody placed, and a used-up plan sends it to the next maker's
// model instead of failing it.

// DefaultHarness is the harness of a session that asks for nothing at all.
func (s *Service) DefaultHarness(ctx context.Context) (msg.Harness, error) {
	return s.harnessForNewSession(ctx, &store.Session{})
}

// harnessForNewSession reads what session, not created yet, asks to run on in
// the order model_selection.go decides its model: its own choice, then its
// bundle's. The per-harness defaults have no say, since there is no harness.
func (s *Service) harnessForNewSession(ctx context.Context, session *store.Session) (msg.Harness, error) {
	router := s.OneShotRouter()
	if router == nil {
		return "", errors.New("name a harness: this server has no model router to choose one with")
	}
	settings, err := modelSettingsOf(session)
	if err != nil {
		return "", err
	}
	requested := settings.model
	if requested == "" {
		bundle, err := s.sessionBundleResolution(ctx, session)
		if err != nil {
			return "", err
		}
		if bundle != nil {
			requested = bundle.Model
		}
	}
	if requested == "" {
		requested = models.RoleDefault
	}
	_, instance, err := router.ChooseForSession(ctx, requested)
	if err != nil {
		return "", fmt.Errorf("name a harness: %w", err)
	}
	return instance.HarnessType, nil
}
