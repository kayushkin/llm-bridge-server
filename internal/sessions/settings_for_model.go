package sessions

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/kayushkin/llm-bridge-server/internal/sessions/harnessconfig"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge/msg"
)

// The effort and persistent mode of a session depend on its model: each one
// takes its own efforts, and few have persistent mode. The harness's own
// program says which (harness_model_lists, read by harnesstasks). So
//
//   - persistent mode asked for, and an effort asked for by itself, are
//     refused when the model does not take them;
//   - an effort sent along with a model, and a setting the session has already
//     or gets from a default, follow the model: the effort goes down to the
//     closest one the model takes, and persistent mode goes off. The chat's
//     line about the change says so. (A new chat sends its model and its saved
//     default effort in one request, and must not lose both over the effort.)
//
// A harness that gives no list, and a model its list does not hold, take any
// effort, as they did before there were lists. They never take persistent
// mode: a session left working for hours must be one somebody confirmed can.

// errSettingNotTakenByModel marks a setting asked for by name that the
// session's model does not take.
var errSettingNotTakenByModel = errors.New("the model does not take this setting")

// modelOffer is what the session's harness says about the session's model.
type modelOffer struct {
	harness msg.Harness
	modelID string
	list    msg.HarnessModelList
	model   msg.HarnessModel
	// listed is false when the harness gives no list or its list lacks the
	// model, and model is then empty.
	listed bool
}

func (s *Service) offerForModelOf(session *store.Session) (modelOffer, error) {
	modelID, err := modelOfSession(session)
	if err != nil {
		return modelOffer{}, err
	}
	lists, err := s.Store.HarnessModelLists()
	if err != nil {
		return modelOffer{}, err
	}
	offer := modelOffer{harness: session.Harness, modelID: modelID, list: lists[session.Harness]}
	offer.model, offer.listed = offer.list.Model(msg.ModelID(modelID))
	return offer, nil
}

// modelName is what the chat calls the model.
func (offer modelOffer) modelName() string {
	switch {
	case offer.listed:
		return offer.model.Name
	case offer.modelID != "":
		return offer.modelID
	}
	return harnessLabel(offer.harness)
}

// takesEffort is true too where nobody knows, and for a model with no effort
// setting, which ignores the one the session keeps for its next model.
func (offer modelOffer) takesEffort(effort string) bool {
	return !offer.listed || len(offer.model.Efforts) == 0 || offer.model.TakesEffort(effort)
}

// checkAskedFor refuses an effort or a persistent mode the model does not
// take. An empty effort and a persistent of false ask for nothing.
func (offer modelOffer) checkAskedFor(effort string, persistent bool) error {
	switch {
	case effort == msg.EffortPersistent:
		return fmt.Errorf(`%w: persistent is a mode and not an effort; send "persistent": true and keep the effort`, errSettingNotTakenByModel)
	case effort != "" && !offer.takesEffort(effort):
		return fmt.Errorf("%w: %s has no effort %q; it takes %s", errSettingNotTakenByModel, offer.modelName(), effort, effortValues(offer.model))
	case persistent && !offer.model.SupportsPersistent:
		return fmt.Errorf("%w: %s", errSettingNotTakenByModel, offer.whyNotPersistent())
	}
	return nil
}

func (offer modelOffer) whyNotPersistent() string {
	var with []string
	for _, model := range offer.list.Models {
		if model.SupportsPersistent {
			with = append(with, model.Name)
		}
	}
	if len(with) == 0 {
		return fmt.Sprintf("%s has no persistent mode", harnessLabel(offer.harness))
	}
	return fmt.Sprintf("%s has no persistent mode; on %s, %s does", offer.modelName(), harnessLabel(offer.harness), strings.Join(with, " and "))
}

func effortValues(model msg.HarnessModel) string {
	var values []string
	for _, effort := range model.Efforts {
		values = append(values, effort.Value)
	}
	return strings.Join(values, ", ")
}

// closestEffort is the highest effort the model takes that is no higher than
// the one asked for, and its lowest when all are higher. The order comes from
// a model of the same harness that takes the asked one: every program lists
// its efforts lowest first. One no model takes has no place in the order, and
// becomes the model's default, or its lowest when it names none.
func (offer modelOffer) closestEffort(effort string) string {
	lowest := offer.model.Efforts[0].Value
	for _, other := range offer.list.Models {
		position := slices.IndexFunc(other.Efforts, func(level msg.HarnessModelEffort) bool { return level.Value == effort })
		if position < 0 {
			continue
		}
		for ; position >= 0; position-- {
			if value := other.Efforts[position].Value; offer.model.TakesEffort(value) {
				return value
			}
		}
		return lowest
	}
	if offer.model.DefaultEffort != "" {
		return offer.model.DefaultEffort
	}
	return lowest
}

// fitSettingsToModel changes the effort and the persistent mode pinned on the
// session, in memory, to ones its model takes.
func (s *Service) fitSettingsToModel(session *store.Session) error {
	settings, err := modelSettingsOf(session)
	if err != nil {
		return err
	}
	if settings.effort == "" && !settings.persistent {
		return nil
	}
	offer, err := s.offerForModelOf(session)
	if err != nil {
		return err
	}
	cfg, err := harnessconfig.Parse(session)
	if err != nil {
		return err
	}
	if settings.effort != "" && !offer.takesEffort(settings.effort) {
		if cfg[harnessconfig.KeyEffort], err = json.Marshal(offer.closestEffort(settings.effort)); err != nil {
			return err
		}
	}
	if settings.persistent && !offer.model.SupportsPersistent {
		delete(cfg, harnessconfig.KeyPersistent)
	}
	return harnessconfig.Replace(session, cfg)
}

// settleModelSettings makes the settings a config request leaves on the
// session, in memory, ones its model takes, or refuses the request, by the
// rules above. What changes besides goes into the request, for the running
// harness, and is answered in words, for the chat.
func (s *Service) settleModelSettings(session *store.Session, request *ConfigSessionRequest) ([]string, error) {
	if request.Model == "" && request.Effort == "" && request.Persistent == nil {
		return nil, nil
	}
	offer, err := s.offerForModelOf(session)
	if err != nil {
		return nil, err
	}
	effortAskedFor := request.Effort
	if request.Model != "" && effortAskedFor != msg.EffortPersistent {
		effortAskedFor = ""
	}
	if err := offer.checkAskedFor(effortAskedFor, request.Persistent != nil && *request.Persistent); err != nil {
		return nil, err
	}
	asked := *session
	if err := s.fitSettingsToModel(session); err != nil {
		return nil, err
	}
	was, err := modelSettingsOf(&asked)
	if err != nil {
		return nil, err
	}
	is, err := modelSettingsOf(session)
	if err != nil {
		return nil, err
	}
	followed := was.changesFor(is)
	if followed.Effort != "" {
		request.Effort = followed.Effort
	}
	if followed.Persistent != nil {
		request.Persistent = followed.Persistent
	}
	return s.settingChangesInWords(&asked, session)
}

// harnessConfigWithoutPersistentMode is the session's harness_config as a
// fork of it starts with.
func harnessConfigWithoutPersistentMode(session *store.Session) (json.RawMessage, error) {
	settings, err := modelSettingsOf(session)
	if err != nil || !settings.persistent {
		return session.HarnessConfig, err
	}
	cfg, err := harnessconfig.Parse(session)
	if err != nil {
		return nil, err
	}
	delete(cfg, harnessconfig.KeyPersistent)
	fork := *session
	err = harnessconfig.Replace(&fork, cfg)
	return fork.HarnessConfig, err
}

// modelSettings are the settings on a session that depend on its model.
type modelSettings struct {
	model, effort string
	persistent    bool
}

func modelSettingsOf(session *store.Session) (modelSettings, error) {
	var settings modelSettings
	cfg, err := harnessconfig.Parse(session)
	if err != nil {
		return settings, fmt.Errorf("read the settings of session %s: %w", session.SessionID, err)
	}
	for _, setting := range []struct {
		key    string
		target any
	}{
		{harnessconfig.KeyModel, &settings.model},
		{harnessconfig.KeyEffort, &settings.effort},
		{harnessconfig.KeyPersistent, &settings.persistent},
	} {
		if raw, pinned := cfg[setting.key]; pinned {
			if err := json.Unmarshal(raw, setting.target); err != nil {
				return settings, fmt.Errorf("harness_config.%s of session %s is unreadable: %w", setting.key, session.SessionID, err)
			}
		}
	}
	return settings, nil
}

// changesFor is what the running harness is told when a session's settings go
// from one to the other: only what differs.
func (before modelSettings) changesFor(after modelSettings) ConfigSessionRequest {
	var changes ConfigSessionRequest
	if after.model != before.model {
		changes.Model = after.model
	}
	if after.effort != before.effort {
		changes.Effort = after.effort
	}
	if after.persistent != before.persistent {
		changes.Persistent = &after.persistent
	}
	return changes
}

// settingChangesInWords says which settings changed because the model did:
// before is the session as it was, with what the caller asked for on it, and
// after is the session on its new model. Another harness decides the effort
// afresh, so there only persistent mode is said.
func (s *Service) settingChangesInWords(before, after *store.Session) ([]string, error) {
	was, err := modelSettingsOf(before)
	if err != nil {
		return nil, err
	}
	is, err := modelSettingsOf(after)
	if err != nil {
		return nil, err
	}
	offer, err := s.offerForModelOf(after)
	if err != nil {
		return nil, err
	}
	var changes []string
	if was.persistent && !is.persistent {
		changes = append(changes, fmt.Sprintf("Persistent mode went off: %s does not have it.", offer.modelName()))
	}
	if before.Harness == after.Harness && was.effort != is.effort && is.effort != "" {
		changes = append(changes, fmt.Sprintf("The effort went from %s to %s: %s has no %s.", was.effort, is.effort, offer.modelName(), was.effort))
	}
	return changes, nil
}
