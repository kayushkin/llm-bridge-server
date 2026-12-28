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

// The effort, persistent mode and speed of a session depend on its model: each
// one takes its own efforts, few have persistent mode, and not all have a
// service tier beside standard speed. The harness's own program says which
// (harness_model_lists, read by harnesstasks). So
//
//   - persistent mode or a service tier asked for, and an effort asked for by
//     itself, are refused when the model does not take them;
//   - an effort sent along with a model, and a setting the session has already
//     or gets from a default, follow the model: the effort goes down to the
//     closest one the model takes, persistent mode goes off, and the speed goes
//     back to standard. The chat's line about the change says so. (A new chat
//     sends its model and its saved default effort in one request, and must not
//     lose both over the effort.)
//
// A harness that gives no list, and a model its list does not hold, take any
// effort, as they did before there were lists. They never take persistent mode
// or a service tier: a session left working for hours must be one somebody
// confirmed can, and a harness told a speed its model lacks says nothing and
// runs at standard. A list read by a wrapper from before there were service
// tiers says nothing about them, and then any is taken until the list is read
// again.

// errSettingNotTakenByModel marks a setting asked for by name that the
// session's model does not take.
var errSettingNotTakenByModel = errors.New("the model does not take this setting")

// errPersonChoosesPaidSpeed marks a service tier outside the login's plan that
// an agent asked for.
var errPersonChoosesPaidSpeed = errors.New("an agent may not choose a speed the plan does not cover")

// checkAgentMayChooseSpeed refuses the session's service tier when the plan
// does not cover it and the agent of agentOfSessionID, empty for a person or a
// service, is who asked for it: every call at such a tier is paid for in
// credits, which is the person's to decide.
func (s *Service) checkAgentMayChooseSpeed(agentOfSessionID string, session *store.Session) error {
	if agentOfSessionID == "" {
		return nil
	}
	settings, err := modelSettingsOf(session)
	if err != nil || settings.serviceTier == "" {
		return err
	}
	offer, err := s.offerForModelOf(session)
	if err != nil {
		return err
	}
	tier, _ := offer.model.ServiceTier(settings.serviceTier)
	if !tier.OutsidePlan {
		return nil
	}
	return fmt.Errorf("%w: every call of %s at %s is paid for in credits; the person can choose it in the chat's settings", errPersonChoosesPaidSpeed, offer.modelName(), tier.Name)
}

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

// takesServiceTier is true for standard speed, "", which every model has.
func (offer modelOffer) takesServiceTier(id string) bool {
	if id == "" || offer.listed && offer.model.ServiceTiers == nil {
		return true
	}
	_, found := offer.model.ServiceTier(id)
	return found
}

// serviceTierName is what the chat calls a service tier of the harness's.
func (offer modelOffer) serviceTierName(id string) string {
	for _, model := range offer.list.Models {
		if tier, found := model.ServiceTier(id); found {
			return tier.Name
		}
	}
	return id
}

// checkAskedFor refuses an effort, a persistent mode or a service tier the
// model does not take. An empty effort, a persistent of false and an empty
// service tier ask for nothing the model could lack.
func (offer modelOffer) checkAskedFor(effort string, persistent bool, serviceTier string) error {
	switch {
	case effort == msg.EffortPersistent:
		return fmt.Errorf(`%w: persistent is a mode and not an effort; send "persistent": true and keep the effort`, errSettingNotTakenByModel)
	case effort != "" && !offer.takesEffort(effort):
		return fmt.Errorf("%w: %s has no effort %q; it takes %s", errSettingNotTakenByModel, offer.modelName(), effort, effortValues(offer.model))
	case persistent && !offer.model.SupportsPersistent:
		return fmt.Errorf("%w: %s", errSettingNotTakenByModel, offer.whyNotPersistent())
	case !offer.takesServiceTier(serviceTier):
		return fmt.Errorf("%w: %s", errSettingNotTakenByModel, offer.whyNotServiceTier(serviceTier))
	}
	return nil
}

func (offer modelOffer) whyNotServiceTier(id string) string {
	var with []string
	for _, model := range offer.list.Models {
		if _, found := model.ServiceTier(id); found {
			with = append(with, model.Name)
		}
	}
	if len(with) == 0 {
		return fmt.Sprintf("%s has no service tier %q", harnessLabel(offer.harness), id)
	}
	return fmt.Sprintf("%s has no service tier %q; on %s, %s does", offer.modelName(), id, harnessLabel(offer.harness), strings.Join(with, " and "))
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

// fitSettingsToModel changes the effort, the persistent mode and the service
// tier pinned on the session, in memory, to ones its model takes.
func (s *Service) fitSettingsToModel(session *store.Session) error {
	settings, err := modelSettingsOf(session)
	if err != nil {
		return err
	}
	if settings.effort == "" && !settings.persistent && settings.serviceTier == "" {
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
	if !offer.takesServiceTier(settings.serviceTier) {
		delete(cfg, harnessconfig.KeyServiceTier)
	}
	return harnessconfig.Replace(session, cfg)
}

// settleModelSettings makes the settings a config request leaves on the
// session, in memory, ones its model takes, or refuses the request, by the
// rules above. What changes besides goes into the request, for the running
// harness, and is answered in words, for the chat.
func (s *Service) settleModelSettings(session *store.Session, request *ConfigSessionRequest) ([]string, error) {
	if request.Model == "" && request.Effort == "" && request.Persistent == nil && request.ServiceTier == nil {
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
	serviceTierAskedFor := ""
	if request.ServiceTier != nil {
		serviceTierAskedFor = *request.ServiceTier
	}
	if err := offer.checkAskedFor(effortAskedFor, request.Persistent != nil && *request.Persistent, serviceTierAskedFor); err != nil {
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
	if followed.ServiceTier != nil {
		request.ServiceTier = followed.ServiceTier
	}
	return s.settingChangesInWords(&asked, session)
}

// harnessConfigForFork is the session's harness_config as a fork of it starts
// with: without persistent mode, and at standard speed.
func harnessConfigForFork(session *store.Session) (json.RawMessage, error) {
	settings, err := modelSettingsOf(session)
	if err != nil || !settings.persistent && settings.serviceTier == "" {
		return session.HarnessConfig, err
	}
	cfg, err := harnessconfig.Parse(session)
	if err != nil {
		return nil, err
	}
	delete(cfg, harnessconfig.KeyPersistent)
	delete(cfg, harnessconfig.KeyServiceTier)
	fork := *session
	err = harnessconfig.Replace(&fork, cfg)
	return fork.HarnessConfig, err
}

// modelSettings are the settings on a session that depend on its model.
type modelSettings struct {
	model, effort string
	persistent    bool
	// serviceTier is empty at standard speed.
	serviceTier string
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
		{harnessconfig.KeyServiceTier, &settings.serviceTier},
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
	if after.serviceTier != before.serviceTier {
		changes.ServiceTier = &after.serviceTier
	}
	return changes
}

// settingChangesInWords says which settings changed because the model did:
// before is the session as it was, with what the caller asked for on it, and
// after is the session on its new model. Another harness decides the effort
// afresh, so there only persistent mode and the speed are said.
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
	switch {
	case was.serviceTier == "" || is.serviceTier != "":
	case before.Harness == after.Harness:
		changes = append(changes, fmt.Sprintf("The speed went back to standard: %s has no %s.", offer.modelName(), offer.serviceTierName(was.serviceTier)))
	default:
		changes = append(changes, fmt.Sprintf("The speed went back to standard, where a chat starts on %s.", harnessLabel(after.Harness)))
	}
	if before.Harness == after.Harness && was.effort != is.effort && is.effort != "" {
		changes = append(changes, fmt.Sprintf("The effort went from %s to %s: %s has no %s.", was.effort, is.effort, offer.modelName(), was.effort))
	}
	return changes, nil
}
