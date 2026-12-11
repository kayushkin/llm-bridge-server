// Package aftermath says what a finished session left behind in git: the
// branches it moved, whether each is merged into its repo's default branch,
// which worktree holds it and whether that worktree is dirty, and how the
// repo's main clone stands against its remote and its live deploy.
//
// Every sweep used to work this out by hand, with the same handful of curl
// and git loops per finished session (measured 2026-10-20: 3 to 9 tool calls
// a sweep). The orchestrator now does it once, with no model, and puts the
// answer in the sweep's message.
package aftermath

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/childprocessenv"
)

// Client reads work-graph-store and repo-store and runs git in the repos.
type Client struct {
	WorkGraphURL string
	RepoStoreURL string
	HTTP         *http.Client
	// Git runs git with args in directory and returns its trimmed output.
	Git func(ctx context.Context, directory string, args ...string) (string, error)
}

// New reads work-graph-store and repo-store at their URLs through
// httpClient.
func New(workGraphURL, repoStoreURL string, httpClient *http.Client) *Client {
	return &Client{
		WorkGraphURL: strings.TrimRight(workGraphURL, "/"),
		RepoStoreURL: strings.TrimRight(repoStoreURL, "/"),
		HTTP:         httpClient,
		Git:          runGit,
	}
}

func runGit(ctx context.Context, directory string, args ...string) (string, error) {
	command := exec.CommandContext(ctx, "git", append([]string{"-C", directory}, args...)...)
	command.Env = childprocessenv.EnvironmentWithoutServerSecrets()
	output, err := command.Output()
	if err != nil {
		var exitError *exec.ExitError
		if errors.As(err, &exitError) {
			return "", fmt.Errorf("git %s in %s: %w: %s", strings.Join(args, " "), directory, err, strings.TrimSpace(string(exitError.Stderr)))
		}
		return "", fmt.Errorf("git %s in %s: %w", strings.Join(args, " "), directory, err)
	}
	return strings.TrimSpace(string(output)), nil
}

// RefUpdate is one row of work-graph-store's GET /ref-updates.
type RefUpdate struct {
	RecordedAtUnixNano int64  `json:"recorded_at_unix_nano"`
	GitSubcommand      string `json:"git_subcommand"`
	RepoStoreID        int64  `json:"repo_store_id"`
	RepositoryPath     string `json:"repository_path"`
	WorktreePath       string `json:"worktree_path"`
	Ref                string `json:"ref"`
	NewSHA             string `json:"new_sha"`
}

// Deployment is the part of repo-store's deployment row read here.
type Deployment struct {
	CommitSHA     string `json:"commit_sha"`
	DefaultBranch string `json:"default_branch"`
	CreatedAt     int64  `json:"created_at"`
}

// Branch is one branch the session moved, as it stands now.
type Branch struct {
	Name string
	// Exists is false when the branch is gone from the repo now.
	Exists bool
	// Merged is whether the branch is in the default branch; unknown (and
	// MergedKnown false) when the repo's default branch is not known.
	Merged      bool
	MergedKnown bool
	Worktree    string // the worktree that has it checked out, "" for none
	// WorktreeDirtyFiles is how many paths `git status --porcelain` lists in
	// that worktree.
	WorktreeDirtyFiles int
	LastCommitAge      string // `git log -1 --format=%cr`
	Problem            string // what could not be read, if anything
}

// Repo is one repo the session touched.
type Repo struct {
	RepoStoreID   int64
	Path          string
	DefaultBranch string // from the latest deploy in repo-store; "" when never deployed
	DefaultSHA    string
	OriginSHA     string
	// MainCloneDirtyFiles is how many paths are dirty in the main clone.
	MainCloneDirtyFiles int
	// LiveSHA and LiveAt are the latest deploy; DefaultCommitsNotLive is how
	// many commits on the default branch are not in it.
	LiveSHA               string
	LiveAt                time.Time
	DefaultCommitsNotLive int
	Branches              []Branch
	Problems              []string
}

// Session is what one session left behind.
type Session struct {
	SessionID string
	Repos     []Repo
}

// ForSession reads what sessionID moved and how each repo it touched stands
// now. A failure to read the session's ref updates is an error; a failure
// in one repo is written on that repo, so one broken clone does not hide the
// rest.
func (c *Client) ForSession(ctx context.Context, sessionID string) (Session, error) {
	var answer struct {
		RefUpdates []RefUpdate `json:"ref_updates"`
	}
	if err := c.getJSON(ctx, c.WorkGraphURL+"/ref-updates?session_id="+url.QueryEscape(sessionID), &answer); err != nil {
		return Session{}, fmt.Errorf("work-graph-store ref updates of %s: %w", sessionID, err)
	}
	type repoKey struct {
		id   int64
		path string
	}
	var order []repoKey
	branchesByRepo := map[repoKey]map[string]bool{}
	for _, update := range answer.RefUpdates {
		key := repoKey{update.RepoStoreID, update.RepositoryPath}
		if _, seen := branchesByRepo[key]; !seen {
			branchesByRepo[key] = map[string]bool{}
			order = append(order, key)
		}
		if name, ok := strings.CutPrefix(update.Ref, "refs/heads/"); ok {
			branchesByRepo[key][name] = true
		}
	}
	result := Session{SessionID: sessionID}
	for _, key := range order {
		var names []string
		for name := range branchesByRepo[key] {
			names = append(names, name)
		}
		sort.Strings(names)
		result.Repos = append(result.Repos, c.repo(ctx, key.id, key.path, names))
	}
	return result, nil
}

func (c *Client) repo(ctx context.Context, repoStoreID int64, path string, branchNames []string) Repo {
	repo := Repo{RepoStoreID: repoStoreID, Path: path}
	problem := func(format string, args ...any) { repo.Problems = append(repo.Problems, fmt.Sprintf(format, args...)) }

	if repoStoreID == 0 {
		problem("work-graph-store has no repo-store id for it, so its deploys cannot be read")
	} else {
		var deployments []Deployment
		if err := c.getJSON(ctx, c.RepoStoreURL+"/deployments?repo_id="+strconv.FormatInt(repoStoreID, 10), &deployments); err != nil {
			problem("repo-store deployments: %v", err)
		} else if len(deployments) > 0 {
			latest := deployments[0]
			repo.DefaultBranch = latest.DefaultBranch
			repo.LiveSHA = latest.CommitSHA
			repo.LiveAt = time.Unix(latest.CreatedAt, 0)
		}
	}

	if dirty, err := c.Git(ctx, path, "status", "--porcelain"); err != nil {
		problem("%v", err)
	} else {
		repo.MainCloneDirtyFiles = countLines(dirty)
	}
	if repo.DefaultBranch != "" {
		c.readDefaultBranch(ctx, path, &repo, problem)
	}

	worktreeByBranch := map[string]string{}
	if list, err := c.Git(ctx, path, "worktree", "list", "--porcelain"); err != nil {
		problem("%v", err)
	} else {
		worktreeByBranch = parseWorktrees(list)
	}
	for _, name := range branchNames {
		if name == repo.DefaultBranch {
			continue
		}
		repo.Branches = append(repo.Branches, c.branch(ctx, path, repo.DefaultBranch, name, worktreeByBranch[name]))
	}
	return repo
}

// readDefaultBranch reads where the repo's default branch stands locally, at
// origin, and against the live deploy.
func (c *Client) readDefaultBranch(ctx context.Context, path string, repo *Repo, problem func(format string, args ...any)) {
	if sha, err := c.Git(ctx, path, "rev-parse", "--short=9", "refs/heads/"+repo.DefaultBranch); err != nil {
		problem("%v", err)
	} else {
		repo.DefaultSHA = sha
	}
	if sha, err := c.Git(ctx, path, "rev-parse", "--short=9", "refs/remotes/origin/"+repo.DefaultBranch); err != nil {
		problem("%v", err)
	} else {
		repo.OriginSHA = sha
	}
	if repo.LiveSHA == "" {
		return
	}
	count, err := c.Git(ctx, path, "rev-list", "--count", repo.LiveSHA+"..refs/heads/"+repo.DefaultBranch)
	if err != nil {
		problem("%v", err)
		return
	}
	if repo.DefaultCommitsNotLive, err = strconv.Atoi(count); err != nil {
		problem("git rev-list --count answered %q", count)
	}
}

func (c *Client) branch(ctx context.Context, path, defaultBranch, name, worktree string) Branch {
	branch := Branch{Name: name, Worktree: worktree}
	if _, err := c.Git(ctx, path, "rev-parse", "--verify", "--quiet", "refs/heads/"+name); err != nil {
		return branch // gone: deleted after its work landed, or never kept
	}
	branch.Exists = true
	var problems []string
	if defaultBranch != "" {
		branch.MergedKnown = true
		// merge-base --is-ancestor exits 1 for "not an ancestor"; that is an
		// answer, not a failure, so it is told apart from exit 128.
		_, err := c.Git(ctx, path, "merge-base", "--is-ancestor", "refs/heads/"+name, "refs/heads/"+defaultBranch)
		if exitError, ok := unwrapExit(err); ok && exitError.ExitCode() == 1 {
			branch.Merged = false
		} else if err != nil {
			branch.MergedKnown = false
			problems = append(problems, err.Error())
		} else {
			branch.Merged = true
		}
	}
	if age, err := c.Git(ctx, path, "log", "-1", "--format=%cr", "refs/heads/"+name); err != nil {
		problems = append(problems, err.Error())
	} else {
		branch.LastCommitAge = age
	}
	if worktree != "" && worktree != path {
		if dirty, err := c.Git(ctx, worktree, "status", "--porcelain"); err != nil {
			problems = append(problems, err.Error())
		} else {
			branch.WorktreeDirtyFiles = countLines(dirty)
		}
	}
	branch.Problem = strings.Join(problems, "; ")
	return branch
}

func unwrapExit(err error) (*exec.ExitError, bool) {
	for err != nil {
		var exitError *exec.ExitError
		if errors.As(err, &exitError) {
			return exitError, true
		}
		unwrapper, ok := err.(interface{ Unwrap() error })
		if !ok {
			return nil, false
		}
		err = unwrapper.Unwrap()
	}
	return nil, false
}

// parseWorktrees maps each checked-out branch to its worktree path.
func parseWorktrees(porcelain string) map[string]string {
	byBranch := map[string]string{}
	var current string
	for _, line := range strings.Split(porcelain, "\n") {
		if path, ok := strings.CutPrefix(line, "worktree "); ok {
			current = path
		} else if ref, ok := strings.CutPrefix(line, "branch refs/heads/"); ok {
			byBranch[ref] = current
		}
	}
	return byBranch
}

func countLines(text string) int {
	if strings.TrimSpace(text) == "" {
		return 0
	}
	return len(strings.Split(strings.TrimRight(text, "\n"), "\n"))
}

func (c *Client) getJSON(ctx context.Context, address string, out any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	response, err := c.HTTP.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: status %d: %s", address, response.StatusCode, strings.TrimSpace(string(body)))
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("GET %s: decode: %w", address, err)
	}
	return nil
}

// Text renders what the session left behind as markdown list items nested
// under the session's own item, a few per repo, with the things a sweep acts
// on spelled out: NOT MERGED, dirty, not live.
func (s Session) Text() string {
	if len(s.Repos) == 0 {
		return "  - moved no git refs\n"
	}
	var b strings.Builder
	for _, repo := range s.Repos {
		fmt.Fprintf(&b, "  - repo:%s (repo-store id %d) %s\n", repoName(repo.Path), repo.RepoStoreID, repo.Path)
		if repo.DefaultBranch == "" {
			b.WriteString("    - never deployed, so its default branch is not known here\n")
		} else {
			line := fmt.Sprintf("    - %s %s", repo.DefaultBranch, repo.DefaultSHA)
			switch repo.OriginSHA {
			case "":
			case repo.DefaultSHA:
				line += " = origin"
			default:
				line += " origin " + repo.OriginSHA + " (DIFFERS)"
			}
			if repo.LiveSHA != "" {
				line += fmt.Sprintf("; live %s deployed %s", short(repo.LiveSHA), repo.LiveAt.UTC().Format("01-02 15:04Z"))
				if repo.DefaultCommitsNotLive > 0 {
					line += fmt.Sprintf(", %d commit(s) on %s NOT LIVE", repo.DefaultCommitsNotLive, repo.DefaultBranch)
				}
			}
			b.WriteString(line + "\n")
		}
		if repo.MainCloneDirtyFiles > 0 {
			fmt.Fprintf(&b, "    - main clone DIRTY: %d path(s)\n", repo.MainCloneDirtyFiles)
		}
		for _, branch := range repo.Branches {
			b.WriteString("    - branch " + branch.Name + ": " + branch.text() + "\n")
		}
		for _, problem := range repo.Problems {
			b.WriteString("    - could not read: " + problem + "\n")
		}
	}
	return b.String()
}

func (branch Branch) text() string {
	if !branch.Exists {
		return "gone"
	}
	var parts []string
	switch {
	case !branch.MergedKnown:
		parts = append(parts, "merge state unknown")
	case branch.Merged:
		parts = append(parts, "merged")
	default:
		parts = append(parts, "NOT MERGED")
	}
	if branch.LastCommitAge != "" {
		parts = append(parts, "last commit "+branch.LastCommitAge)
	}
	if branch.Worktree != "" {
		worktree := "worktree " + branch.Worktree
		if branch.WorktreeDirtyFiles > 0 {
			worktree += fmt.Sprintf(" DIRTY (%d path(s))", branch.WorktreeDirtyFiles)
		}
		parts = append(parts, worktree)
	}
	if branch.Problem != "" {
		parts = append(parts, "could not read: "+branch.Problem)
	}
	return strings.Join(parts, ", ")
}

func repoName(path string) string {
	return path[strings.LastIndex(path, "/")+1:]
}

func short(sha string) string {
	if len(sha) > 9 {
		return sha[:9]
	}
	return sha
}

// The kinds of thing a session can leave unlanded.
const (
	FindingBranchNotMerged        = "branch_not_merged"
	FindingWorktreeDirty          = "worktree_dirty"
	FindingMainCloneDirty         = "main_clone_dirty"
	FindingDefaultBranchNotLive   = "default_branch_not_live"
	FindingDefaultBranchOffOrigin = "default_branch_differs_from_origin"
	FindingCouldNotRead           = "could_not_read"
)

// Finding is one thing a finished session left unlanded in a repo
// repo-store knows. Key names the problem itself — its kind, the repo and the
// branch or worktree — so the same problem found by two sweeps, or left by two
// sessions, is one problem. Text says it in words and holds nothing that
// changes with the clock, so it changes only when the problem does.
type Finding struct {
	Key         string
	Kind        string
	RepoPath    string
	RepoStoreID int64
	Branch      string
	Worktree    string
	Text        string
}

// Findings lists what the session left unlanded in the repos repo-store
// knows, and how many repos it skipped because repo-store does not know them
// (a throwaway repo in /tmp, say, which nobody lands or deploys).
func (s Session) Findings() (findings []Finding, skippedUnregisteredRepos int) {
	for _, repo := range s.Repos {
		if repo.RepoStoreID == 0 {
			skippedUnregisteredRepos++
			continue
		}
		findings = append(findings, repo.findings()...)
	}
	return findings, skippedUnregisteredRepos
}

// findings lists what one repo-store repo was left with.
func (repo Repo) findings() []Finding {
	var findings []Finding
	name := "repo:" + repoName(repo.Path)
	add := func(kind, branch, worktree, text string) {
		key := kind + "|" + repo.Path
		switch {
		case worktree != "":
			key += "|" + worktree
		case branch != "":
			key += "|" + branch
		}
		findings = append(findings, Finding{Key: key, Kind: kind, RepoPath: repo.Path, RepoStoreID: repo.RepoStoreID, Branch: branch, Worktree: worktree, Text: name + " " + text})
	}
	for _, problem := range repo.Problems {
		add(FindingCouldNotRead, "", "", "could not be read: "+problem)
	}
	if repo.MainCloneDirtyFiles > 0 {
		add(FindingMainCloneDirty, "", "", fmt.Sprintf("main clone %s DIRTY: %d path(s)", repo.Path, repo.MainCloneDirtyFiles))
	}
	if repo.DefaultBranch != "" && repo.OriginSHA != "" && repo.DefaultSHA != "" && repo.OriginSHA != repo.DefaultSHA {
		add(FindingDefaultBranchOffOrigin, repo.DefaultBranch, "", fmt.Sprintf("%s %s differs from origin %s (unpushed, or behind)", repo.DefaultBranch, repo.DefaultSHA, repo.OriginSHA))
	}
	if repo.DefaultCommitsNotLive > 0 {
		add(FindingDefaultBranchNotLive, repo.DefaultBranch, "", fmt.Sprintf("%d commit(s) on %s NOT LIVE (live %s, deployed %s); repo-store id %d", repo.DefaultCommitsNotLive, repo.DefaultBranch, short(repo.LiveSHA), repo.LiveAt.UTC().Format("01-02 15:04Z"), repo.RepoStoreID))
	}
	for _, branch := range repo.Branches {
		if branch.Exists {
			repo.addBranchFindings(branch, add)
		}
	}
	return findings
}

// addBranchFindings adds what one branch the session moved was left with.
func (repo Repo) addBranchFindings(branch Branch, add func(kind, branch, worktree, text string)) {
	if branch.MergedKnown && !branch.Merged {
		text := "branch " + branch.Name + " NOT MERGED into " + repo.DefaultBranch
		if branch.Worktree != "" {
			text += ", in worktree " + branch.Worktree
		}
		add(FindingBranchNotMerged, branch.Name, "", text)
	}
	if branch.Worktree != "" && branch.Worktree != repo.Path && branch.WorktreeDirtyFiles > 0 {
		add(FindingWorktreeDirty, branch.Name, branch.Worktree, fmt.Sprintf("worktree %s (branch %s) DIRTY: %d path(s)", branch.Worktree, branch.Name, branch.WorktreeDirtyFiles))
	}
	if branch.Problem != "" {
		add(FindingCouldNotRead, branch.Name, "", "branch "+branch.Name+" could not be read: "+branch.Problem)
	}
}
