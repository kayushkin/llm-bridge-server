package atstake

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/irreversibleactions"
)

// shell runs a script in directory and fails the test when any line fails.
func shell(t *testing.T, directory, script string) {
	t.Helper()
	command := exec.Command("bash", "-euo", "pipefail", "-c", script)
	command.Dir = directory
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("setup: %v\n%s\n%s", err, script, output)
	}
}

// TestMain keeps the developer's own git settings out of the temporary repos.
func TestMain(m *testing.M) {
	for name, value := range map[string]string{
		"GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "test", "GIT_AUTHOR_EMAIL": "test@example.com",
		"GIT_COMMITTER_NAME": "test", "GIT_COMMITTER_EMAIL": "test@example.com",
	} {
		if err := os.Setenv(name, value); err != nil {
			panic(err)
		}
	}
	os.Exit(m.Run())
}

// newClone makes a bare origin with one commit on main and a clone of it at
// <temp>/app, holding two.txt, one.txt and an ignore file, and returns the
// clone.
func newClone(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	shell(t, root, `
		git init -q --bare -b main origin.git
		git clone -q origin.git app 2>/dev/null
		cd app
		seq 1 20 > one.txt; seq 1 20 > two.txt; echo 'build/' > .gitignore
		git add . && git commit -qm first && git push -q origin main
		git remote set-head origin main`)
	return filepath.Join(root, "app")
}

func judgeCommand(t *testing.T, directory, command string) []Stake {
	t.Helper()
	classifier, err := irreversibleactions.NewClassifier(irreversibleactions.Settings{})
	if err != nil {
		t.Fatal(err)
	}
	input, err := json.Marshal(map[string]string{"command": command})
	if err != nil {
		t.Fatal(err)
	}
	findings, err := classifier.Classify(irreversibleactions.Call{
		ToolName: "Bash", ToolInput: input, CurrentDirectory: directory, HomeDirectory: filepath.Dir(directory),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return Judge(ctx, findings)
}

// filesUnder reads every file below directory, .git included, so a test can
// tell that asking changed nothing.
func filesUnder(t *testing.T, directory string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		content, err := os.ReadFile(path)
		files[path] = string(content)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

const (
	featureBranch = `git switch -qc feature; sed -i 's/^5$/five/' one.txt; git commit -qam five; sed -i 's/^15$/fifteen/' one.txt; git commit -qam fifteen; git switch -q main; `
	mainMovesOn   = `echo more >> two.txt; git commit -qam "main moves on"; `
	worktreeAdded = `git worktree add -q -b feature ../app-wt-feature; `
)

type scenario struct {
	name    string
	setup   string
	command string
	want    Answer
	said    string
}

func runScenarios(t *testing.T, scenarios []scenario) {
	t.Helper()
	for _, each := range scenarios {
		t.Run(each.name, func(t *testing.T) {
			t.Parallel()
			clone := newClone(t)
			shell(t, clone, each.setup)
			before := filesUnder(t, filepath.Dir(clone))
			stakes := judgeCommand(t, clone, each.command)
			if len(stakes) != 1 {
				t.Fatalf("%d stakes, want 1: %+v", len(stakes), stakes)
			}
			if got := stakes[0]; got.AtStake != each.want || !strings.Contains(got.GitSaid, each.said) {
				t.Errorf("%s\n got %s: %s\nwant %s: …%s…", each.command, got.AtStake, got.GitSaid, each.want, each.said)
			}
			after := filesUnder(t, filepath.Dir(clone))
			for path, content := range before {
				if after[path] != content {
					t.Errorf("asking changed %s", path)
				}
			}
			if len(after) != len(before) {
				t.Errorf("asking left %d files where there were %d", len(after), len(before))
			}
		})
	}
}

func TestWorktreeRemoval(t *testing.T) {
	t.Parallel()
	runScenarios(t, []scenario{
		{"clean", worktreeAdded, "git worktree remove --force ../app-wt-feature", No, "clean, not locked"},
		{"changed", worktreeAdded + "echo x >> ../app-wt-feature/one.txt", "git worktree remove --force ../app-wt-feature", Yes, "1 changed or untracked files: one.txt"},
		{"untracked", worktreeAdded + "echo x > ../app-wt-feature/new.txt", "git worktree remove -f ../app-wt-feature", Yes, "new.txt"},
		{"only ignored files", worktreeAdded + "mkdir ../app-wt-feature/build; echo x > ../app-wt-feature/build/out", "git worktree remove --force ../app-wt-feature", No, "clean"},
		{"locked and clean", worktreeAdded + "git worktree lock --reason 'agent at work' ../app-wt-feature", "git worktree remove --force ../app-wt-feature", Yes, "locked (agent at work)"},
		{"named by the end of its path", worktreeAdded + "echo x > ../app-wt-feature/new.txt", "git worktree remove --force app-wt-feature", Yes, "new.txt"},
		{"through a variable and the home", worktreeAdded + "echo x > ../app-wt-feature/new.txt", "W=~/app-wt-feature; git -C ~/app worktree remove --force $W", Yes, "new.txt"},
		{"after a cd in a subshell", worktreeAdded + "mkdir ui; echo x > ../app-wt-feature/new.txt", "(cd ui/deep && true); git worktree remove --force ../app-wt-feature", Yes, "new.txt"},
		{"no such worktree", "true", "git worktree remove --force ../app-wt-feature", No, "no such worktree"},
		{"folder already gone", worktreeAdded + "rm -r ../app-wt-feature", "git worktree remove --force ../app-wt-feature", No, "already gone"},
		{"detached at a commit of main", "git worktree add -q --detach ../app-wt-check", "git worktree remove --force ../app-wt-check", No, "its commits are on a branch"},
		{"detached with a commit of its own", "git worktree add -q --detach ../app-wt-check; cd ../app-wt-check; echo x >> one.txt; git commit -qam x", "git worktree remove --force ../app-wt-check", Yes, "1 commits not merged"},
		{"unknown variable", worktreeAdded, `git worktree remove --force "$W"`, Unknown, "variable"},
		{"not a repo", "true", "git -C / worktree remove --force app-wt-feature", Unknown, "not a git repository"},
	})
}

func TestBranchDeletion(t *testing.T) {
	t.Parallel()
	runScenarios(t, []scenario{
		{"unmerged", featureBranch, "git branch -D feature", Yes, "feature has 2 commits not merged"},
		{"merged and pushed", featureBranch + "git merge -q feature; git push -q", "git branch -D feature", No, "contained in origin/main"},
		{"merged here only", featureBranch + "git merge -q --no-ff -m merge feature", "git branch -D feature", No, "contained in main"},
		{"pushed but not merged", featureBranch + "git push -q origin feature", "git branch -D feature", No, "contained in origin/feature"},
		{"on another local branch", featureBranch + "git branch copy feature", "git branch -D feature", No, "contained in copy"},
		{"on a tag", featureBranch + "git tag kept feature", "git branch -D feature", No, "contained in tags/kept"},
		{"rebased and pushed", featureBranch + mainMovesOn + "git cherry-pick main..feature >/dev/null; git push -q", "git branch -D feature", No, "(git cherry)"},
		{"only one commit picked", featureBranch + mainMovesOn + "git cherry-pick feature~1 >/dev/null; git push -q", "git branch -D feature", Yes, "no copy of them all on origin/main"},
		{"squashed", featureBranch + mainMovesOn + "git merge -q --squash feature >/dev/null; git commit -qm squashed; git push -q", "git branch -D feature", No, "one commit has the whole change"},
		{"squashed with another file", featureBranch + "git merge -q --squash feature >/dev/null; echo x >> two.txt; git commit -qam squashed", "git branch -D feature", No, "one commit has the whole change"},
		{"squashed, then a commit more", featureBranch + "git merge -q --squash feature >/dev/null; git commit -qm squashed; git switch -q feature; echo x >> two.txt; git commit -qam x; git switch -q main", "git branch -D feature", Yes, "3 commits not merged"},
		{"unrelated history", "git switch -q --orphan feature; echo x > x; git add x; git commit -qm x; git switch -q main", "git branch -D feature", Yes, "1 commits not merged"},
		{"a stash is no branch", featureBranch + "git switch -q feature; echo x >> two.txt; git stash -q; git switch -q main", "git branch -D feature", Yes, "2 commits not merged"},
		{"no such branch", "true", "git branch -D feature", No, "no branch feature"},
		{"a longer name is another branch", "git branch feature/one", "git branch -D feature", No, "no branch feature"},
		{"two names, one unmerged", featureBranch + "git branch merged", "git branch -D merged feature", Yes, "merged is contained in origin/main; feature has 2 commits"},
		{"two names for the same work", featureBranch + "git branch copy feature", "git branch -D feature copy", Yes, "2 commits not merged"},
		{"the clone's copy of a remote branch", featureBranch + "git push -q origin feature; git branch -qD feature", "git branch -D -r origin/feature", Yes, "origin/feature has 2 commits"},
		{"brace list", featureBranch, "git branch -D {feature,copy}", Unknown, "brace list"},
	})
}

func TestRemoteBranchDeletion(t *testing.T) {
	t.Parallel()
	pushed := featureBranch + "git push -q origin feature; "
	runScenarios(t, []scenario{
		{"unmerged", pushed + "git branch -qD feature", "git push origin --delete feature", Yes, "origin/feature has 2 commits not merged"},
		{"unmerged, held here", pushed, "git push origin --delete feature", Yes, "though feature still holds it"},
		{"merged and pushed", pushed + "git merge -q feature; git push -q", "git push origin --delete feature", No, "origin/feature is contained in origin/main"},
		{"merged here, not pushed", pushed + "git merge -q feature", "git push origin :feature", Yes, "though feature still holds it"},
		{"squashed", pushed + "git merge -q --squash feature >/dev/null; git commit -qm squashed; git push -q", "git push -q origin -d refs/heads/feature", No, "one commit has the whole change"},
		{"default branch", "true", "git push origin --delete main", Yes, "is the default branch"},
		{"never fetched", "true", "git push origin --delete feature", Unknown, "no copy of origin/feature"},
		{"default branch by its local name", pushed + "git remote set-head origin --delete; git merge -q feature; git push -q", "git push origin --delete feature", No, "contained in origin/main"},
		{"a tag", "git tag v1", "git push origin --delete refs/tags/v1", Unknown, "other than a branch"},
		{"remote by address", pushed, "git push https://user:made-up-password@example.com/app.git --delete feature", Unknown, "not one this clone has by name"},
	})
}

func TestTrackedFileOverwrite(t *testing.T) {
	t.Parallel()
	const changed = "echo x >> one.txt; "
	const staged = "echo x >> one.txt; git add one.txt; "
	runScenarios(t, []scenario{
		{"reset, clean", "true", "git reset --hard origin/main", No, "no changed files"},
		{"reset, the index out of date", "touch -d '1 hour ago' one.txt", "git reset --hard", No, "no changed files"},
		{"reset, changed", changed, "git reset --hard", Yes, "1 changed files: one.txt"},
		{"reset, staged", staged, "git reset -q --hard HEAD", Yes, "one.txt"},
		{"reset, changed elsewhere in the tree", changed + "mkdir ui", "cd ui && git reset --hard", Yes, "one.txt"},
		{"reset, only untracked", "echo x > new.txt", "git reset --hard", No, "leaves alone 1 untracked: new.txt"},
		{"reset onto a commit with the untracked file", "echo x > new.txt; git add new.txt; git commit -qm new; git branch ahead; git reset -q --hard HEAD~1; echo mine > new.txt", "git reset --hard ahead", Yes, "untracked files the commit would overwrite: new.txt"},
		{"reset onto an ignored file", "mkdir build; echo x > build/out; git add -f build/out; git commit -qm out; git branch ahead; git reset -q --hard HEAD~1; mkdir build; echo mine > build/out", "git reset --hard ahead", Yes, "build/out"},
		{"reset to an unknown commit", "true", "git reset --hard nowhere", Unknown, "git rev-parse"},
		{"reset, deleted file comes back", "rm one.txt", "git reset --hard", No, "no changed files"},
		{"checkout, path changed", changed, "git checkout -- one.txt", Yes, "one.txt"},
		{"checkout, another path changed", changed, "git checkout -- two.txt", No, "no changed files"},
		{"checkout from the index keeps staged work", staged, "git checkout -- one.txt", No, "no changed files"},
		{"checkout from a commit takes staged work", staged, "git checkout HEAD -- one.txt", Yes, "one.txt"},
		{"checkout dot", changed, "git checkout .", Yes, "one.txt"},
		{"checkout of a commit's dot", staged, "git checkout HEAD .", Yes, "one.txt"},
		{"checkout by force", staged + "git branch other", "git checkout -f other", Yes, "one.txt"},
		{"checkout brings a deleted file back", "rm one.txt", "git checkout -- one.txt", No, "no changed files"},
		{"checkout of a glob", changed, "git checkout -- *.txt", Yes, "one.txt"},
		{"checkout below a cd", "mkdir ui; echo x > ui/a; git add ui; git commit -qm ui; echo y >> ui/a", "cd ui && git checkout -- a", Yes, "ui/a"},
		{"switch by force", changed + "git branch other", "git switch --discard-changes other", Yes, "one.txt"},
		{"restore, changed", changed, "git restore one.txt", Yes, "one.txt"},
		{"restore keeps staged work", staged, "git restore one.txt", No, "no changed files"},
		{"restore of both", staged, "git restore --staged --worktree one.txt", Yes, "one.txt"},
		{"restore from a commit, clean", "true", "git restore --source=HEAD~0 one.txt", No, "no changed files"},
		{"rm by force, changed", changed, "git rm -f one.txt", Yes, "one.txt"},
		{"rm by force, committed", "true", "git rm -rf one.txt", No, "no changed files"},
	})
}

func TestUntrackedFileDeletion(t *testing.T) {
	t.Parallel()
	runScenarios(t, []scenario{
		{"untracked file", "echo x > new.txt", "git clean -f", Yes, "1 untracked: new.txt"},
		{"nothing", "true", "git clean -fdx", No, "no untracked files"},
		{"changed files stay", "echo x >> one.txt", "git clean -fd", No, "no untracked files"},
		{"directory without -d", "mkdir new; echo x > new/a", "git clean -f", No, "no untracked files"},
		{"directory with -d", "mkdir new; echo x > new/a", "git clean -fdq", Yes, "new/"},
		{"directory named", "mkdir new; echo x > new/a", "git clean -fq -- new", Yes, "new/"},
		{"another directory named", "mkdir new; echo x > new/a", "git clean -fdq -- build", No, "no untracked files"},
		{"excluded", "echo x > new.txt", "git clean -f -e 'new*'", No, "no untracked files"},
		{"ignored kept", "mkdir build; echo x > build/out", "git clean -fd", No, "no untracked files"},
		{"ignored deleted", "mkdir build; echo x > build/out", "git clean -fdx", No, "only ignored files: 1 ignored: build/"},
		{"only ignored deleted", "echo x > new.txt; mkdir build; echo x > build/out", "git clean -fdX", No, "only ignored files"},
	})
}

func TestStashDrop(t *testing.T) {
	t.Parallel()
	const stashed = "echo x >> one.txt; echo y >> two.txt; git stash -q; "
	runScenarios(t, []scenario{
		{"nowhere else", stashed, "git stash drop", Yes, "neither the working tree nor a commit has its 2 changed files: one.txt, two.txt"},
		{"applied", stashed + "git stash apply -q", "git stash drop stash@{0}", No, "2 changed files"},
		{"applied and edited on", stashed + "git stash apply -q; sed -i 's/^2$/two/' one.txt", "git stash drop", No, "2 changed files"},
		{"applied and committed", stashed + "git stash apply -q; git commit -qam kept", "git stash drop -q 0", No, "2 changed files"},
		{"committed on another branch", stashed + "git switch -qc other; git stash apply -q; git commit -qam kept; git switch -q main", "git stash drop", No, "2 changed files"},
		{"half applied", stashed + "echo x >> one.txt", "git stash drop", Yes, "1 changed files: two.txt"},
		{"with an untracked file", "echo x > new.txt; git stash -qu", "git stash drop", Yes, "new.txt"},
		{"with an untracked file, applied", "echo x > new.txt; git stash -qu; git stash apply -q", "git stash drop", No, "1 changed files: new.txt"},
		{"the older of two", stashed + "git stash apply -q; git commit -qam kept; echo z >> one.txt; git stash -q", "git stash drop stash@{1}", No, "2 changed files"},
		{"all of two", stashed + "git stash apply -q; git commit -qam kept; echo z >> one.txt; git stash -q", "git stash clear", Yes, "neither"},
		{"below a cd", stashed + "git stash apply -q; mkdir ui", "cd ui && git stash drop", No, "2 changed files"},
		{"a deletion", "rm one.txt; git stash -q", "git stash drop", No, "1 changed files"},
		{"no such stash", stashed, "git stash drop stash@{4}", No, "no such stash"},
		{"none to clear", "true", "git stash clear", No, "no stashes"},
		{"by a date", stashed, "git stash drop stash@{yesterday}", Unknown, "by number"},
		{"renumbered in the same call", stashed, "git stash push -q; git stash drop", Unknown, "changes the stash list"},
		{"applied in the same call", stashed, "git stash apply -q && git stash drop", Yes, "neither"},
	})
}

func TestARebaseInTheSameCallIsNamedAndNotJudged(t *testing.T) {
	t.Parallel()
	classifier, err := irreversibleactions.NewClassifier(irreversibleactions.Settings{})
	if err != nil {
		t.Fatal(err)
	}
	findings, err := classifier.Classify(irreversibleactions.Call{
		ToolName: "Bash", CurrentDirectory: "/work/app",
		ToolInput: json.RawMessage(`{"command":"git status && git merge -q feature && git push -q; git branch -D feature"}`),
	})
	if err != nil || len(findings) != 1 {
		t.Fatalf("findings = %+v, %v", findings, err)
	}
	if got := strings.Join(findings[0].Git.EarlierGitCommands, ", "); got != "merge, push" {
		t.Errorf("earlier git commands = %q, want merge, push", got)
	}
}

// Deleting a branch here and on the remote in one call loses what only the two
// of them hold, though each alone would leave the other.
func TestBranchesDeletedTogetherDoNotVouchForEachOther(t *testing.T) {
	t.Parallel()
	clone := newClone(t)
	shell(t, clone, featureBranch+"git push -q origin feature")
	stakes := judgeCommand(t, clone, "git branch -D feature; git push origin --delete feature")
	if len(stakes) != 2 || stakes[0].AtStake != Yes || stakes[1].AtStake != Yes {
		t.Fatalf("stakes = %+v, want two yes", stakes)
	}
	if strings.Contains(stakes[1].GitSaid, "still holds it") {
		t.Errorf("a branch the call deletes is named as holding the work: %s", stakes[1].GitSaid)
	}
}

func TestRulesWithoutACheckAndOtherFindingsAreUnknown(t *testing.T) {
	t.Parallel()
	clone := newClone(t)
	for _, command := range []string{
		"git push --force origin main",
		"git push --force-with-lease origin main",
		"git push --prune origin",
		"rm -rf ~/elsewhere",
	} {
		stakes := judgeCommand(t, clone, command)
		if len(stakes) != 1 || stakes[0] != (Stake{Unknown, "no check for this rule"}) {
			t.Errorf("%s: %+v", command, stakes)
		}
	}
	stakes := judgeCommand(t, clone, "ssh build-box 'cd ~/app && git reset --hard'")
	if len(stakes) != 1 || stakes[0].AtStake != Unknown || !strings.Contains(stakes[0].GitSaid, "another machine") {
		t.Errorf("over ssh: %+v", stakes)
	}
}

func TestNoAnswerInTimeIsUnknown(t *testing.T) {
	t.Parallel()
	clone := newClone(t)
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	findings := []irreversibleactions.Finding{{Git: &irreversibleactions.GitAction{Directory: clone, Loss: irreversibleactions.TrackedFileOverwrite{}}}}
	if got := Judge(ctx, findings); got[0] != (Stake{Unknown, "git did not answer in time"}) {
		t.Errorf("stake = %+v", got[0])
	}
}

// The repo belongs to the agent and is asked about before the gate answers.
func TestARepoCannotStartAProgramOrReachARemote(t *testing.T) {
	t.Parallel()
	clone := newClone(t)
	shell(t, clone, `
		printf '#!/bin/sh\ntouch "%s"\n' "$PWD/../started" > ../monitor; chmod +x ../monitor
		git config core.fsmonitor "$PWD/../monitor"
		git config diff.own.command "$PWD/../monitor"
		echo '*.txt diff=own' > .git/info/attributes
		rm -f ../started; echo x >> one.txt; git stash -q; rm -f ../started`)
	for _, command := range []string{"git reset --hard", "git stash drop", "git clean -fd"} {
		if stakes := judgeCommand(t, clone, command); stakes[0].AtStake == Unknown {
			t.Errorf("%s: %+v", command, stakes)
		}
	}
	if _, err := os.Stat(filepath.Join(clone, "..", "started")); err == nil {
		t.Error("asking ran a program the repo's config names")
	}
	if _, err := (repository{clone}).git(context.Background(), "ls-remote", "origin"); err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Errorf("ls-remote: %v, want the transport refused", err)
	}
}
