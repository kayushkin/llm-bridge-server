package sessions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/grantcheck"
	"github.com/kayushkin/llm-bridge-server/internal/harnesscatalog"

	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/sessions/harnessconfig"

	"github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/issuereads"

	"github.com/kayushkin/llm-bridge-server/internal/httpjson"

	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	issuesmodel "github.com/kayushkin/llm-bridge-server/internal/tasktracking/issues/model"
	"github.com/kayushkin/llm-bridge/msg"
)

// The effective config view: what a session is given, setting by setting,
// with the layer that decided each. Two routes serve it —
//
//	GET /sessions/{id}/effective-config   for a stored session
//	GET /effective-config?harness=…       for a session that does not exist yet
//
// — and both read the same code the spawn reads (ResolveModelSelection,
// resolveToolOffer, the grant gate's reads, the permission-mode snapshot), so
// the view cannot say one thing while the spawn does another. It reports and
// decides nothing: no config file is written, no session is created.

// inputOrigin says where a dry run's input came from, so the view attributes
// an instance chosen by a board to the board and not to the caller.
type inputOrigin struct {
	Layer  msg.EffectiveConfigLayer
	Record string
	Detail string
}

// EffectiveConfigFor computes the view for sess. origins carries, per input
// setting (principal, instance, agent, bundle), where a dry run took it from;
// a stored session's inputs were all named at create and default to
// EffectiveLayerRequest.
func (s *Service) EffectiveConfigFor(ctx context.Context, sess *store.Session, subject msg.EffectiveConfigSubject, origins map[msg.EffectiveSettingKey]inputOrigin) *msg.EffectiveConfig {
	out := &msg.EffectiveConfig{Subject: subject, Layers: msg.EffectiveConfigLayers, Warnings: []string{}}
	warn := func(format string, args ...any) { out.Warnings = append(out.Warnings, fmt.Sprintf(format, args...)) }
	add := func(setting msg.EffectiveSetting) { out.Settings = append(out.Settings, setting) }

	cfg, err := harnessconfig.Parse(sess)
	if err != nil {
		warn("harness_config could not be read, so the settings it carries are reported as unset: %v", err)
		cfg = map[string]json.RawMessage{}
	}
	var defaults msg.HarnessDefaults
	var prefs msg.BridgePrefs
	if s.BridgePrefs != nil {
		prefs = s.BridgePrefs.Get()
		defaults = prefs.Defaults[string(sess.Harness)]
	}
	harnessRecord := func(field string) string { return fmt.Sprintf("bridge-prefs.defaults.%s.%s", sess.Harness, field) }
	originOf := func(key msg.EffectiveSettingKey, fallbackDetail string) inputOrigin {
		if o, ok := origins[key]; ok {
			return o
		}
		return inputOrigin{Layer: msg.EffectiveLayerRequest, Detail: fallbackDetail}
	}

	// model
	add(s.effectiveModel(ctx, sess, cfg, harnessRecord, subject.DryRun, warn))

	// effort, max_budget, disabled_tools: decided at create by one precedence —
	// the session's own value, then its bundle, then the harness default — and
	// pinned with the layer that decided each (session_defaults.go).
	pinnedLayers := settingLayersPinnedOn(cfg)
	describePinned := func(setting *msg.EffectiveSetting, key msg.EffectiveSettingKey, sessionRecord, defaultsField, sessionDetail string) {
		layer, recorded := pinnedLayers[key]
		switch {
		case !recorded:
			setting.Layer, setting.Record, setting.Detail = msg.EffectiveLayerSession, sessionRecord, sessionDetail
			setting.Notes = append(setting.Notes, "the row predates the record of which layer set this (2026-09-18), so it is reported as the session's own")
		case layer == msg.EffectiveLayerBundle:
			setting.Layer, setting.Record = layer, fmt.Sprintf("bundle-store bundle %s", sess.BundleID)
			setting.Detail = "the creator named none, so the session's bundle decided it"
		case layer == msg.EffectiveLayerHarnessDefault:
			setting.Layer, setting.Record = layer, harnessRecord(defaultsField)
			setting.Detail = "the creator named none and the bundle names none, so the harness default on the Settings page decided it"
		default:
			setting.Layer, setting.Record, setting.Detail = layer, sessionRecord, sessionDetail
		}
		if !subject.DryRun && recorded && layer != msg.EffectiveLayerSession {
			setting.Notes = append(setting.Notes, "pinned at create; a later change to the bundle or the harness default does not move it")
		}
	}

	{
		setting := msg.EffectiveSetting{Key: msg.EffectiveSettingEffort, Layer: msg.EffectiveLayerNone, Detail: "nothing sets it; the harness runs at its own default effort"}
		if raw, ok := cfg[harnessconfig.KeyEffort]; ok {
			var effort string
			if json.Unmarshal(raw, &effort) == nil && effort != "" {
				setting.Value = effort
				describePinned(&setting, msg.EffectiveSettingEffort, "harness_config.effort", "effort", "set on the session at create or by POST /sessions/{id}/config")
			}
		}
		if defaults.Effort != "" && setting.Layer != msg.EffectiveLayerHarnessDefault && setting.Value != defaults.Effort {
			setting.Notes = append(setting.Notes, fmt.Sprintf("%s is %q and was outranked", harnessRecord("effort"), defaults.Effort))
		}
		add(setting)
	}

	{
		setting := msg.EffectiveSetting{Key: msg.EffectiveSettingPersistent, Value: false, Layer: msg.EffectiveLayerNone, Detail: "off, as it is until somebody turns it on for this session"}
		var persistent bool
		if raw, ok := cfg[harnessconfig.KeyPersistent]; ok {
			if err := json.Unmarshal(raw, &persistent); err != nil {
				warn("harness_config.persistent is unreadable: %v", err)
			}
		}
		if persistent {
			setting.Value, setting.Layer, setting.Record = true, msg.EffectiveLayerSession, "harness_config.persistent"
			setting.Detail = "turned on for the session at create or by POST /sessions/{id}/config; its turns run at the model's persistent effort in place of the effort above"
		}
		add(setting)
	}

	{
		setting := msg.EffectiveSetting{Key: msg.EffectiveSettingServiceTier, Value: "", Layer: msg.EffectiveLayerNone, Detail: "standard speed, as it is until somebody chooses another for this session"}
		var serviceTier string
		if raw, ok := cfg[harnessconfig.KeyServiceTier]; ok {
			if err := json.Unmarshal(raw, &serviceTier); err != nil {
				warn("harness_config.service_tier is unreadable: %v", err)
			}
		}
		if serviceTier != "" {
			setting.Value, setting.Layer, setting.Record = serviceTier, msg.EffectiveLayerSession, "harness_config.service_tier"
			setting.Detail = "chosen for the session at create or by POST /sessions/{id}/config; the id of one of its model's service tiers"
		}
		add(setting)
	}

	{
		setting := msg.EffectiveSetting{Key: msg.EffectiveSettingMaxBudget, Layer: msg.EffectiveLayerNone, Detail: "no ceiling"}
		_, recorded := pinnedLayers[msg.EffectiveSettingMaxBudget]
		if sess.MaxBudgetUSD > 0 || recorded {
			setting.Value = sess.MaxBudgetUSD
			describePinned(&setting, msg.EffectiveSettingMaxBudget, "sessions.max_budget_usd", "max_budget", "the session's spend ceiling; the spend-ceiling guard holds the session when it is reached")
			if sess.MaxBudgetUSD == 0 {
				setting.Notes = append(setting.Notes, "0 means no ceiling")
			}
		}
		if defaults.MaxBudget != nil && setting.Layer != msg.EffectiveLayerHarnessDefault && setting.Value != *defaults.MaxBudget {
			setting.Notes = append(setting.Notes, fmt.Sprintf("%s is %v and was outranked", harnessRecord("max_budget"), *defaults.MaxBudget))
		}
		add(setting)
	}

	{
		setting := msg.EffectiveSetting{Key: msg.EffectiveSettingDisabledTools, Layer: msg.EffectiveLayerNone, Detail: "nothing disables a built-in tool"}
		if raw, ok := cfg[harnessconfig.KeyDisabledTools]; ok {
			var tools []string
			if json.Unmarshal(raw, &tools) == nil {
				setting.Value = tools
				describePinned(&setting, msg.EffectiveSettingDisabledTools, "harness_config.disabled_tools", "disabled_tools", "built-in tools the harness is told not to offer, set on the session")
			}
		}
		var byLayer map[msg.EffectiveConfigLayer][]string
		if raw, ok := cfg[harnessconfig.KeyDisabledToolsByLayer]; ok {
			if err := json.Unmarshal(raw, &byLayer); err != nil {
				warn("harness_config.disabled_tools_by_layer could not be read: %v", err)
			}
		}
		if byLayer != nil {
			setting.Record = "harness_config.disabled_tools"
			setting.Detail = "the creator's list or the harness default, unioned with what the bundle denies and tool-store has switched off; a caller cannot give back a denied tool"
		}
		for _, contribution := range []struct {
			layer  msg.EffectiveConfigLayer
			record string
		}{
			{msg.EffectiveLayerSession, "the creator's own list"},
			{msg.EffectiveLayerBundle, fmt.Sprintf("bundle-store bundle %s denies", sess.BundleID)},
			{msg.EffectiveLayerHarnessDefault, harnessRecord("disabled_tools")},
			{msg.EffectiveLayerToolStore, "tool-store has switched off"},
		} {
			if names := byLayer[contribution.layer]; len(names) > 0 {
				setting.Notes = append(setting.Notes, fmt.Sprintf("%s: %v", contribution.record, names))
			}
		}
		if allowed, err := builtInToolAllowListPinnedOn(cfg); err != nil {
			warn("%v", err)
		} else if allowed != nil {
			setting.Notes = append(setting.Notes, fmt.Sprintf("bundle-store bundle %s restricts this session, so it is offered only these built-in tools, tool-store's enabled ones less the disabled: %v; a tool tool-store has not enabled, or has never seen, is not offered", sess.BundleID, allowed))
		}
		if len(defaults.DisabledTools) > 0 && setting.Layer == msg.EffectiveLayerSession {
			setting.Notes = append(setting.Notes, fmt.Sprintf("%s is %v; the session's own list replaces it", harnessRecord("disabled_tools"), defaults.DisabledTools))
		}
		add(setting)
	}

	{
		setting := msg.EffectiveSetting{Key: msg.EffectiveSettingDeniedReadPaths, Layer: msg.EffectiveLayerNone, Detail: "no bundle denies reading a path"}
		paths, err := harnessconfig.DeniedReadPathsPinnedOn(cfg)
		if err != nil {
			warn("%v", err)
		}
		if len(paths) > 0 {
			setting.Value = paths
			setting.Layer, setting.Record = msg.EffectiveLayerBundle, fmt.Sprintf("bundle-store bundle %s", sess.BundleID)
			setting.Detail = "Claude Code is given a Read deny rule for each, which also hides the path from Glob and Grep; the session was refused at create unless every command-running tool is off"
			if !subject.DryRun {
				setting.Notes = append(setting.Notes, "pinned into harness_config.denied_read_paths at create; a later change to the bundle does not move it")
			}
		}
		add(setting)
	}

	// permission_mode
	{
		setting := msg.EffectiveSetting{Key: msg.EffectiveSettingPermissionMode}
		globalMode := ""
		if s.BridgePrefs != nil {
			globalMode = s.PermissionGate.GlobalPermissionMode()
		}
		if raw, ok := cfg["permission_mode"]; ok {
			var mode string
			_ = json.Unmarshal(raw, &mode)
			setting.Value, setting.Record = mode, "harness_config.permission_mode"
			if subject.DryRun {
				setting.Layer = msg.EffectiveLayerGlobal
				setting.Record = "bridge-prefs.permission_mode"
				setting.Detail = "the global mode, which POST /sessions pins into the session at create"
			} else {
				setting.Layer = msg.EffectiveLayerSession
				setting.Detail = "pinned at create from the global mode unless the caller set one; the chat header changes it per session, and a later change to the global mode does not move it"
				if globalMode != "" && globalMode != mode {
					setting.Notes = append(setting.Notes, fmt.Sprintf("the global mode is now %q", globalMode))
				}
			}
		} else if globalMode != "" {
			setting.Value, setting.Layer, setting.Record = globalMode, msg.EffectiveLayerGlobal, "bridge-prefs.permission_mode"
			setting.Detail = "the row carries no mode of its own (it predates the snapshot), so the prehook reads the global mode on every call"
		} else {
			setting.Layer = msg.EffectiveLayerNone
			setting.Detail = "no bridge-prefs are configured on this server"
		}
		if setting.Value == msg.PermissionModeBypass {
			setting.Notes = append(setting.Notes, "bypass: every tool call is allowed and permission-store's rules are not consulted")
		}
		add(setting)
	}

	// principal
	{
		setting := msg.EffectiveSetting{Key: msg.EffectiveSettingPrincipal}
		if sess.PrincipalID != "" {
			o := originOf(msg.EffectiveSettingPrincipal, "sent by whoever created the session")
			setting.Value, setting.Layer, setting.Record, setting.Detail = sess.PrincipalID, o.Layer, o.Record, o.Detail
			if setting.Record == "" {
				setting.Record = "sessions.principal_id"
			}
		} else {
			setting.Layer, setting.Detail = msg.EffectiveLayerNone, "no principal: grants are not consulted and the instance's opt-ins are offered unchanged"
		}
		add(setting)
	}

	// instance, with the can_dispatch_on gate's reads
	var inst *msg.Instance
	{
		o := originOf(msg.EffectiveSettingInstance, "named at create, or the one enabled instance of the harness when the creator named none")
		setting := msg.EffectiveSetting{Key: msg.EffectiveSettingInstance, Value: sess.InstanceID, Layer: o.Layer, Record: o.Record, Detail: o.Detail}
		if setting.Record == "" {
			setting.Record = "sessions.instance_id"
		}
		if sess.InstanceID == "" {
			setting.Value, setting.Layer, setting.Detail = nil, msg.EffectiveLayerNone, "no instance"
		} else if s.HarnessStore() != nil {
			if loaded, err := s.HarnessStore().GetInstance(sess.InstanceID); err == nil {
				inst = loaded
				setting.Notes = append(setting.Notes, fmt.Sprintf("harness %s on machine %s", inst.HarnessType, inst.MachineID))
			} else {
				warn("instance %s is not in harness-store: %v", sess.InstanceID, err)
			}
		}
		if sess.PrincipalID != "" && inst != nil {
			s.noteDispatchGrants(ctx, sess, inst, &setting, warn)
		}
		add(setting)
	}

	// agent, with the can_run_as gate's reads
	{
		setting := msg.EffectiveSetting{Key: msg.EffectiveSettingAgent, Layer: msg.EffectiveLayerNone, Detail: "no agent identity; the harness runs as itself"}
		if sess.AgentID != "" {
			o := originOf(msg.EffectiveSettingAgent, "named at create")
			setting.Value, setting.Layer, setting.Record, setting.Detail = sess.AgentID, o.Layer, o.Record, o.Detail
			if setting.Record == "" {
				setting.Record = "sessions.agent_id"
			}
			if sess.PrincipalID != "" {
				s.noteRunAsGrants(ctx, sess, &setting, warn)
			}
		}
		add(setting)
	}

	// bundle
	{
		setting := msg.EffectiveSetting{Key: msg.EffectiveSettingBundle, Layer: msg.EffectiveLayerNone, Detail: "no bundle; tools come from grants or the instance's opt-ins"}
		if sess.BundleID != "" {
			o := originOf(msg.EffectiveSettingBundle, "named at create — normally a kanban board's default_bundle_id")
			setting.Value, setting.Layer, setting.Record, setting.Detail = sess.BundleID, o.Layer, o.Record, o.Detail
			if setting.Record == "" {
				setting.Record = "sessions.bundle_id"
			}
			if s.BundleStore() == nil {
				warn("the session names bundle %s but %s; a spawn would be refused", sess.BundleID, BundleStoreOffMessage)
			} else if resolution, err := s.BundleStore().ResolveSessionBundle(ctx, sess.BundleID); err != nil {
				warn("bundle %s could not be resolved, so a spawn would be refused: %v", sess.BundleID, err)
			} else {
				names := make([]string, 0, len(resolution.Bundles))
				for _, b := range resolution.Bundles {
					names = append(names, fmt.Sprintf("%s (#%d)", b.Name, b.ID))
				}
				setting.Notes = append(setting.Notes, fmt.Sprintf("resolves to bundles %s: %d tools, %d skills", strings.Join(names, ", "), len(resolution.Tools), len(resolution.Skills)))
				if resolution.Model != "" || resolution.Effort != "" {
					setting.Notes = append(setting.Notes, fmt.Sprintf("the bundle names model %q and effort %q; each applies at create unless the creator named its own, and outranks the harness default", resolution.Model, resolution.Effort))
				}
			}
		}
		add(setting)
	}

	// tools: the same decision the spawn makes, unprovisioned
	add(s.effectiveTools(ctx, sess, cfg, warn))

	// context: the sections the spawn would inject from the card's tags
	add(s.effectiveContext(ctx, sess, subject, inst, warn))

	return out
}

// effectiveContext reports the context sections a spawn would inject: the
// same card read, the same character and the same agent-store resolution
// InjectPromptContext makes. A dry run with no card takes the query's tags as a card's would be.
func (s *Service) effectiveContext(ctx context.Context, sess *store.Session, subject msg.EffectiveConfigSubject, inst *msg.Instance, warn func(string, ...any)) msg.EffectiveSetting {
	setting := msg.EffectiveSetting{Key: msg.EffectiveSettingContext, Layer: msg.EffectiveLayerNone, Detail: "no card, so no context sections"}
	var contextTags []string
	switch {
	case sess.CardID != "":
		tags, err := s.sessionContextTags(ctx, sess)
		if err != nil {
			warn("a spawn would start without its card's context sections: %v", err)
			return setting
		}
		contextTags = tags
		setting.Layer, setting.Record = msg.EffectiveLayerSession, "sessions.card_id → kanban-store card "+sess.CardID+" tags"
		if subject.DryRun {
			setting.Layer = msg.EffectiveLayerRequest
		}
	case subject.DryRun && len(subject.Tags) > 0:
		contextTags = subject.Tags
		setting.Layer, setting.Record = msg.EffectiveLayerRequest, "the query's tag parameters, as a card's tags"
	}
	if s.AgentStore() != nil {
		persona, err := s.personaForStart(sess)
		if err != nil {
			warn("a spawn would start with no character: %v", err)
		}
		if persona.given() {
			contextTags = persona.contextTags(contextTags)
			setting.Notes = append(setting.Notes, fmt.Sprintf("speaks as %s, agent-store's %q, with that character's notes", persona.Name, persona.AgentSlug))
			if setting.Record == "" {
				setting.Layer, setting.Record = msg.EffectiveLayerGlobal, config.SettingSessionsPersonaAgentSlug
			}
		}
	}
	if setting.Record == "" {
		return setting
	}
	if s.AgentStore() == nil {
		warn("this server has no agent-store, so no prompt or context would be injected")
		return setting
	}
	if inst != nil && inst.Machine == nil && inst.MachineID != "" && s.HarnessStore() != nil {
		if machine, err := s.HarnessStore().GetMachine(inst.MachineID); err == nil {
			withMachine := *inst
			withMachine.Machine = machine
			inst = &withMachine
		}
	}
	workDir, _ := harness.WorkingDirForSession(sess, inst)
	res, err := s.AgentStore().ResolveContext(string(sess.Harness), workDir, contextTags)
	if err != nil {
		warn("agent-store could not resolve the prompt, so a spawn would start without it: %v", err)
		return setting
	}
	matched := []map[string]any{}
	for _, entry := range res.Manifest {
		for _, section := range entry.MatchedSections {
			matched = append(matched, map[string]any{"section_id": section.SectionID, "title": section.Title, "tags": section.Tags, "collection": entry.Slug})
		}
		for _, section := range entry.UnmatchedSections {
			setting.Notes = append(setting.Notes, fmt.Sprintf("%s section %d %q left out: %s", entry.Slug, section.SectionID, section.Title, section.Reason))
		}
	}
	setting.Value = matched
	setting.Detail = fmt.Sprintf("tags %q select %d context sections in %q, injected as %s", contextTags, len(matched), workDir, harnessConfigKeyForInjectedPrompt(res.Delivery))
	return setting
}

func (s *Service) effectiveModel(ctx context.Context, sess *store.Session, cfg map[string]json.RawMessage, harnessRecord func(string) string, dryRun bool, warn func(string, ...any)) msg.EffectiveSetting {
	setting := msg.EffectiveSetting{Key: msg.EffectiveSettingModel}
	var selection msg.ModelSelection
	pinned := false
	if raw, ok := cfg[harnessconfig.KeyModelSelection]; ok && json.Unmarshal(raw, &selection) == nil && selection.Model != "" {
		pinned = true
	} else {
		resolved, err := s.ResolveModelSelection(ctx, sess)
		if err != nil {
			warn("the model could not be resolved, so a spawn would be refused: %v", err)
			setting.Layer, setting.Detail = msg.EffectiveLayerNone, "no layer can answer"
			return setting
		}
		selection = resolved
		setting.Notes = append(setting.Notes, "not pinned on this row; resolved now exactly as a spawn would")
	}
	setting.Value = string(selection.Model)
	switch selection.SelectedBy {
	case msg.ModelSelectedBySession:
		setting.Layer, setting.Record, setting.Detail = msg.EffectiveLayerSession, "harness_config.model", "the session's own choice, at create or from the chat header's picker"
	case msg.ModelSelectedByBundle:
		setting.Layer, setting.Record, setting.Detail = msg.EffectiveLayerBundle, fmt.Sprintf("bundle-store bundle %s", sess.BundleID), "no session choice, so the model the session's bundle names"
	case msg.ModelSelectedByPrefs:
		setting.Layer, setting.Record, setting.Detail = msg.EffectiveLayerHarnessDefault, harnessRecord("model"), "no session choice and no bundle model, so the harness default on the Settings page"
	case msg.ModelSelectedByRole:
		setting.Layer, setting.Record, setting.Detail = msg.EffectiveLayerRegistry, "model-store role \"default\"", "no session choice, no bundle model and no harness default, so the registry's default role"
	default:
		setting.Layer, setting.Detail = msg.EffectiveLayerSession, fmt.Sprintf("selected_by %q", selection.SelectedBy)
	}
	if selection.Role != "" {
		setting.Notes = append(setting.Notes, fmt.Sprintf("asked for as role %q", selection.Role))
	}
	if pinned && !dryRun {
		setting.Notes = append(setting.Notes, "pinned into harness_config.model_selection at create; a later change to the bundle or the harness default does not move it")
	}
	return setting
}

func (s *Service) effectiveTools(ctx context.Context, sess *store.Session, cfg map[string]json.RawMessage, warn func(string, ...any)) msg.EffectiveSetting {
	setting := msg.EffectiveSetting{Key: msg.EffectiveSettingTools}
	if !harnessesThatStartProvisionedMCPServers[sess.Harness] {
		setting.Layer, setting.Detail = msg.EffectiveLayerNone, fmt.Sprintf("MCP tools are provisioned only for harnesses that start the servers they are handed (claude_code, inber); %s sessions are handed none", sess.Harness)
		return setting
	}
	if s.ToolRegistry() == nil {
		setting.Layer, setting.Detail = msg.EffectiveLayerNone, toolStoreOffMessage+", so no MCP tools are provisioned"
		return setting
	}
	offer, err := s.resolveToolOffer(ctx, sess, cfg)
	if err != nil {
		warn("the tool offer could not be decided, so a spawn would be refused: %v", err)
		setting.Layer, setting.Detail = msg.EffectiveLayerNone, "a spawn would be refused; see warnings"
		return setting
	}
	setting.Notes = offer.Notes
	switch offer.Source {
	case toolOfferPreset:
		setting.Layer, setting.Record, setting.Detail = msg.EffectiveLayerSession, "harness_config.mcp_config", "the caller wrote the MCP config outright"
		setting.Value = json.RawMessage(cfg["mcp_config"])
	case toolOfferHandNamed:
		setting.Layer, setting.Record, setting.Detail = msg.EffectiveLayerSession, "harness_config.tool_store_tools", "the caller named these tools by hand; they are provisioned by name"
		setting.Value = offer.Names
	case toolOfferBundle:
		setting.Layer, setting.Record, setting.Detail = msg.EffectiveLayerBundle, fmt.Sprintf("bundle-store bundle %s", sess.BundleID), "the bundle's tools, provisioned by id; the instance's opt-ins are not consulted"
		if offer.NarrowedByGrants {
			setting.Layer, setting.Detail = msg.EffectiveLayerGrant, "the bundle's tools that the principal's can_use grants also name"
		}
		setting.Value = toolValues(offer.IDs, toolNames(offer))
	case toolOfferGrants:
		setting.Layer, setting.Record, setting.Detail = msg.EffectiveLayerGrant, fmt.Sprintf("grant-store can_use for %s ∩ tool-store opt-ins of %s", sess.PrincipalID, sess.InstanceID), "what the principal is granted and the instance has opted in"
		setting.Value = toolValues(offer.IDs, toolNames(offer))
	case toolOfferInstance:
		setting.Layer, setting.Record, setting.Detail = msg.EffectiveLayerInstance, fmt.Sprintf("tool-store instance_tools for %s", sess.InstanceID), "the instance's opt-ins, the rows the Tools page writes"
		setting.Value = toolValues(offer.IDs, toolNames(offer))
	default:
		setting.Layer, setting.Detail = msg.EffectiveLayerNone, "no MCP tools"
	}
	return setting
}

// toolNames is what the offer knows about its tools' names: a bundle
// resolution carries them; an opt-in or grant answer carries ids only.
func toolNames(offer *toolOffer) map[int64]string {
	names := map[int64]string{}
	if offer.Resolution != nil {
		for _, t := range offer.Resolution.Tools {
			names[t.ID] = t.Name
		}
	}
	return names
}

func toolValues(ids []int64, names map[int64]string) []map[string]any {
	out := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		row := map[string]any{"id": id}
		if name, ok := names[id]; ok {
			row["name"] = name
		}
		out = append(out, row)
	}
	return out
}

func (s *Service) noteDispatchGrants(ctx context.Context, sess *store.Session, inst *msg.Instance, setting *msg.EffectiveSetting, warn func(string, ...any)) {
	subject, err := s.grantSubjectOfSession(sess)
	if err != nil {
		warn("a spawn would be refused: %v", err)
		return
	}
	dispatch, err := s.GrantChecker.DispatchGrantsOf(ctx, subject)
	if err != nil {
		warn("a spawn would be refused: %v", err)
		return
	}
	switch {
	case !dispatch.Restricts():
		setting.Notes = append(setting.Notes, dispatch.Describe())
	case dispatch.Permits(inst.ID, inst.MachineID):
		setting.Notes = append(setting.Notes, "allowed: "+dispatch.Describe())
	default:
		warn("a spawn would be refused: %s may not start a session on instance %s (machine %s); %s", sess.PrincipalID, inst.ID, inst.MachineID, dispatch.Describe())
	}
}

func (s *Service) noteRunAsGrants(ctx context.Context, sess *store.Session, setting *msg.EffectiveSetting, warn func(string, ...any)) {
	subject, err := s.grantSubjectOfSession(sess)
	if err != nil {
		warn("a spawn would be refused: %v", err)
		return
	}
	runAs, err := s.GrantChecker.GrantedResourcesOf(ctx, subject, "can_run_as", "agent")
	if err != nil {
		warn("a spawn would be refused: %v", err)
		return
	}
	if !runAs.Restricts() || runAs.NamesAll() {
		setting.Notes = append(setting.Notes, runAs.Describe())
		return
	}
	agentID, err := s.resolveAgentID(sess.AgentID)
	if err != nil {
		warn("a spawn would be refused: %s, and agent %q could not be resolved to an agent-store id: %v", runAs.Describe(), sess.AgentID, err)
		return
	}
	if runAs.Permits(agentID) {
		setting.Notes = append(setting.Notes, fmt.Sprintf("allowed (agent-store id %s): %s", agentID, runAs.Describe()))
	} else {
		warn("a spawn would be refused: %s may not run as agent %s (agent-store id %s); %s", sess.PrincipalID, sess.AgentID, agentID, runAs.Describe())
	}
}

// HandleSessionEffectiveConfig: GET /sessions/{id}/effective-config.
func (s *Service) HandleSessionEffectiveConfig(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	sess, err := s.Store.GetSession(sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		httpjson.WriteJSONError(w, http.StatusNotFound, "session_not_found", fmt.Sprintf("no session %s", sessionID))
		return
	}
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "read_session", fmt.Sprintf("read session %s: %v", sessionID, err))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	subject := msg.EffectiveConfigSubject{
		SessionID: sess.SessionID, Harness: sess.Harness, InstanceID: sess.InstanceID,
		PrincipalID: sess.PrincipalID, AgentID: sess.AgentID, BundleID: sess.BundleID, CardID: sess.CardID,
	}
	httpjson.WriteJSON(w, s.EffectiveConfigFor(ctx, sess, subject, nil))
}

// HandleDryRunEffectiveConfig: GET /effective-config?harness=…&instance_id=…
// &principal_id=…&agent_id=…&bundle_id=…&board_id=…&card_id=…&tag=…
//
// A board fills in whichever of principal, agent, instance and bundle the
// caller left empty, exactly as the kanban dispatcher does, and the answer
// says so. A principal still empty is then the caller's own, as it would be
// for a session the caller started: none only for the internal service
// acting as itself.
func (s *Service) HandleDryRunEffectiveConfig(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	subject := msg.EffectiveConfigSubject{
		DryRun: true, Harness: msg.Harness(q.Get("harness")), InstanceID: q.Get("instance_id"),
		PrincipalID: q.Get("principal_id"), AgentID: q.Get("agent_id"), BundleID: q.Get("bundle_id"),
		BoardID: q.Get("board_id"), CardID: q.Get("card_id"), Tags: q["tag"],
	}
	origins := map[msg.EffectiveSettingKey]inputOrigin{}
	for key, value := range map[msg.EffectiveSettingKey]string{
		msg.EffectiveSettingPrincipal: subject.PrincipalID, msg.EffectiveSettingInstance: subject.InstanceID,
		msg.EffectiveSettingAgent: subject.AgentID, msg.EffectiveSettingBundle: subject.BundleID,
	} {
		if value != "" {
			origins[key] = inputOrigin{Layer: msg.EffectiveLayerRequest, Detail: "named in the query, as a creator would name it"}
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	if subject.BoardID != "" {
		if s.IssueReads() == nil {
			httpjson.WriteJSONError(w, http.StatusServiceUnavailable, "kanban_store_not_configured", "board_id was given but this server has no kanban-store to read the board's defaults from (kanban-store is off)")
			return
		}
		resolved, err := s.IssueReads().EffectiveDefaults(ctx, subject.BoardID, subject.CardID, subject.Tags)
		if err != nil {
			httpjson.WriteJSONError(w, http.StatusBadGateway, "kanban_store_unavailable", fmt.Sprintf("kanban-store could not answer for board %s: %v", subject.BoardID, err))
			return
		}
		apply := func(key msg.EffectiveSettingKey, field issuesmodel.DefaultField, target *string) {
			d, ok := resolved.Defaults[field]
			if !ok || d.Value == "" || *target != "" {
				return
			}
			*target = d.Value
			origin := inputOrigin{Layer: msg.EffectiveLayerBoard, Record: fmt.Sprintf("kanban-store board %s.%s", subject.BoardID, field), Detail: "the board's default, which a dispatcher sends when it creates a session from a card"}
			if d.Source.Kind == "tag_rule" {
				origin.Layer = msg.EffectiveLayerTagRule
				origin.Record = fmt.Sprintf("kanban-store board %s tag rule %s (tags %v)", subject.BoardID, d.Source.RuleID, d.Source.RuleTags)
				origin.Detail = "a tag rule matched the card's tags and outranks the board's default"
			}
			origins[key] = origin
		}
		apply(msg.EffectiveSettingPrincipal, issuesmodel.DefaultFieldPrincipal, &subject.PrincipalID)
		apply(msg.EffectiveSettingAgent, issuesmodel.DefaultFieldAgent, &subject.AgentID)
		apply(msg.EffectiveSettingInstance, issuesmodel.DefaultFieldInstance, &subject.InstanceID)
		apply(msg.EffectiveSettingBundle, issuesmodel.DefaultFieldBundle, &subject.BundleID)
	}
	if subject.PrincipalID == "" {
		if id := principalStartingSessionAsThemselves(r); id != "" {
			subject.PrincipalID = id
			origins[msg.EffectiveSettingPrincipal] = inputOrigin{Layer: msg.EffectiveLayerRequest, Detail: "the caller's own principal: a session started by a caller that names none runs as that caller"}
		}
	}

	if s.HarnessStore() == nil {
		httpjson.WriteJSONError(w, http.StatusServiceUnavailable, "harness_store_not_configured", "harness-store not configured")
		return
	}
	if subject.InstanceID != "" && subject.Harness == "" {
		inst, err := s.HarnessStore().GetInstance(subject.InstanceID)
		if err != nil {
			httpjson.WriteJSONError(w, http.StatusNotFound, "instance_not_found", fmt.Sprintf("instance %s is not in harness-store", subject.InstanceID))
			return
		}
		subject.Harness = inst.HarnessType
	}
	if subject.Harness == "" {
		decided, err := s.harnessForNewSession(ctx, &store.Session{BundleID: subject.BundleID})
		if err != nil {
			httpjson.WriteJSONError(w, http.StatusUnprocessableEntity, "harness_undecided", err.Error())
			return
		}
		subject.Harness = decided
	}
	if !harnesscatalog.IsValidHarness(subject.Harness) {
		httpjson.WriteJSONError(w, http.StatusBadRequest, "invalid_harness", "unknown harness")
		return
	}
	var inst *msg.Instance
	if subject.InstanceID != "" {
		named, herr := namedInstance(s.HarnessStore(), subject.InstanceID, subject.Harness)
		if herr != nil {
			httpjson.WriteJSONError(w, herr.status, "instance_unresolvable", herr.message)
			return
		}
		inst = named
	} else {
		// Placement as POST /sessions runs it for a creator that names no
		// instance, no needs and no manager session.
		placed, placement, answer, ok := s.placeNewSession(ctx, subject.Harness, nil, nil, grantcheck.Subject{PrincipalID: subject.PrincipalID})
		if !ok {
			answer.Write(w)
			return
		}
		inst = placed
		origins[msg.EffectiveSettingInstance] = inputOrigin{Layer: msg.EffectiveLayerRequest, Detail: "placement chose it, because the caller named none: " + placement.Reason}
	}
	subject.InstanceID = inst.ID

	sess := &store.Session{
		SessionID: "(dry run)", Harness: subject.Harness, InstanceID: inst.ID,
		PrincipalID: subject.PrincipalID, AgentID: subject.AgentID, BundleID: subject.BundleID,
		CardID: subject.CardID, Mode: msg.SessionModeEvents,
	}
	s.PermissionGate.SnapshotPermissionModeIntoSession(sess)
	// What POST /sessions would pin for a creator who names no model, effort,
	// ceiling or disabled tools — which is what a dispatcher sends.
	snapshotErr := s.snapshotSessionDefaultsIntoSession(ctx, sess, false)
	answer := s.EffectiveConfigFor(ctx, sess, subject, origins)
	if snapshotErr != nil {
		answer.Warnings = append(answer.Warnings, fmt.Sprintf("POST /sessions would refuse this session: %v", snapshotErr))
	}
	// The references POST /sessions checks before it creates anything, with
	// the same reads, so a preflight refuses what create would refuse.
	if subject.AgentID != "" {
		if err := s.Login.CheckAgentExists(subject.AgentID); err != nil {
			answer.Warnings = append(answer.Warnings, fmt.Sprintf("POST /sessions would refuse this session: %v", err))
		}
	}
	if subject.CardID != "" && s.IssueReads() != nil {
		if _, err := s.IssueReads().CardTags(ctx, subject.CardID); errors.Is(err, issuereads.ErrNotFound) {
			answer.Warnings = append(answer.Warnings, fmt.Sprintf("POST /sessions would refuse this session: card_id %q is not a card kanban-store has: %v", subject.CardID, err))
		}
	}
	httpjson.WriteJSON(w, answer)
}
