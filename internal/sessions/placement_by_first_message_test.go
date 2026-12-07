package sessions

import (
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge/msg"
)

func TestFirstMessagePlacementSendsWorkThatNeedsNothingToTheRunnerWithMostFreeMemory(t *testing.T) {
	options := placementOptionsForTest()
	cases := []struct {
		needs []msg.PlacementNeed
		want  string
	}{
		{nil, "inst_media"},
		{[]msg.PlacementNeed{msg.PlacementNeedServerMachine}, "inst_server"},
		{[]msg.PlacementNeed{msg.PlacementNeedRust}, "inst_pc"},
		{[]msg.PlacementNeed{msg.PlacementNeedGPU}, "inst_media"},
	}
	for _, c := range cases {
		if got := chosenInstance(t, decideFirstMessagePlacement(c.needs, options), options); got != c.want {
			t.Errorf("needs %v: placed on %s, want %s", c.needs, got, c.want)
		}
	}
	both := decideFirstMessagePlacement([]msg.PlacementNeed{msg.PlacementNeedServerMachine, msg.PlacementNeedGPU}, options)
	if both.chosen >= 0 {
		t.Errorf("server_machine and gpu: placed on %s, but this server's machine has no GPU", options[both.chosen].instance.ID)
	}
}

func TestFirstMessagePlacementKeepsWorkHereWhenNoRunnerCanTakeIt(t *testing.T) {
	options := placementOptionsForTest()
	options[1].connected = false
	options[2].connected = false
	if got := chosenInstance(t, decideFirstMessagePlacement(nil, options), options); got != "inst_server" {
		t.Errorf("no runner connected: placed on %s, want this server's machine", got)
	}
}

func TestPlaceByFirstMessageIsRefusedBesideAnythingThatAlreadyPlaces(t *testing.T) {
	for _, req := range []CreateSessionRequest{
		{Harness: "claude_code", PlaceByFirstMessage: true, InstanceID: "inst_pc"},
		{Harness: "claude_code", PlaceByFirstMessage: true, PlacementNeeds: []msg.PlacementNeed{msg.PlacementNeedRust}},
		{Harness: "claude_code", PlaceByFirstMessage: true, AutoStart: true},
	} {
		if _, ok := checkPlacementNeeds(req); ok {
			t.Errorf("%+v was accepted", req)
		}
	}
	if _, ok := checkPlacementNeeds(CreateSessionRequest{Harness: "claude_code", PlaceByFirstMessage: true}); !ok {
		t.Error("place_by_first_message alone was refused")
	}
}

func TestFirstMessagePlacementReadsTheMessageItsNeedsAndTheRepositories(t *testing.T) {
	prompt := firstMessagePlacementPrompt(strings.Repeat("x", firstMessagePlacementMaximumCharacters+10), []string{"dash", "llm-bridge-server"})
	if !strings.Contains(prompt, "dash, llm-bridge-server") || !strings.Contains(prompt, "10 more characters") {
		t.Errorf("prompt does not name the repositories or the cut: %q", prompt[:120])
	}
	if !strings.Contains(firstMessagePlacementVocabulary(), string(msg.PlacementNeedServerMachine)) {
		t.Error("the vocabulary shown to the model leaves out server_machine")
	}
	needs, err := distinctKnownNeeds([]msg.PlacementNeed{msg.PlacementNeedGPU, msg.PlacementNeedGPU})
	if err != nil || len(needs) != 1 {
		t.Errorf("repeats: %v %v", needs, err)
	}
	if _, err := distinctKnownNeeds([]msg.PlacementNeed{"quantum"}); err == nil {
		t.Error("a need off the vocabulary was accepted")
	}
	if text := firstMessageText(SendMessageRequest{Blocks: []msg.ContentBlock{{Type: msg.BlockText, Text: &msg.TextBlock{Text: "fix dash"}}}}); text != "fix dash" {
		t.Errorf("text of blocks: %q", text)
	}
}
