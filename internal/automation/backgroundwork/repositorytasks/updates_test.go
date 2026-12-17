package repositorytasks

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/cron"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/db"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/db/dbtest"
	"github.com/kayushkin/llm-bridge-server/internal/repositories/repos"
	"github.com/kayushkin/llm-bridge-server/postgresstorage/postgrestest"
)

func testStore(t *testing.T) *repos.Store {
	t.Helper()
	module, err := repos.Module()
	if err != nil {
		t.Fatal(err)
	}
	return repos.New(postgrestest.NewDatabase(t, module).Open(module))
}

func git(t *testing.T, path string, arguments ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", path}, arguments...)...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %q: %v: %s", arguments, err, output)
	}
	return strings.TrimSpace(string(output))
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0755); err != nil {
		t.Fatal(err)
	}
}

func register(t *testing.T, store *repos.Store, name, path, origin string) repos.Repo {
	t.Helper()
	registered := repos.Repo{Name: name, Path: path, GitRemote: origin}
	if _, err := store.UpsertRepo(&registered); err != nil {
		t.Fatal(err)
	}
	owned, err := store.SetProvenance(registered.ID, repos.ProvenanceOurs)
	if err != nil {
		t.Fatal(err)
	}
	return *owned
}

func clone(t *testing.T, store *repos.Store) repos.Repo {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_AUTHOR_NAME", "Example")
	t.Setenv("GIT_AUTHOR_EMAIL", "author@example.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "Example")
	t.Setenv("GIT_COMMITTER_EMAIL", "author@example.invalid")
	origin := t.TempDir()
	git(t, origin, "init", "-b", "trunk")
	write(t, filepath.Join(origin, "deploy.sh"), "#!/bin/sh\nexit 22\n")
	git(t, origin, "add", "deploy.sh")
	git(t, origin, "commit", "-m", "First")
	path := filepath.Join(t.TempDir(), "working ' copy")
	git(t, origin, "clone", origin, path)
	return register(t, store, "example", path, origin)
}

func publish(t *testing.T, repository repos.Repo, script string) string {
	t.Helper()
	write(t, filepath.Join(repository.GitRemote, "deploy.sh"), "#!/bin/sh\n"+script+"\n")
	git(t, repository.GitRemote, "commit", "-am", "Update the deploy")
	return git(t, repository.GitRemote, "rev-parse", "HEAD")
}

func onlyTask(t *testing.T, store *repos.Store) backgroundwork.Task {
	t.Helper()
	tasks, err := Tasks(store)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks: %+v, %v", tasks, err)
	}
	return tasks[0]
}

func runNow(t *testing.T, scheduler *cron.Scheduler, jobs *db.Store, id int64) db.Run {
	t.Helper()
	run, err := scheduler.RunJobNow(id)
	if err != nil || run == nil {
		t.Fatalf("run now: %+v, %v", run, err)
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		runs, err := jobs.ListRuns(id, 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(runs) == 1 && runs[0].ID == run.ID && runs[0].FinishedAt != nil {
			return runs[0]
		}
	}
	t.Fatal("repository update did not finish")
	return db.Run{}
}

func TestScheduledUpdateDeploysTheFetchedCommitOnce(t *testing.T) {
	store := testStore(t)
	repository := clone(t, store)
	revision := publish(t, repository, "git rev-parse HEAD >> .git/deploys")
	task := onlyTask(t, store)
	if task.Key != fmt.Sprintf("repository_update_%d", repository.ID) || task.RepositoryID != repository.ID || task.Group != backgroundwork.GroupRepositories || task.RecognizesCommand("deploy.sh") {
		t.Fatalf("wrong card or adopts an existing command: %+v", task)
	}
	registry, err := backgroundwork.NewRegistry(task)
	if err != nil {
		t.Fatal(err)
	}
	jobs := dbtest.NewStore(t)
	scheduler := cron.New(jobs)
	scheduler.SetBuiltinTasks(registry)
	if err := scheduler.EnsureBuiltinJobs(); err != nil {
		t.Fatal(err)
	}
	list, err := jobs.ListJobs()
	if err != nil || len(list) != 1 || list[0].Enabled || list[0].Type != db.JobTypeBuiltin {
		t.Fatalf("initial jobs: %+v, %v", list, err)
	}
	job := list[0]
	first := runNow(t, scheduler, jobs, job.ID)
	if first.Status != "success" || !strings.Contains(first.Output, revision) || !strings.Contains(first.Output, "has not confirmed") {
		t.Fatalf("first run: %+v", first)
	}
	if err := store.RecordDeployment(repository.ID, &repos.Deployment{CommitSHA: revision, DefaultBranch: "trunk", Branch: "trunk", OnDefault: true, SourcePath: repository.Path}); err != nil {
		t.Fatal(err)
	}
	second := runNow(t, scheduler, jobs, job.ID)
	if second.Status != "success" || !strings.Contains(second.Output, "already deployed") {
		t.Fatalf("second run: %+v", second)
	}
	calls, err := os.ReadFile(filepath.Join(repository.Path, ".git/deploys"))
	if err != nil || string(calls) != revision+"\n" {
		t.Fatalf("deploys: %q, %v", calls, err)
	}
}

func TestFailedDeployRetriesWithoutAnotherCommit(t *testing.T) {
	store := testStore(t)
	repository := clone(t, store)
	publish(t, repository, "echo attempt >> .git/deploys; echo build failed; exit 3")
	task := onlyTask(t, store)
	for range 2 {
		if _, err := task.Run(t.Context()); err == nil || !strings.Contains(err.Error(), "build failed") {
			t.Fatalf("expected the failure from deploy.sh, got %v", err)
		}
	}
	calls, err := os.ReadFile(filepath.Join(repository.Path, ".git/deploys"))
	if err != nil || string(calls) != "attempt\nattempt\n" {
		t.Fatalf("deploys: %q, %v", calls, err)
	}
}

func TestUpdaterRefusesUnsafeCheckouts(t *testing.T) {
	for _, reason := range []string{"dirty", "untracked", "local commit", "diverged", "wrong branch", "detached", "changed origin", "retired", "worktree", "symlink"} {
		t.Run(reason, func(t *testing.T) {
			store := testStore(t)
			repository := clone(t, store)
			task := onlyTask(t, store)
			if reason != "local commit" {
				publish(t, repository, "touch .git/deploys")
			}
			switch reason {
			case "dirty":
				write(t, filepath.Join(repository.Path, "deploy.sh"), "local changes")
			case "untracked":
				write(t, filepath.Join(repository.Path, "local"), "local changes")
			case "local commit", "diverged":
				git(t, repository.Path, "commit", "--allow-empty", "-m", "Local")
			case "wrong branch":
				git(t, repository.Path, "switch", "-c", "feature")
			case "detached":
				git(t, repository.Path, "switch", "--detach")
			case "changed origin":
				git(t, repository.Path, "remote", "set-url", "origin", t.TempDir())
			case "retired":
				if _, err := store.RetireRepo(repository.ID, "retired for test"); err != nil {
					t.Fatal(err)
				}
			case "worktree":
				path := filepath.Join(t.TempDir(), "linked")
				git(t, repository.Path, "worktree", "add", "-b", "feature", path)
				repository.Path = path
				task = updateTask(store, register(t, store, "linked", path, repository.GitRemote), 1)
			case "symlink":
				git(t, repository.GitRemote, "rm", "deploy.sh")
				if err := os.Symlink("other", filepath.Join(repository.GitRemote, "deploy.sh")); err != nil {
					t.Fatal(err)
				}
				git(t, repository.GitRemote, "add", "deploy.sh")
				git(t, repository.GitRemote, "commit", "-m", "Replace executable with symlink")
			}
			before := git(t, repository.Path, "rev-parse", "HEAD")
			if output, err := task.Run(t.Context()); err == nil {
				t.Fatalf("accepted %s: %s", reason, output)
			}
			if after := git(t, repository.Path, "rev-parse", "HEAD"); before != after {
				t.Fatalf("moved from %s to %s", before, after)
			}
			if _, err := os.Stat(filepath.Join(repository.Path, ".git/deploys")); reason != "worktree" && !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("deploy ran: %v", err)
			}
		})
	}
}

func TestOnlyLocalLiveOwnedDeployableRepositoriesGetJobs(t *testing.T) {
	store := testStore(t)
	repository := clone(t, store)
	for _, name := range []string{"vendored", "retired", "elsewhere", "unstated"} {
		other := register(t, store, name, repository.Path, repository.GitRemote)
		var err error
		switch name {
		case "vendored":
			_, err = store.SetProvenance(other.ID, repos.ProvenanceVendored)
		case "unstated":
			_, err = store.SetProvenance(other.ID, repos.ProvenanceUnstated)
		case "retired":
			_, err = store.RetireRepo(other.ID, "retired")
		case "elsewhere":
			_, err = store.SetHomeMachine(other.ID, "runner")
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	register(t, store, "library", t.TempDir(), repository.GitRemote)
	register(t, store, "no-origin", repository.Path, "")
	task := onlyTask(t, store)
	if task.RepositoryID != repository.ID || task.DefaultEnabled || task.Problem() != "" {
		t.Fatalf("unexpected task: %+v", task)
	}
}

func TestRenameKeepsTheScheduleAndRetirementStopsIt(t *testing.T) {
	store := testStore(t)
	repository := clone(t, store)
	jobs := dbtest.NewStore(t)
	boot := func() db.Job {
		t.Helper()
		tasks, err := Tasks(store)
		if err != nil {
			t.Fatal(err)
		}
		registry, err := backgroundwork.NewRegistry(tasks...)
		if err != nil {
			t.Fatal(err)
		}
		scheduler := cron.New(jobs)
		scheduler.SetBuiltinTasks(registry)
		if err := scheduler.EnsureBuiltinJobs(); err != nil {
			t.Fatal(err)
		}
		if err := ReconcileJobs(jobs, registry); err != nil {
			t.Fatal(err)
		}
		list, err := jobs.ListJobs()
		if err != nil || len(list) != 1 {
			t.Fatalf("jobs: %+v, %v", list, err)
		}
		return list[0]
	}
	first := boot()
	on, schedule := true, "15 * * * *"
	if err := jobs.UpdateJob(first.ID, db.JobPatch{Enabled: &on, Schedule: &schedule}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetIdentity(repository.ID, repos.RepoIdentity{Name: "renamed", Path: repository.Path, GitRemote: repository.GitRemote}); err != nil {
		t.Fatal(err)
	}
	if job := boot(); job.ID != first.ID || job.Name != "Update renamed" || !job.Enabled || job.Schedule != schedule {
		t.Fatalf("after rename: %+v", job)
	}
	if _, err := store.RetireRepo(repository.ID, "example retired"); err != nil {
		t.Fatal(err)
	}
	if job := boot(); job.ID != first.ID || job.Enabled || job.Schedule != schedule {
		t.Fatalf("after retirement: %+v", job)
	}
}
