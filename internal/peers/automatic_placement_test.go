package peers

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/machines"
	"github.com/kayushkin/llm-bridge-server/internal/machines/machinestest"
	"github.com/kayushkin/llm-bridge/msg"
)

func TestAPatchIsPlacedOnTheDefaultHarnessOfTheChosenMachine(t *testing.T) {
	registry := machinestest.NewStore(t)
	harness, harnessUndecided := msg.HarnessCodex, error(nil)
	service := Service{Dependencies: Dependencies{HarnessStore: func() *machines.Store { return registry },
		DefaultHarness: func(context.Context) (msg.Harness, error) { return harness, harnessUndecided }}}
	for _, machine := range []msg.Machine{
		{ID: "here", Name: "server", Hostname: "localhost", Transport: msg.TransportLocal},
		{ID: "away", Name: "runner", Hostname: "elsewhere", Transport: msg.TransportRunner},
	} {
		if err := registry.CreateMachine(&machine); err != nil {
			t.Fatal(err)
		}
	}
	register := func(id, machine string, harness msg.Harness, enabled bool) {
		t.Helper()
		if err := registry.CreateInstance(&msg.Instance{ID: id, Name: id, MachineID: machine, HarnessType: harness, Enabled: enabled}); err != nil {
			t.Fatal(err)
		}
	}
	register("original", "here", msg.HarnessClaudeCode, true)
	register("remote", "away", msg.HarnessCodex, true)
	register("disabled", "here", msg.HarnessCodex, false)
	placement := msg.PeerMessagePlaceRequest{InstanceID: "original", Reason: "Patch files are on this machine."}
	if err := service.selectAutomaticPeerInstance(t.Context(), msg.PeerMessageKindRequest, &placement); err != nil || placement.InstanceID != "original" {
		t.Fatalf("moved a request off the instance it was placed on: %+v, %v", placement, err)
	}
	if err := service.selectAutomaticPeerInstance(t.Context(), msg.PeerMessageKindPatch, &placement); err == nil || placement.InstanceID != "original" {
		t.Fatalf("used an unavailable instance: %+v, %v", placement, err)
	}
	register("local", "here", msg.HarnessCodex, true)
	if err := service.selectAutomaticPeerInstance(t.Context(), msg.PeerMessageKindPatch, &placement); err != nil || placement.InstanceID != "local" || !strings.Contains(placement.Reason, "codex") {
		t.Fatalf("automatic placement: %+v, %v", placement, err)
	}
	confirmed := placement
	if err := service.selectAutomaticPeerInstance(t.Context(), msg.PeerMessageKindPatch, &confirmed); err != nil || confirmed != placement {
		t.Fatalf("changed a Codex placement: %+v, %v", confirmed, err)
	}
	register("other", "here", msg.HarnessDevin, true)
	for _, id := range []string{"other", "disabled", "original"} {
		patch := msg.PeerMessagePlaceRequest{InstanceID: id, Reason: "Local repository"}
		if err := service.selectAutomaticPeerInstance(t.Context(), msg.PeerMessageKindPatch, &patch); err != nil || patch.InstanceID != "local" {
			t.Fatalf("patch from %s: %+v, %v", id, patch, err)
		}
	}
	harness = msg.HarnessClaudeCode
	if err := service.selectAutomaticPeerInstance(t.Context(), msg.PeerMessageKindPatch, &confirmed); err != nil || confirmed.InstanceID != "original" {
		t.Fatalf("the default harness changed after the brief: %+v, %v", confirmed, err)
	}
	harnessUndecided = errors.New("no harness can start a session")
	if err := service.selectAutomaticPeerInstance(t.Context(), msg.PeerMessageKindPatch, &confirmed); !errors.Is(err, harnessUndecided) {
		t.Fatalf("placed with no harness decided: %v", err)
	}
}
