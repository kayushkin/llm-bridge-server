package landing

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// The host prompt section the made-up host rewrites, before and after; the
// before has no trailing newline, as a stored body often has none.
const (
	madeUpSectionBefore = "Notes are at `localhost:18191/api/items`."
	madeUpSectionAfter  = "Notes are at `localhost:1/notes/items`, with the session's token."
)

// madeUpBridge stands in for the bridge routes switch-callers calls for a
// narrow principal, a job's session principal and a prompt section. It
// answers only the made-up host's service token, and records every write.
type madeUpBridge struct {
	mutex            sync.Mutex
	sectionBody      string
	principalPatches []string
	grantsCreated    []map[string]string
	principalsMade   int
	jobPatches       []map[string]string
	jobPrincipal     string
	sectionWrites    []map[string]any
	// filesRendered is whether the collection's rendered file holds the
	// current render; fileDrifted, whether it was edited on disk since.
	filesRendered bool
	fileDrifted   bool
	// sectionWriteRefusal, when set, is the 400 the bridge answers a
	// section write with, having changed nothing.
	sectionWriteRefusal string
	// rendersAfterWrite is whether a section write renders the files.
	rendersAfterWrite bool
}

// outputs is the collection's one rendered file as the bridge reports it.
func (b *madeUpBridge) outputs() []map[string]any {
	return []map[string]any{{"id": 1, "path": "/made-up-home/AGENTS.md", "enabled": true, "exists_on_disk": true,
		"drifted": b.fileDrifted, "matches_render": b.filesRendered}}
}

func (b *madeUpBridge) start(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.mutex.Lock()
		defer b.mutex.Unlock()
		if r.Header.Get("X-LLM-Bridge-Service-Token") != "made-up-service-token-that-is-long-enough" {
			http.Error(w, "no service token", http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/principals/principals":
			b.principalsMade++
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "principal_000077"})
		case r.Method == http.MethodGet && r.URL.Path == "/principals/principals/principal_000077" && b.principalsMade > 0:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "principal_000077"})
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/principals/principals/"):
			b.principalPatches = append(b.principalPatches, string(body))
			_, _ = w.Write([]byte("{}"))
		case r.Method == http.MethodGet && r.URL.Path == "/grants/grants":
			held := []map[string]any{}
			for _, grant := range b.grantsCreated {
				held = append(held, map[string]any{"relation": grant["relation"], "resource_type": grant["resource_type"], "resource_id": grant["resource_id"], "revoked_at": 0})
			}
			_ = json.NewEncoder(w).Encode(held)
		case r.Method == http.MethodPost && r.URL.Path == "/grants/grants":
			var grant map[string]string
			_ = json.Unmarshal(body, &grant)
			b.grantsCreated = append(b.grantsCreated, grant)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write(body)
		case r.URL.Path == "/scheduler/api/jobs/31" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 31, "type": "agent", "session_principal_id": b.jobPrincipal})
		case r.URL.Path == "/scheduler/api/jobs/31" && r.Method == http.MethodPatch:
			var patch map[string]string
			_ = json.Unmarshal(body, &patch)
			b.jobPatches = append(b.jobPatches, patch)
			b.jobPrincipal = patch["session_principal_id"]
			_, _ = w.Write([]byte("{}"))
		case r.Method == http.MethodGet && r.URL.Path == "/prompt-collections":
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"collection": map[string]any{"id": 1},
				"outputs":    b.outputs(),
				"sections": []map[string]any{
					{"id": 6, "level": 2, "title": "Other", "body": "untouched", "tags": []string{"a"}, "position": 900, "enabled": true},
					{"id": 7, "level": 2, "title": "Notes", "body": b.sectionBody, "tags": []string{"notes"}, "position": 1000, "enabled": true},
				},
			}})
		case r.Method == http.MethodPut && r.URL.Path == "/prompt-sections/7":
			if b.sectionWriteRefusal != "" {
				http.Error(w, `{"error":"`+b.sectionWriteRefusal+`"}`, http.StatusBadRequest)
				return
			}
			var write map[string]any
			_ = json.Unmarshal(body, &write)
			b.sectionWrites = append(b.sectionWrites, write)
			b.sectionBody, _ = write["body"].(string)
			b.filesRendered = b.rendersAfterWrite
			answer := map[string]any{"view": map[string]any{"outputs": b.outputs()}, "written_files": []any{}}
			if !b.rendersAfterWrite {
				answer["refused_reason"] = "not rendered: /made-up-home/AGENTS.md changed on disk"
			}
			_ = json.NewEncoder(w).Encode(answer)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

// A narrow principal is made once, never an administrator, with only its
// grants; the job's sessions then run as it; a second run changes nothing.
func TestSwitchCallersMakesANarrowPrincipalAndRunsAJobsSessionsAsIt(t *testing.T) {
	requirePrograms(t, "bash", "jq", "curl")
	root, settings := madeUpHost(t)
	onlyRecords(t, settings, "NARROW_SERVICE_PRINCIPAL", "SCHEDULER_JOB_SESSION_PRINCIPAL")
	permissiveStubs(t, root)
	markStartedAndSignedInThroughBridge(t, root)
	bridge := &madeUpBridge{}
	pointAtBridge(t, settings, bridge.start(t).URL)

	plan, err := runLanding(t, root, "switch-callers", settings)
	if err != nil || !strings.Contains(plan, "would: service principal 'chat-replier', not an administrator, holding only can_use_messaging/messaging_capability/read_messages") ||
		!strings.Contains(plan, "would: run scheduler_job_000031's sessions as 'chat-replier', not the operator") {
		t.Fatalf("the plan (err %v) lacks the narrow principal or the job:\n%s", err, plan)
	}
	if len(bridge.grantsCreated)+len(bridge.jobPatches) != 0 {
		t.Fatal("switch-callers without --yes wrote to the bridge")
	}

	for run := 1; run <= 2; run++ {
		output, err := runLanding(t, root, "switch-callers", settings, "--yes")
		if err != nil {
			t.Fatalf("switch-callers --yes (run %d) failed: %v\n%s", run, err, output)
		}
	}
	if bridge.principalsMade != 1 {
		t.Errorf("the narrow principal was made %d times over two runs, want once", bridge.principalsMade)
	}
	if len(bridge.principalPatches) != 0 {
		t.Errorf("the narrow principal was patched (%q); it must never be made an administrator", bridge.principalPatches)
	}
	if len(bridge.grantsCreated) != 2 || bridge.grantsCreated[0]["resource_id"] != "read_messages" || bridge.grantsCreated[1]["resource_id"] != "send_messages" ||
		bridge.grantsCreated[0]["principal_id"] != "principal_000077" || bridge.grantsCreated[0]["relation"] != "can_use_messaging" {
		t.Errorf("grants created %v, want read_messages and send_messages once each for principal_000077", bridge.grantsCreated)
	}
	if len(bridge.jobPatches) != 1 || bridge.jobPatches[0]["session_principal_id"] != "principal_000077" || len(bridge.jobPatches[0]) != 1 {
		t.Errorf("job patches %v, want one setting only session_principal_id to principal_000077", bridge.jobPatches)
	}
	if _, err := os.Stat(filepath.Join(root, "secrets", "chat-replier.env")); err == nil {
		t.Error("a token file was written for the narrow principal; its sessions hold their own tokens")
	}
}

// A section is rewritten once, keeping everything but its body; a section
// edited since its .before was taken is refused; check says which is which.
func TestSwitchCallersRewritesAHostPromptSectionOnlyFromItsBeforeText(t *testing.T) {
	requirePrograms(t, "bash", "jq", "curl")
	root, settings := madeUpHost(t)
	onlyRecords(t, settings, "PROMPT_SECTION_REWRITE")
	permissiveStubs(t, root)
	markStartedAndSignedInThroughBridge(t, root)
	bridge := &madeUpBridge{sectionBody: madeUpSectionBefore, filesRendered: true, rendersAfterWrite: true}
	pointAtBridge(t, settings, bridge.start(t).URL)

	check, _ := runLanding(t, root, "check", settings)
	if !strings.Contains(check, "ok     prompt section 7 (Notes) still matches the text its rewrite was written against") {
		t.Errorf("check does not confirm the section:\n%s", check)
	}
	for run := 1; run <= 2; run++ {
		output, err := runLanding(t, root, "switch-callers", settings, "--yes")
		if err != nil {
			t.Fatalf("switch-callers --yes (run %d) failed: %v\n%s", run, err, output)
		}
		if run == 2 && !strings.Contains(output, "holds its new body already") {
			t.Errorf("the second run did not see the rewrite done:\n%s", output)
		}
	}
	if len(bridge.sectionWrites) != 1 {
		t.Fatalf("section writes %v, want one", bridge.sectionWrites)
	}
	write := bridge.sectionWrites[0]
	if write["body"] != madeUpSectionAfter || write["title"] != "Notes" || write["level"] != float64(2) || write["position"] != float64(1000) || write["enabled"] != true {
		t.Errorf("section write %v, want the after body with the section's own level, title, position and enabled", write)
	}

	bridge.sectionBody = "Someone edited this since."
	if check, _ := runLanding(t, root, "check", settings); !strings.Contains(check, "BLOCK  prompt section 7 (Notes) changed since") {
		t.Errorf("check does not block an edited section:\n%s", check)
	}
	output, err := runLanding(t, root, "switch-callers", settings, "--yes")
	if err == nil || !strings.Contains(output, "someone edited it, so it is left alone") {
		t.Errorf("switch-callers did not refuse an edited section (err %v):\n%s", err, output)
	}
	if len(bridge.sectionWrites) != 1 {
		t.Errorf("an edited section was written: %v", bridge.sectionWrites)
	}
}

// A principal an earlier run recorded that this bridge does not have (the
// imports were dropped and made again) is made again, not used.
func TestSwitchCallersMakesAgainAPrincipalTheBridgeNoLongerHas(t *testing.T) {
	requirePrograms(t, "bash", "jq", "curl")
	root, settings := madeUpHost(t)
	onlyRecords(t, settings, "NARROW_SERVICE_PRINCIPAL", "SCHEDULER_JOB_SESSION_PRINCIPAL")
	permissiveStubs(t, root)
	markStartedAndSignedInThroughBridge(t, root)
	bridge := &madeUpBridge{}
	pointAtBridge(t, settings, bridge.start(t).URL)
	writeFile(t, filepath.Join(root, "state", "principals", "chat-replier"), "principal_000999\n", 0o600)

	output, err := runLanding(t, root, "switch-callers", settings, "--yes")
	if err != nil {
		t.Fatalf("switch-callers --yes failed: %v\n%s", err, output)
	}
	if !strings.Contains(output, "principal_000999, recorded in") || bridge.principalsMade != 1 {
		t.Errorf("a recorded principal the bridge does not have was not made again (made %d):\n%s", bridge.principalsMade, output)
	}
	if len(bridge.jobPatches) != 1 || bridge.jobPatches[0]["session_principal_id"] != "principal_000077" {
		t.Errorf("job patches %v, want the job to run as the principal made again", bridge.jobPatches)
	}
}

// promptRewriteHost is the made-up host with two prompt rewrites, sections 7
// and 8, where the bridge holds only 7: a run that stops at 7 must name 8 as
// not tried.
func promptRewriteHost(t *testing.T, bridge *madeUpBridge) (root, settings string) {
	t.Helper()
	root, settings = madeUpHost(t)
	onlyRecords(t, settings, "PROMPT_SECTION_REWRITE")
	content, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, settings, string(content)+"\nPROMPT_SECTION_REWRITE=8 :: body\n", 0o600)
	writeFile(t, filepath.Join(root, "prompt-sections", "prompt_section_8.body.before"), "eight before", 0o600)
	writeFile(t, filepath.Join(root, "prompt-sections", "prompt_section_8.body.after"), "eight after", 0o600)
	permissiveStubs(t, root)
	markStartedAndSignedInThroughBridge(t, root)
	pointAtBridge(t, settings, bridge.start(t).URL)
	return root, settings
}

// The rehearsal's failure: the bridge refuses a section write with 400. The
// run stops there, shows what the bridge said, and names the sections
// rewritten, failed and not tried, and how to go on.
func TestSwitchCallersStopsAtARefusedPromptRewriteAndSaysWhatIsLeft(t *testing.T) {
	requirePrograms(t, "bash", "jq", "curl")
	bridge := &madeUpBridge{sectionBody: madeUpSectionBefore, filesRendered: true, rendersAfterWrite: true,
		sectionWriteRefusal: "nothing changed: collection 1 renders to a file this server may not write"}
	root, settings := promptRewriteHost(t, bridge)
	output, err := runLanding(t, root, "switch-callers", settings, "--yes")
	if err == nil {
		t.Fatalf("switch-callers answered success after a refused section write:\n%s", output)
	}
	for _, want := range []string{
		"the bridge refused prompt section 7:",
		"nothing changed: collection 1 renders to a file this server may not write",
		"Host prompt rewrites stopped at section 7.",
		"rewritten (or already rewritten): none",
		"not tried: 8",
		"run switch-callers --yes again",
		"ERROR: host prompt section 7 was not rewritten",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("switch-callers output lacks %q:\n%s", want, output)
		}
	}
	if len(bridge.sectionWrites) != 0 {
		t.Errorf("sections written: %v", bridge.sectionWrites)
	}
}

// A file edited on disk since the last render makes the bridge save a section
// and then refuse to render: the rewrite is not tried, and check blocks.
func TestAPromptRewriteWaitsForADriftedFile(t *testing.T) {
	requirePrograms(t, "bash", "jq", "curl")
	bridge := &madeUpBridge{sectionBody: madeUpSectionBefore, filesRendered: false, fileDrifted: true, rendersAfterWrite: true}
	root, settings := promptRewriteHost(t, bridge)
	if check, _ := runLanding(t, root, "check", settings); !strings.Contains(check, "BLOCK  prompt section 7: its collection renders to /made-up-home/AGENTS.md, which was edited since the last render") {
		t.Errorf("check does not block a drifted file:\n%s", check)
	}
	output, err := runLanding(t, root, "switch-callers", settings, "--yes")
	if err == nil || !strings.Contains(output, "apply or dismiss those edits on dash /files first") || !strings.Contains(output, "Host prompt rewrites stopped at section 7.") {
		t.Errorf("switch-callers did not stop before a drifted file (err %v):\n%s", err, output)
	}
	if len(bridge.sectionWrites) != 0 {
		t.Errorf("a section was written over a drifted file: %v", bridge.sectionWrites)
	}
}

// A write the bridge saved but did not render is reported as such, and a
// run after it does not take the saved body as done while the files lag.
func TestAPromptRewriteSavedButNotRenderedIsNotTakenAsDone(t *testing.T) {
	requirePrograms(t, "bash", "jq", "curl")
	bridge := &madeUpBridge{sectionBody: madeUpSectionBefore, filesRendered: true, rendersAfterWrite: false}
	root, settings := promptRewriteHost(t, bridge)
	output, err := runLanding(t, root, "switch-callers", settings, "--yes")
	if err == nil || !strings.Contains(output, "prompt section 7 holds its new body, but the bridge did not render its files: not rendered: /made-up-home/AGENTS.md changed on disk") {
		t.Fatalf("a saved but unrendered rewrite was not reported (err %v):\n%s", err, output)
	}
	output, err = runLanding(t, root, "switch-callers", settings, "--yes")
	if err == nil || !strings.Contains(output, "prompt section 7 holds its new body in the database, but these files do not hold it:") ||
		!strings.Contains(output, "/made-up-home/AGENTS.md (holds an older render)") {
		t.Errorf("the second run took the unrendered section as done (err %v):\n%s", err, output)
	}
}
