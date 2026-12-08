package db

import (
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

	outcome, err := store.EnsureBuiltinJob(scanDefaults(), recognizesFilesScan)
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

	again, err := store.EnsureBuiltinJob(scanDefaults(), recognizesFilesScan)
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

	outcome, err := store.EnsureBuiltinJob(scanDefaults(), recognizesFilesScan)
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
	if again, err := store.EnsureBuiltinJob(scanDefaults(), recognizesFilesScan); err != nil {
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

	outcome, err := store.EnsureBuiltinJob(scanDefaults(), recognizesFilesScan)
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
	outcome, err = store.EnsureBuiltinJob(scanDefaults(), recognizesFilesScan)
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
	matching := ShellJobsToAdopt(jobs, recognizesFilesScan)
	if len(matching) != 1 || matching[0].ID != 2 {
		t.Fatalf("got %+v, want job 2 alone, though it is off", matching)
	}
}
