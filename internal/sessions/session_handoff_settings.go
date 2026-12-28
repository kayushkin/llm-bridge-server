package sessions

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"

	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/harnesscatalog"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/harnessconfig"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// The settings a session keeps when it is handed off. On another instance of
// the same harness it keeps all of them, and with another model there its
// effort, persistent mode and speed follow that model (settings_for_model.go).
// Another harness has its own models, efforts and tools, so there the session
// keeps its permission mode and its spend ceiling and takes the rest as a new
// session would, with persistent mode off and at standard speed, which the chat
// is told. A setting that cannot be carried over and cannot be decided afresh refuses the handoff:
// the session must not lose a restriction nobody knows it lost.

// permissionModeKey is the harness_config key of the permission mode, which
// every harness reads alike.
const permissionModeKey = "permission_mode"

// permissionModeOfOlderRows is what rows from before the permission
// vocabulary hold. The gate reads it as no mode chosen, on any harness.
const permissionModeOfOlderRows = "default"

// harnessConfigKeysDecidedAfresh are the ones a new session on another
// harness gets from its bundle, the harness's defaults and tool-store.
var harnessConfigKeysDecidedAfresh = []string{
	harnessconfig.KeyModel, harnessconfig.KeyModelSelection, harnessconfig.KeySettingLayers,
	harnessconfig.KeyEffort, harnessconfig.KeyPersistent, harnessconfig.KeyServiceTier, harnessconfig.KeyDisabledTools, harnessconfig.KeyDisabledToolsByLayer,
}

// sessionAsItWouldRunOn is the session with the harness and the settings it
// would have on instance: the same chat, nothing written. model names the
// model, as an id, an alias or a role; empty keeps the session's own on the
// same harness and takes the default on another.
func (s *Service) sessionAsItWouldRunOn(ctx context.Context, session *store.Session, instance *msg.Instance, model string) (*store.Session, error) {
	next := *session
	next.InstanceID, next.Harness = instance.ID, instance.HarnessType
	if instance.HarnessType == session.Harness {
		if model == "" {
			return &next, nil
		}
		selection, err := s.selectionFromRequested(next.Harness, model, msg.ModelSelectedBySession)
		if err != nil {
			return nil, refuseHandoff(http.StatusBadRequest, "model_unresolvable", "%v", err)
		}
		if err := writeModelSelectionIntoSession(&next, selection); err != nil {
			return nil, err
		}
		if err := s.checkHarnessRunsModel(next.Harness, string(selection.Model)); err != nil {
			return nil, err
		}
		return &next, s.fitSettingsToModel(&next)
	}

	if session.AgentID != "" {
		return nil, refuseHandoff(http.StatusConflict, "agent_cannot_change_harness",
			"the session runs as the agent %s on %s, and %s would run it without that role", session.AgentID,
			harnessLabel(session.Harness), harnessLabel(instance.HarnessType))
	}
	cfg, err := harnessconfig.Parse(session)
	if err != nil {
		return nil, err
	}
	if _, disabled := cfg[harnessconfig.KeyDisabledTools]; disabled && settingLayersPinnedOn(cfg)[msg.EffectiveSettingDisabledTools] != msg.EffectiveLayerToolStore {
		return nil, refuseHandoff(http.StatusConflict, "tool_restrictions_do_not_translate",
			"the session has tools switched off by name, and %s names its tools differently", harnessLabel(instance.HarnessType))
	}
	kept := maps.Clone(cfg)
	for _, key := range harnessConfigKeysDecidedAfresh {
		delete(kept, key)
	}
	for key, value := range kept {
		if key != permissionModeKey {
			return nil, refuseHandoff(http.StatusConflict, "setting_does_not_translate",
				"the session sets %s, which %s would not carry over from %s", key, harnessLabel(instance.HarnessType), harnessLabel(session.Harness))
		}
		var mode string
		if err := json.Unmarshal(value, &mode); err != nil {
			return nil, fmt.Errorf("harness_config.%s is not a string: %w", permissionModeKey, err)
		}
		if mode != "" && mode != permissionModeOfOlderRows && !slices.Contains(harnesscatalog.SupportedPermissionModesFor(instance.HarnessType), mode) {
			return nil, refuseHandoff(http.StatusConflict, "permission_mode_unsupported",
				"the session's permission mode is %s, which %s does not have", mode, harnessLabel(instance.HarnessType))
		}
	}
	if model != "" {
		if kept[harnessconfig.KeyModel], err = json.Marshal(model); err != nil {
			return nil, err
		}
	}
	if err := harnessconfig.Replace(&next, kept); err != nil {
		return nil, err
	}
	// true: the ceiling the session has is the session's own, and stays.
	if err := s.snapshotSessionDefaultsIntoSession(ctx, &next, true); err != nil {
		return nil, refuseHandoff(http.StatusUnprocessableEntity, "settings_not_decided", "%v", err)
	}
	decidedModel, err := modelOfSession(&next)
	if err != nil {
		return nil, err
	}
	return &next, s.checkHarnessRunsModel(next.Harness, decidedModel)
}

// modelOfSession is the registry id of the model pinned on the session, empty
// when none is.
func modelOfSession(session *store.Session) (string, error) {
	cfg, err := harnessconfig.Parse(session)
	if err != nil {
		return "", fmt.Errorf("read the model of session %s: %w", session.SessionID, err)
	}
	raw, pinned := cfg[harnessconfig.KeyModel]
	if !pinned {
		return "", nil
	}
	var model string
	if err := json.Unmarshal(raw, &model); err != nil {
		return "", fmt.Errorf("harness_config.model of session %s is not a string: %w", session.SessionID, err)
	}
	return model, nil
}

// checkHarnessRunsModel refuses a model the harness has no way to call.
func (s *Service) checkHarnessRunsModel(sessionHarness msg.Harness, modelID string) error {
	model, err := s.ModelStore().ResolveModel(modelID)
	if err != nil {
		return refuseHandoff(http.StatusBadRequest, "model_unresolvable", "read the model %q: %v", modelID, err)
	}
	if !model.Enabled {
		return refuseHandoff(http.StatusBadRequest, "model_disabled", "the model %s is switched off", model.ID)
	}
	providers := harnesscatalog.HarnessSupportedProviders[sessionHarness]
	if providers != nil && !slices.Contains(providers, model.Provider) {
		return refuseHandoff(http.StatusBadRequest, "model_not_on_harness", "%s cannot run %s, a model of %s; name one of its own models",
			harnessLabel(sessionHarness), model.ID, model.Provider)
	}
	return nil
}

// harnessesThatReadNoInjectedPrompt take their prompt from their own profile
// and read neither harness_config key it is injected under, so they could not
// be told what the chat already said.
var harnessesThatReadNoInjectedPrompt = map[msg.Harness]bool{msg.HarnessJig: true}

// checkInstanceTakesHandoffs refuses an instance no session of this kind can
// be handed to, whatever its settings.
func checkInstanceTakesHandoffs(session *store.Session, instance *msg.Instance) error {
	label := harnessLabel(instance.HarnessType)
	if !instance.Enabled {
		return refuseHandoff(http.StatusConflict, "instance_disabled", "the instance %s is switched off", instance.ID)
	}
	if reason, oneShotOnly := harnesscatalog.OneShotOnlyHarnesses[instance.HarnessType]; oneShotOnly {
		return refuseHandoff(http.StatusConflict, "harness_has_no_sessions", "%s", reason)
	}
	if harnessesThatReadNoInjectedPrompt[instance.HarnessType] {
		return refuseHandoff(http.StatusConflict, "harness_cannot_be_told_the_chat", "%s takes its prompt from its own profile, so it cannot be told what the chat already said", label)
	}
	if session.Mode == msg.SessionModePTY && !harnesscatalog.HarnessSupportsPTY[instance.HarnessType] {
		return refuseHandoff(http.StatusConflict, "pty_unsupported", "the session runs in terminal mode, which %s does not have", label)
	}
	if instance.Machine != nil && instance.Machine.Transport == msg.TransportLocal {
		if _, installed := harness.Available(instance.HarnessType); !installed {
			return refuseHandoff(http.StatusConflict, "harness_not_installed", "%s is not installed on this server's machine", label)
		}
	}
	return nil
}

func harnessLabel(sessionHarness msg.Harness) string {
	if label := harnesscatalog.HarnessMetadata[sessionHarness].Label; label != "" {
		return label
	}
	return string(sessionHarness)
}
