// Package repositorytasks builds one opt-in updater per local repository.
// The scheduler keeps the switch and schedule. The deployment ledger tells
// each run whether the commit it fetched still needs a deploy.
package repositorytasks

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/db"
	"github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/executor"
	"github.com/kayushkin/llm-bridge-server/internal/repositories/repos"
)

const taskPrefix = "repository_update_"

// ReconcileJobs keeps the scheduler's display names in step with renames.
// When a repository leaves the registry, stop its ticks but keep the job
// and its history. Restoring the checkout then requires a fresh opt-in.
func ReconcileJobs(jobs *db.Store, registry *backgroundwork.Registry) error {
	list, err := jobs.ListJobs()
	if err != nil {
		return fmt.Errorf("reading repository update jobs: %w", err)
	}
	for _, job := range list {
		if job.Type != db.JobTypeBuiltin || !strings.HasPrefix(job.BuiltinTask, taskPrefix) {
			continue
		}
		task, present := registry.Task(job.BuiltinTask)
		switch {
		case !present && job.Enabled:
			off := false
			if err := jobs.UpdateJob(job.ID, db.JobPatch{Enabled: &off}); err != nil {
				return fmt.Errorf("disabling missing task %s: %w", job.BuiltinTask, err)
			}
			log.Printf("disabled %s because this server no longer has that repository update task", job.BuiltinTask)
		case present && job.Name != task.Title:
			if err := jobs.UpdateJob(job.ID, db.JobPatch{Name: &task.Title}); err != nil {
				return fmt.Errorf("renaming job for %s: %w", task.Key, err)
			}
		}
	}
	return nil
}

// Tasks reads the live repos in name order. A repo's ID survives a rename.
func Tasks(store *repos.Store) ([]backgroundwork.Task, error) {
	ours := repos.ProvenanceOurs
	repositories, err := store.ListRepos(repos.ListFilter{Provenance: &ours})
	if err != nil {
		return nil, fmt.Errorf("listing repositories for updates: %w", err)
	}
	var tasks []backgroundwork.Task
	for _, repository := range repositories {
		if !localRepository(repository) {
			continue
		}
		// A missing script is normal for a library. Leave other read
		// failures visible on the card without blocking server startup.
		err := checkDeployScript(repository.Path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		tasks = append(tasks, updateTask(store, repository, len(tasks)))
	}
	return tasks, nil
}

func localRepository(repository repos.Repo) bool {
	return repository.Provenance == repos.ProvenanceOurs && repository.RetiredAt == nil &&
		repository.HomeMachineID == "" && filepath.IsAbs(repository.Path) && repository.GitRemote != ""
}

func checkDeployScript(path string) error {
	script, err := os.Lstat(filepath.Join(path, "deploy.sh"))
	if err != nil {
		return err
	}
	if !script.Mode().IsRegular() || script.Mode().Perm()&0111 == 0 {
		return errors.New("deploy.sh must be a regular executable file")
	}
	return nil
}

func updateTask(store *repos.Store, repository repos.Repo, index int) backgroundwork.Task {
	// Spread the first schedules five minutes apart. An existing job always
	// keeps the schedule the operator chose.
	minutes := index * 5
	return backgroundwork.Task{
		Key:               fmt.Sprintf("%s%d", taskPrefix, repository.ID),
		Title:             "Update " + repository.Name,
		RepositoryID:      repository.ID,
		Description:       "Pulls new commits from the default branch on origin only when the checkout is clean and can fast-forward. Runs ./deploy.sh if the latest deployment differs or is missing. Run now can restart services and interrupt sessions even when the schedule is off.",
		Group:             backgroundwork.GroupRepositories,
		Kind:              backgroundwork.KindScheduled,
		DefaultEnabled:    false,
		DefaultSchedule:   fmt.Sprintf("%d %d * * *", minutes%60, (5+minutes/60)%24),
		DefaultTimeout:    30 * time.Minute,
		RecognizesCommand: func(string) bool { return false },
		Problem: func() string {
			if err := checkDeployScript(repository.Path); err != nil {
				return err.Error()
			}
			return ""
		},
		Run: func(ctx context.Context) (string, error) {
			return update(ctx, store, repository)
		},
	}
}

// Recheck the record by ID before touching the clone. A change of origin
// or folder while the server is running must never redirect a scheduled run.
func checkRegistration(store *repos.Store, registered repos.Repo) error {
	current, err := store.GetRepo(registered.ID)
	if err != nil {
		return fmt.Errorf("reading repository %d: %w", registered.ID, err)
	}
	if !localRepository(*current) || current.Path != registered.Path || current.GitRemote != registered.GitRemote {
		return fmt.Errorf("repository %d changed or is no longer ours on this server, refusing to update", registered.ID)
	}
	return nil
}

func update(ctx context.Context, store *repos.Store, repository repos.Repo) (string, error) {
	if err := checkRegistration(store, repository); err != nil {
		return "", err
	}
	tree := checkout{path: repository.Path, remote: repository.GitRemote}
	branch, revision, err := tree.fastForward(ctx)
	if err != nil {
		return "", fmt.Errorf("%s: %w", repository.Name, err)
	}
	if err := checkRegistration(store, repository); err != nil {
		return "", err
	}
	previous, err := store.ListDeployments(repository.ID, 1)
	if err != nil {
		return "", fmt.Errorf("reading the latest deployment: %w", err)
	}
	target := fmt.Sprintf("%s on %s at %s", repository.Name, branch, revision)
	if len(previous) > 0 && previous[0].CommitSHA == revision {
		return target + " is already deployed.", nil
	}
	if err := tree.checkDeploy(ctx, branch, revision); err != nil {
		return "", fmt.Errorf("%s: %w", target, err)
	}
	// Pass the path as data. A login shell gives deploy.sh the same build
	// tools as a deploy from a session button. The script runs deploy-gate.
	output, err := executor.RunProgramInItsOwnProcessGroup(ctx, "bash", []string{
		"-lc", `cd -- "$1" && exec ./deploy.sh`, "repository-update", repository.Path,
	}, []string{"GIT_TERMINAL_PROMPT=0"})
	if err != nil {
		return "", fmt.Errorf("%s: ./deploy.sh: %w\n%s", target, err, output)
	}
	latest, err := store.ListDeployments(repository.ID, 1)
	if err != nil {
		return "", fmt.Errorf("%s: checking the deployment ledger: %w\n%s", target, err, output)
	}
	if len(latest) > 0 && latest[0].CommitSHA == revision {
		return target + " deployed.\n" + output, nil
	}
	// A detached deploy can restart this very process. It records its
	// revision after the restart, so never call the handoff a live deploy.
	return target + " sent to ./deploy.sh. The ledger has not confirmed this revision.\n" + output, nil
}
