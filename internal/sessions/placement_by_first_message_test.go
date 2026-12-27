package sessions

import (
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge-server/internal/machines/runnerprotocol"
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
		if got := chosenInstance(t, decideFirstMessagePlacementByNeeds(c.needs, options), options); got != c.want {
			t.Errorf("needs %v: placed on %s, want %s", c.needs, got, c.want)
		}
	}
	both := decideFirstMessagePlacementByNeeds([]msg.PlacementNeed{msg.PlacementNeedServerMachine, msg.PlacementNeedGPU}, options)
	if both.chosen >= 0 {
		t.Errorf("server_machine and gpu: placed on %s, but this server's machine has no GPU", options[both.chosen].instance.ID)
	}
}

func TestFirstMessagePlacementKeepsWorkHereWhenNoRunnerCanTakeIt(t *testing.T) {
	options := placementOptionsForTest()
	options[1].connected = false
	options[2].connected = false
	if got := chosenInstance(t, decideFirstMessagePlacementByNeeds(nil, options), options); got != "inst_server" {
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
	repositories := []RepositoryForPlacement{{ID: 3, Name: "dash"}, {ID: 7, Name: "llm-bridge-server"}}
	chats := []openChat{{sessionID: "br_1", machineName: "pc", goal: "Build the\ntown models", currentStep: "painting"}}
	prompt := firstMessagePlacementPrompt(strings.Repeat("x", firstMessagePlacementMaximumCharacters+10), repositories, chats)
	for _, want := range []string{"3: dash\n", "7: llm-bridge-server\n", "br_1 | pc | Build the town models | painting", "10 more characters"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q: %q", want, prompt[:200])
		}
	}
	if prompt := firstMessagePlacementPrompt("hi", repositories, nil); !strings.Contains(prompt, "OPEN CHATS (id | machine | goal | current step)\n(none)") {
		t.Errorf("a prompt with no open chats does not say so: %q", prompt)
	}
	if !strings.Contains(firstMessagePlacementSystemPrompt, "a question about where sessions run or how busy the machines are touches no repository") {
		t.Error("the system prompt does not say that a repository named as an example is not one the task works on")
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

func TestTheSchemaAllowsOnlyTheRepositoriesAndChatsTheModelWasShown(t *testing.T) {
	schema, err := firstMessagePlacementSchema([]RepositoryForPlacement{{ID: 3, Name: "dash"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	text := string(schema)
	for _, want := range []string{`"repository_ids":{"type":"array","items":{"type":"integer","enum":[3]}}`,
		`"related_session_ids":{"type":"array","items":{"type":"string"},"maxItems":0}`, `"additionalProperties":false`} {
		if !strings.Contains(text, want) {
			t.Errorf("schema lacks %s: %s", want, text)
		}
	}
	if _, err := distinctShown([]int64{3, 4}, []int64{3}, "repository"); err == nil {
		t.Error("a repository the model was not shown was accepted")
	}
	kept, err := distinctShown([]string{"br_2", "br_1", "br_2"}, []string{"br_1", "br_2"}, "open chat")
	if err != nil || strings.Join(kept, ",") != "br_2,br_1" {
		t.Errorf("repeats and order: %v %v", kept, err)
	}
}

func TestARepositorysHomeOutranksItsNeedsWhileTheHomeCanTakeIt(t *testing.T) {
	options := placementOptionsForTest()
	home := []msg.PlacementRepository{{RepoID: 3, Name: "game", HomeMachineID: "m_pc", HomeMachineName: "pc"}}
	decision, whyNot := decideFirstMessagePlacement([]msg.PlacementNeed{msg.PlacementNeedServerMachine}, placementTargetOf(home, nil), options, nil)
	if got := chosenInstance(t, decision, options); got != "inst_pc" || whyNot != "" {
		t.Errorf("home on the PC, need server_machine: placed on %s (%q), want the PC", got, whyNot)
	}
	if !strings.Contains(decision.reason, "it works on game, whose home machine is pc") {
		t.Errorf("reason does not name the home: %q", decision.reason)
	}

	options[1].connected = false
	decision, whyNot = decideFirstMessagePlacement([]msg.PlacementNeed{msg.PlacementNeedRust}, placementTargetOf(home, nil), options, nil)
	if decision.chosen >= 0 {
		t.Errorf("home disconnected, needs rust, only the home has cargo: placed on %s, want no machine, so it stays where it was created", options[decision.chosen].instance.ID)
	}
	decision, whyNot = decideFirstMessagePlacement([]msg.PlacementNeed{msg.PlacementNeedServerMachine}, placementTargetOf(home, nil), options, nil)
	if got := chosenInstance(t, decision, options); got != "inst_server" {
		t.Errorf("home disconnected, needs server_machine: placed on %s, want this server's machine", got)
	}
	if whyNot != "pc cannot take it: its runner is not connected" {
		t.Errorf("why the home could not: %q", whyNot)
	}
	if !strings.Contains(decision.reason, "but pc cannot take it") {
		t.Errorf("reason does not say the home was passed over: %q", decision.reason)
	}

	gone := []msg.PlacementRepository{{RepoID: 3, Name: "game", HomeMachineID: "m_laptop", HomeMachineName: "laptop"}}
	decision, whyNot = decideFirstMessagePlacement(nil, placementTargetOf(gone, nil), placementOptionsForTest(), nil)
	if got := chosenInstance(t, decision, options); got != "inst_media" || whyNot != "laptop has no enabled instance of this session's harness" {
		t.Errorf("home with no instance: placed on %s (%q), want the runner with most free memory", got, whyNot)
	}
}

func TestAChatThatContinuesAnotherRunsBesideItWhenNoRepositoryIsNamed(t *testing.T) {
	options := placementOptionsForTest()
	related := []msg.PlacementRelatedSession{{SessionID: "br_1", MachineID: "m_pc", MachineName: "pc", Goal: "town models"}}
	decision, _ := decideFirstMessagePlacement(nil, placementTargetOf(nil, related), options, nil)
	if got := chosenInstance(t, decision, options); got != "inst_pc" {
		t.Errorf("continues a chat on the PC: placed on %s, want the PC", got)
	}
	decision, whyNot := decideFirstMessagePlacement([]msg.PlacementNeed{msg.PlacementNeedServerMachine}, placementTargetOf(nil, related), options, nil)
	if got := chosenInstance(t, decision, options); got != "inst_server" || !strings.HasPrefix(whyNot, "pc cannot take it: only this server's machine") {
		t.Errorf("needs server_machine beside a chat on the PC: placed on %s (%q), want this server's machine", got, whyNot)
	}
	home := []msg.PlacementRepository{{RepoID: 3, Name: "dash", HomeMachineID: "m_server", HomeMachineName: "server"}}
	decision, _ = decideFirstMessagePlacement(nil, placementTargetOf(home, related), options, nil)
	if got := chosenInstance(t, decision, options); got != "inst_server" {
		t.Errorf("names a repository homed here and a chat on the PC: placed on %s, want the repository's home", got)
	}
}

func TestTheAgentIsToldWhenItRunsAwayFromHomeAndWhichChatsOverlap(t *testing.T) {
	placement := msg.SessionPlacement{MachineID: "m_server", MachineName: "server", AwayFromHome: true,
		Repositories:    []msg.PlacementRepository{{RepoID: 3, Name: "game", HomeMachineID: "m_pc", HomeMachineName: "pc"}},
		RelatedSessions: []msg.PlacementRelatedSession{{SessionID: "br_1", MachineID: "m_pc", MachineName: "pc", Goal: "town models"}}}
	note := placementNoteForAgent(placement, "pc cannot take it: its runner is not connected")
	for _, want := range []string{"home machine is pc", "Pc cannot take it: its runner is not connected, so this session runs on server",
		"`git fetch`", "push it before you finish", "- br_1, on pc, so its uncommitted changes are not here: town models", "bridge-sessions show <id>"} {
		if !strings.Contains(note, want) {
			t.Errorf("note lacks %q:\n%s", want, note)
		}
	}
	if note := placementNoteForAgent(msg.SessionPlacement{MachineID: "m_pc"}, ""); note != "" {
		t.Errorf("a session at home with no related chats is told %q", note)
	}
	if got := withPlacementNote("host prompt", "note"); got != "host prompt\n\n# Where this session runs\n\nnote" {
		t.Errorf("note after the prompt: %q", got)
	}
	if got := withPlacementNote("host prompt", ""); got != "host prompt" {
		t.Errorf("no note: %q", got)
	}
}

// withEveryBuildTool is a machine set up like the game's home.
func withEveryBuildTool() []runnerprotocol.Toolchain {
	return append(withCargo(), runnerprotocol.Toolchain{Name: "node", Path: "/usr/bin/node"})
}

func TestABusyHomeGivesARepositorysWorkToACalmMachineThatCanDoIt(t *testing.T) {
	home := placementTargetOf([]msg.PlacementRepository{{RepoID: 3, Name: "game", HomeMachineID: "m_pc", HomeMachineName: "pc"}}, nil)
	copies := map[string]bool{"m_pc": true, "m_media": true, "m_server": true}
	busyHome := func() []placementOption {
		options := placementOptionsForTest()
		options[0].load = calmLoad()
		options[1].load, options[1].toolchains = busyCPULoad(), withEveryBuildTool()
		options[2].load, options[2].toolchains = calmLoad(), withEveryBuildTool()
		return options
	}

	options := busyHome()
	decision, whyNot := decideFirstMessagePlacement(nil, home, options, copies)
	if got := chosenInstance(t, decision, options); got != "inst_media" {
		t.Errorf("busy home, calm media server with a copy and the tools: placed on %s, want the media server", got)
	}
	if whyNot != "pc is busy (it averaged 97% CPU over the last 5 minutes)" {
		t.Errorf("why the home did not take it: %q", whyNot)
	}
	if !strings.Contains(decision.reason, "pc is busy") || !strings.Contains(decision.reason, "media is not") {
		t.Errorf("reason does not say why it left the home: %q", decision.reason)
	}
	if reason := decision.candidates[1].Reason; !decision.candidates[1].Eligible || !strings.Contains(reason, "could take it, but is busy") {
		t.Errorf("the home's candidate should be eligible and say it is busy: %+v", decision.candidates[1])
	}

	calm := busyHome()
	calm[1].load = calmLoad()
	decision, _ = decideFirstMessagePlacement(nil, home, calm, copies)
	if got := chosenInstance(t, decision, calm); got != "inst_pc" {
		t.Errorf("calm home: placed on %s, want the home", got)
	}

	for name, c := range map[string]struct {
		needs  []msg.PlacementNeed
		copies map[string]bool
		change func([]placementOption)
		want   string
	}{
		"needs the GPU":                    {needs: []msg.PlacementNeed{msg.PlacementNeedGPU}, copies: copies, want: "gpu stays at its home"},
		"no other copy":                    {copies: map[string]bool{"m_pc": true, "m_server": true}, want: "media: it reported no copy that matches the repository"},
		"copies not known":                 {want: "media: it reported no copy that matches the repository"},
		"the other machine lacks node":     {copies: copies, change: func(o []placementOption) { o[2].toolchains = withCargo() }, want: "finds no node, which pc has"},
		"the other machine is busy too":    {copies: copies, change: func(o []placementOption) { o[2].load = shortOfMemoryLoad() }, want: "media: it averaged 1.0 GiB of free memory"},
		"the other machine's load unknown": {copies: copies, change: func(o []placementOption) { o[2].load = nil }, want: "media: its load is not known"},
		"the other machine is off":         {copies: copies, change: func(o []placementOption) { o[2].connected = false }, want: "media: its runner is not connected"},
		"the home's tools are not known":   {copies: copies, change: func(o []placementOption) { o[1].toolchains = nil }, want: "its build tools are not known"},
	} {
		options := busyHome()
		if c.change != nil {
			c.change(options)
		}
		decision, whyNot := decideFirstMessagePlacement(c.needs, home, options, c.copies)
		if got := chosenInstance(t, decision, options); got != "inst_pc" || whyNot != "" {
			t.Errorf("%s: placed on %s (%q), want the busy home", name, got, whyNot)
		}
		if !strings.Contains(decision.reason, "pc is busy") || !strings.Contains(decision.reason, c.want) {
			t.Errorf("%s: reason lacks %q: %q", name, c.want, decision.reason)
		}
	}

	related := placementTargetOf(nil, []msg.PlacementRelatedSession{{SessionID: "br_1", MachineID: "m_pc", MachineName: "pc"}})
	options = busyHome()
	decision, _ = decideFirstMessagePlacement(nil, related, options, copies)
	if got := chosenInstance(t, decision, options); got != "inst_pc" {
		t.Errorf("continues a chat on a busy PC: placed on %s, want beside the chat, whose files are there", got)
	}
}

func TestWorkThatNeedsNothingSkipsABusyRunner(t *testing.T) {
	options := placementOptionsForTest()
	options[1].load, options[2].load = calmLoad(), busyCPULoad()
	decision := decideFirstMessagePlacementByNeeds(nil, options)
	if got := chosenInstance(t, decision, options); got != "inst_pc" {
		t.Errorf("the media server has more free memory but is busy: placed on %s, want the PC", got)
	}
	if !strings.Contains(decision.reason, "media is busy (it averaged 97% CPU over the last 5 minutes)") {
		t.Errorf("reason does not name the busy machine it passed over: %q", decision.reason)
	}
}
