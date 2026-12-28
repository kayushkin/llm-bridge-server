package harnesstasks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork"
	"github.com/kayushkin/llm-bridge-server/internal/childprocessenv"
	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/harnesscatalog"
	"github.com/kayushkin/llm-bridge/msg"
)

// Which models a harness offers and which efforts each takes changes with its
// program's release and with the account behind it: on 2026-12-28 Codex gained
// a persistent mode and dropped a model that two roles were still answering
// with. So the server asks each program that can say (its wrapper's -models),
// after every update and a few times a day, and keeps the answer
// (harness_model_lists), which GET /harnesses serves to every picker.

// ModelListRecords keeps what each harness's program offers (*store.Store).
type ModelListRecords interface {
	RecordHarnessModelList(list msg.HarnessModelList) error
	HarnessModelLists() (map[msg.Harness]msg.HarnessModelList, error)
}

// modelListTimeout bounds one read of a list, which starts the program and
// calls no model.
const modelListTimeout = time.Minute

// firstModelListMinute staggers the tasks' default schedules, a few minutes
// apart, every six hours. 06:35 comes after the registry's own daily read of
// the providers (model_poll, 06:00).
const firstModelListMinute = 35

// ModelListTaskKey is the key of the task that reads a harness's model list.
func ModelListTaskKey(h msg.Harness) string { return "harness_models_" + string(h) }

// modelListTask is the scheduled task that reads what a harness offers.
func (harnesses *Harnesses) modelListTask(h msg.Harness, index int) backgroundwork.Task {
	name := label(h)
	return backgroundwork.Task{
		Key:   ModelListTaskKey(h),
		Title: fmt.Sprintf("Read %s's models and efforts", name),
		Description: fmt.Sprintf("Asks %s which models it offers here and which efforts each one takes, without calling a model, and keeps the answer: "+
			"the model, effort and persistent-mode controls of a %s session are drawn from it. The run says what changed since the last one, "+
			"and fails when %s offers a model the model registry does not have, since that model cannot be picked. Updating %s reads the list as well.", name, name, name, name),
		Group:             backgroundwork.GroupHarnesses,
		Harness:           h,
		Kind:              backgroundwork.KindScheduled,
		DefaultSchedule:   fmt.Sprintf("%d */6 * * *", firstModelListMinute+updaterMinutesApart*index),
		DefaultEnabled:    harnesses.dependencies.WrapperInstalled(h),
		DefaultTimeout:    2 * modelListTimeout,
		RecognizesCommand: func(string) bool { return false },
		Run: func(ctx context.Context) (string, error) {
			return harnesses.refreshModelList(ctx, h)
		},
	}
}

// refreshModelList reads the harness's list, keeps it, and says what changed.
func (harnesses *Harnesses) refreshModelList(ctx context.Context, h msg.Harness) (string, error) {
	readContext, cancel := context.WithTimeout(ctx, modelListTimeout)
	defer cancel()
	list, err := harnesses.dependencies.ReadModelList(readContext, h)
	if err != nil {
		return "", err
	}
	stored, err := harnesses.dependencies.ModelLists.HarnessModelLists()
	if err != nil {
		return "", err
	}
	readAt := harnesses.dependencies.Now().UTC()
	list.ReadAt = &readAt
	if err := harnesses.dependencies.ModelLists.RecordHarnessModelList(list); err != nil {
		return "", err
	}
	var output strings.Builder
	fmt.Fprintf(&output, "%s %s offers %d models.\n", label(h), list.ProgramVersion, len(list.Models))
	previous, read := stored[h]
	if read {
		for _, change := range modelListChanges(previous, list) {
			fmt.Fprintln(&output, change)
		}
	}
	unknown, err := harnesses.modelsTheRegistryLacks(list)
	if err != nil {
		return output.String(), err
	}
	if len(unknown) > 0 {
		return output.String(), fmt.Errorf("%s offers %s, which the model registry does not have, so nobody can pick it: add it with POST /models/api/sync", label(h), strings.Join(unknown, ", "))
	}
	return output.String(), nil
}

func (harnesses *Harnesses) modelsTheRegistryLacks(list msg.HarnessModelList) ([]string, error) {
	registered, err := harnesses.dependencies.RegisteredModelIDs()
	if err != nil {
		return nil, fmt.Errorf("read the model registry: %w", err)
	}
	var unknown []string
	for _, model := range list.Models {
		if !registered[string(model.ID)] {
			unknown = append(unknown, string(model.ID))
		}
	}
	return unknown, nil
}

// modelListChanges says, one line each, what a harness offers now and did not
// before, and the other way round.
func modelListChanges(before, after msg.HarnessModelList) []string {
	var changes []string
	for _, model := range after.Models {
		previous, offered := before.Model(model.ID)
		if !offered {
			changes = append(changes, fmt.Sprintf("New: %s, with efforts %s.", model.ID, settingsInWords(model)))
			continue
		}
		if was, is := settingsInWords(previous), settingsInWords(model); was != is {
			changes = append(changes, fmt.Sprintf("%s takes %s now, and took %s.", model.ID, is, was))
		}
	}
	for _, model := range before.Models {
		if _, offered := after.Model(model.ID); !offered {
			changes = append(changes, fmt.Sprintf("Gone: %s.", model.ID))
		}
	}
	return changes
}

// settingsInWords is what the model takes: its efforts, persistent mode and
// speeds.
func settingsInWords(model msg.HarnessModel) string {
	var efforts []string
	for _, effort := range model.Efforts {
		efforts = append(efforts, effort.Value)
	}
	if model.SupportsPersistent {
		efforts = append(efforts, "persistent mode")
	}
	for _, tier := range model.ServiceTiers {
		efforts = append(efforts, tier.Name+" speed")
	}
	if len(efforts) == 0 {
		return "none"
	}
	return strings.Join(efforts, ", ")
}

// ReadMissingModelLists reads the list of every installed harness that can
// give one and has none stored, or has one from before lists held service
// tiers, so the pickers do not wait for the next scheduled run. It logs what it could not read; that run says it again.
func (harnesses *Harnesses) ReadMissingModelLists(ctx context.Context) {
	stored, err := harnesses.dependencies.ModelLists.HarnessModelLists()
	if err != nil {
		log.Printf("[harness-models] ERROR %v", err)
		return
	}
	for _, h := range harnesscatalog.HarnessesWithCapability(harnesscatalog.CapabilityListModels) {
		list, read := stored[h]
		if read && !saysNothingAboutServiceTiers(list) || !harnesses.dependencies.WrapperInstalled(h) {
			continue
		}
		output, err := harnesses.refreshModelList(ctx, h)
		if err != nil {
			log.Printf("[harness-models] ERROR %s: %v", h, err)
		}
		log.Printf("[harness-models] %s", strings.TrimSpace(output))
	}
}

// saysNothingAboutServiceTiers is a list a wrapper gave before it knew of
// them. One that does gives a model without any an empty list.
func saysNothingAboutServiceTiers(list msg.HarnessModelList) bool {
	return slices.ContainsFunc(list.Models, func(model msg.HarnessModel) bool { return model.ServiceTiers == nil })
}

// askWrapperForModels runs the harness's wrapper with -models.
func askWrapperForModels(ctx context.Context, h msg.Harness) (msg.HarnessModelList, error) {
	wrapper, installed := harness.Available(h)
	if !installed {
		return msg.HarnessModelList{}, fmt.Errorf("%s is not installed here", msg.HarnessBinaryName(h))
	}
	command := exec.CommandContext(ctx, wrapper, "-models")
	command.Env = childprocessenv.EnvironmentWithoutServerSecrets()
	var stderr bytes.Buffer
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		if ctx.Err() != nil {
			err = fmt.Errorf("it did not answer within %s", modelListTimeout)
		}
		return msg.HarnessModelList{}, fmt.Errorf("%s -models: %w: %s", wrapper, err, strings.TrimSpace(stderr.String()))
	}
	var list msg.HarnessModelList
	if err := json.Unmarshal(output, &list); err != nil {
		return msg.HarnessModelList{}, fmt.Errorf("%s -models answered no model list: %w", wrapper, err)
	}
	if list.Harness != h {
		return msg.HarnessModelList{}, fmt.Errorf("%s -models answered the list of %q", wrapper, list.Harness)
	}
	if slices.ContainsFunc(list.Models, func(model msg.HarnessModel) bool { return model.ID == "" }) {
		return msg.HarnessModelList{}, errors.New(wrapper + " -models listed a model without an id")
	}
	return list, nil
}
