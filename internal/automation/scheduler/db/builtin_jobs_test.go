package db

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func scanDefaults() BuiltinJobDefaults {
	return BuiltinJobDefaults{
		Task: "prompt_file_scan", Name: "Carry prompt-file edits back", Description: "Scans prompt files.",
		Schedule: "*/15 * * * *", Enabled: true, TimeoutSeconds: 300,
	}
}

func recognizesFilesScan(command string) bool { return strings.Contains(command, "/files/scan") }

var adoptsFilesScan = ShellJobAdoption{Recognizes: recognizesFilesScan}

func createShellJob(t *testing.T, store *Store, name, command string, enabled bool) *Job {
	t.Helper()
	job, err := store.CreateJobFull(Job{Name: name, Schedule: "0 3 * * *", Command: command, Type: "shell", Enabled: enabled, TimeoutSecs: 90})
	if err != nil {
		t.Fatal(err)
	}
	return job
}

// With no shell job running its command, the task's job is created from its
// defaults, and a second start finds it and changes nothing.
func TestEnsureBuiltinJobCreatesTheJobOnceWhenNoShellJobRunsTheTask(t *testing.T) {
	store := testStore(t)
	createShellJob(t, store, "unrelated", "echo hello", true)

	outcome, err := store.EnsureBuiltinJob(scanDefaults(), adoptsFilesScan)
	if err != nil {
		t.Fatal(err)
	}
	created, isCreated := outcome.(BuiltinJobCreated)
	if !isCreated {
		t.Fatalf("got %#v, want the job created", outcome)
	}
	job := created.Job
	if job.Type != JobTypeBuiltin || job.BuiltinTask != "prompt_file_scan" || job.Name != "Carry prompt-file edits back" ||
		job.Schedule != "*/15 * * * *" || !job.Enabled || job.TimeoutSecs != 300 || job.Command != "" {
		t.Fatalf("created %+v", job)
	}

	again, err := store.EnsureBuiltinJob(scanDefaults(), adoptsFilesScan)
	if err != nil {
		t.Fatal(err)
	}
	found, isFound := again.(BuiltinJobFound)
	if !isFound || found.Job.ID != job.ID {
		t.Fatalf("second start: got %#v, want job %d found", again, job.ID)
	}
	jobs, err := store.ListJobs()
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 2 {
		t.Fatalf("%d jobs after two starts, want the shell job and one built-in job", len(jobs))
	}
}

// The one shell job that runs the task's command becomes the task's job in
// place: same id, schedule, on/off, hold, timeout and runs, an empty command,
// and the command it ran kept in its description.
func TestEnsureBuiltinJobAdoptsTheOneShellJobThatRunsTheTask(t *testing.T) {
	store := testStore(t)
	command := `curl -sfS -X POST http://localhost:8160/files/scan`
	shell := createShellJob(t, store, "scan files", command, false)
	hold := time.Now().Add(48 * time.Hour).UTC().Truncate(time.Microsecond)
	if err := store.SetHold(shell.ID, hold); err != nil {
		t.Fatal(err)
	}
	run, err := store.CreateRun(shell.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.FinishRun(run.ID, "success", "scanned"); err != nil {
		t.Fatal(err)
	}

	outcome, err := store.EnsureBuiltinJob(scanDefaults(), adoptsFilesScan)
	if err != nil {
		t.Fatal(err)
	}
	adopted, isAdopted := outcome.(BuiltinJobAdopted)
	if !isAdopted {
		t.Fatalf("got %#v, want the shell job adopted", outcome)
	}
	if adopted.FormerCommand != command {
		t.Errorf("former command %q, want %q", adopted.FormerCommand, command)
	}
	job, err := store.GetJob(shell.ID)
	if err != nil {
		t.Fatal(err)
	}
	if job.Type != JobTypeBuiltin || job.BuiltinTask != "prompt_file_scan" || job.Command != "" {
		t.Errorf("not converted: %+v", job)
	}
	if job.Schedule != "0 3 * * *" || job.Enabled || job.TimeoutSecs != 90 || job.HoldUntil == nil || !job.HoldUntil.Equal(hold) {
		t.Errorf("lost what a person set: %+v", job)
	}
	if job.Name != "Carry prompt-file edits back" || !strings.Contains(job.Description, command) || !strings.HasPrefix(job.Description, "Scans prompt files.") {
		t.Errorf("name %q, description %q", job.Name, job.Description)
	}
	runs, err := store.ListRuns(shell.ID, MaxRunsListed)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].ID != run.ID {
		t.Errorf("runs %+v, want the shell job's run kept", runs)
	}
	if again, err := store.EnsureBuiltinJob(scanDefaults(), adoptsFilesScan); err != nil {
		t.Fatal(err)
	} else if _, isFound := again.(BuiltinJobFound); !isFound {
		t.Errorf("second start: got %#v, want found", again)
	}
}

// Two shell jobs running the command, both on: neither is converted and no
// job is created, so the task has none until a person settles it.
func TestEnsureBuiltinJobConvertsNothingWhenSeveralShellJobsRunTheTask(t *testing.T) {
	store := testStore(t)
	first := createShellJob(t, store, "scan", "curl -X POST localhost:8160/files/scan", true)
	second := createShellJob(t, store, "scan again", "curl -sfS -X POST http://127.0.0.1:8160/files/scan", true)

	outcome, err := store.EnsureBuiltinJob(scanDefaults(), adoptsFilesScan)
	if err != nil {
		t.Fatal(err)
	}
	ambiguous, isAmbiguous := outcome.(BuiltinJobAmbiguous)
	if !isAmbiguous || !reflect.DeepEqual(ambiguous.MatchingJobIDs, []int64{first.ID, second.ID}) {
		t.Fatalf("got %#v, want both ids named", outcome)
	}
	jobs, err := store.ListJobs()
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range jobs {
		if job.Type != "shell" {
			t.Errorf("job %d became %s", job.ID, job.Type)
		}
	}
	if len(jobs) != 2 {
		t.Errorf("%d jobs, want the two shell jobs and nothing created", len(jobs))
	}

	// Switching one off settles it: the one left on is converted.
	off := false
	if err := store.UpdateJob(first.ID, JobPatch{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	outcome, err = store.EnsureBuiltinJob(scanDefaults(), adoptsFilesScan)
	if err != nil {
		t.Fatal(err)
	}
	if adopted, isAdopted := outcome.(BuiltinJobAdopted); !isAdopted || adopted.Job.ID != second.ID {
		t.Fatalf("got %#v, want job %d adopted", outcome, second.ID)
	}
}

func TestShellJobsToAdoptLooksOnlyAtShellJobs(t *testing.T) {
	jobs := []Job{
		{ID: 1, Type: "agent", Prompt: "/files/scan", Enabled: true},
		{ID: 2, Type: "shell", Command: "/files/scan", Enabled: false},
		{ID: 3, Type: JobTypeBuiltin, BuiltinTask: "prompt_file_scan", Enabled: true},
	}
	matching, ambiguous := ShellJobsToAdopt(jobs, adoptsFilesScan)
	if ambiguous || len(matching) != 1 || matching[0].ID != 2 {
		t.Fatalf("got %+v, want job 2 alone, though it is off", matching)
	}
}

// A task renamed in code takes over the built-in job of its former key in
// place: same id, schedule, on/off and runs, the new key, name and
// description, and the description says what the job ran before. A second
// start finds it under the new key.
func TestEnsureBuiltinJobTakesOverTheJobOfARenamedTask(t *testing.T) {
	store := testStore(t)
	former, err := store.EnsureBuiltinJob(BuiltinJobDefaults{
		Task: "tool_update", Name: "Tool update", Description: "Updates two tools.", Schedule: "15 4 * * *", Enabled: true, TimeoutSeconds: 600,
	}, ShellJobAdoption{Recognizes: func(string) bool { return false }})
	if err != nil {
		t.Fatal(err)
	}
	formerJob := former.(BuiltinJobCreated).Job
	schedule, off := "20 5 * * *", false
	if err := store.UpdateJob(formerJob.ID, JobPatch{Schedule: &schedule, Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	run, err := store.CreateRun(formerJob.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.FinishRun(run.ID, "success", "updated"); err != nil {
		t.Fatal(err)
	}

	renamedDefaults := BuiltinJobDefaults{
		Task: "first_tool_update", Name: "Update the first tool", Description: "Updates the first tool.",
		Schedule: "0 1 * * *", Enabled: true, TimeoutSeconds: 300, FormerTasks: []string{"tool_update"},
	}
	outcome, err := store.EnsureBuiltinJob(renamedDefaults, ShellJobAdoption{Recognizes: func(string) bool { return false }})
	if err != nil {
		t.Fatal(err)
	}
	renamed, isRenamed := outcome.(BuiltinJobRenamed)
	if !isRenamed || renamed.FormerTask != "tool_update" {
		t.Fatalf("got %#v, want the former task's job renamed", outcome)
	}
	job := renamed.Job
	if job.ID != formerJob.ID || job.BuiltinTask != "first_tool_update" || job.Name != "Update the first tool" ||
		job.Schedule != "20 5 * * *" || job.Enabled || job.Type != JobTypeBuiltin {
		t.Fatalf("renamed %+v", job)
	}
	if !strings.HasPrefix(job.Description, "Updates the first tool.") || !strings.Contains(job.Description, `ran task tool_update, named "Tool update"`) {
		t.Fatalf("description %q does not say what the job ran before", job.Description)
	}
	runs, err := store.ListRuns(job.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].ID != run.ID {
		t.Fatalf("runs after the rename: %+v, want run %d kept", runs, run.ID)
	}

	again, err := store.EnsureBuiltinJob(renamedDefaults, ShellJobAdoption{Recognizes: func(string) bool { return false }})
	if err != nil {
		t.Fatal(err)
	}
	if found, isFound := again.(BuiltinJobFound); !isFound || found.Job.ID != job.ID {
		t.Fatalf("second start: got %#v, want job %d found", again, job.ID)
	}
}

func boardOfCommand(command string) string {
	_, board, _ := strings.Cut(command, "-board ")
	return board
}

// A task that merges takes every switched-on job running its command: the
// first by id becomes its job, keeps its schedule and gets the sum of the
// timeouts, and the others are switched off with a note. A job left off stays
// as it was. The seed sees every taken command before anything is written.
func TestEnsureBuiltinJobMergesTheSwitchedOnJobsOfATaskThatTakesAList(t *testing.T) {
	store := testStore(t)
	first := createShellJob(t, store, "curate a", "curate -board a", true)
	setAside := createShellJob(t, store, "curate b", "curate -board b", false)
	second := createShellJob(t, store, "curate c", "curate -board c", true)
	createShellJob(t, store, "unrelated", "echo hello", true)

	var seeded []string
	adoption := ShellJobAdoption{
		Recognizes:         func(command string) bool { return strings.HasPrefix(command, "curate ") },
		MergesMatchingJobs: true,
		Seed: func(commands []string) error {
			for _, command := range commands {
				seeded = append(seeded, boardOfCommand(command))
			}
			return nil
		},
	}
	outcome, err := store.EnsureBuiltinJob(scanDefaults(), adoption)
	if err != nil {
		t.Fatal(err)
	}
	merged, isMerged := outcome.(BuiltinJobMerged)
	if !isMerged {
		t.Fatalf("got %#v, want the jobs merged", outcome)
	}
	if merged.Job.ID != first.ID || !reflect.DeepEqual(merged.SwitchedOffJobIDs, []int64{second.ID}) ||
		!reflect.DeepEqual(merged.FormerCommands, []string{"curate -board a", "curate -board c"}) {
		t.Fatalf("merged %+v", merged)
	}
	if !reflect.DeepEqual(seeded, []string{"a", "c"}) {
		t.Fatalf("seeded %v, want the boards of the two switched-on jobs", seeded)
	}
	kept, err := store.GetJob(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if kept.Type != JobTypeBuiltin || kept.BuiltinTask != "prompt_file_scan" || kept.TimeoutSecs != 180 || !kept.Enabled ||
		kept.Schedule != "0 3 * * *" || !strings.Contains(kept.Description, "curate -board c") {
		t.Fatalf("kept job %+v", kept)
	}
	switchedOff, err := store.GetJob(second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if switchedOff.Enabled || switchedOff.Type != "shell" || switchedOff.Command != "curate -board c" ||
		!strings.Contains(switchedOff.Description, "built-in job") {
		t.Fatalf("switched-off job %+v", switchedOff)
	}
	untouched, err := store.GetJob(setAside.ID)
	if err != nil {
		t.Fatal(err)
	}
	if untouched.Enabled || untouched.Type != "shell" || untouched.Description != "" {
		t.Fatalf("the job that was off changed: %+v", untouched)
	}
}

// A seed that refuses the commands writes nothing: the shell job stays a
// shell job and no job is created.
func TestEnsureBuiltinJobWritesNothingWhenTheSeedRefuses(t *testing.T) {
	store := testStore(t)
	job := createShellJob(t, store, "scan", "curl -X POST localhost:8160/files/scan?unknown=1", true)
	refusal := errors.New("unknown argument")
	adoption := ShellJobAdoption{Recognizes: recognizesFilesScan, Seed: func([]string) error { return refusal }}

	outcome, err := store.EnsureBuiltinJob(scanDefaults(), adoption)
	if err != nil {
		t.Fatal(err)
	}
	refused, isRefused := outcome.(BuiltinJobSeedRefused)
	if !isRefused || !errors.Is(refused.Err, refusal) || !reflect.DeepEqual(refused.MatchingJobIDs, []int64{job.ID}) {
		t.Fatalf("got %#v, want the seed's refusal", outcome)
	}
	jobs, err := store.ListJobs()
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].Type != "shell" || jobs[0].Command != job.Command {
		t.Fatalf("jobs after a refused seed: %+v", jobs)
	}
}
