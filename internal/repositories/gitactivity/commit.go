package gitactivity

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// A commit mention is how a chat message names one commit so the chat can
// draw it as a reference chip: `<repo>@<sha>`, where the repo is repo-store's
// name for it (`dash@8487d32`) or its GitHub owner/name
// (`kayushkin/dash@8487d32`, the form kanban card links use). The sha may be
// abbreviated to 7 characters; the answer carries it in full.
var commitMention = regexp.MustCompile(`^(?:([\w.-]+)/)?([\w.-]+)@([0-9a-fA-F]{7,40})$`)

// ErrAmbiguous is a mention that names more than one repo or commit.
var ErrAmbiguous = errors.New("ambiguous")

// CommitAnswer is GET /commits/{mention...}: the commit, the repo it is in as
// repo-store has it, what the commit changed, whether origin's default branch
// has it, and how it stands against the repo's newest deploy.
type CommitAnswer struct {
	Repo   Repo   `json:"repo"`
	Commit Commit `json:"commit"`
	// DefaultBranch is the repo's default branch as DefaultBranchOf resolves
	// it, or "" when the clone has none.
	DefaultBranch string `json:"default_branch"`
	// OnOriginDefaultBranch says origin's copy of the default branch
	// (refs/remotes/origin/<default_branch>, as of the clone's last fetch)
	// contains the commit. Commit.OnOriginBranch says only that some origin
	// branch does.
	OnOriginDefaultBranch bool         `json:"on_origin_default_branch"`
	Change                CommitChange `json:"change"`
	// LiveDeploy is the commit beside the newest deploy in repo-store's
	// ledger, or null when the ledger has no deploy of the repo.
	LiveDeploy *CommitAgainstLiveDeploy `json:"live_deploy"`
}

// maximumCommitFilesListed is the most paths one commit answer lists in
// CommitChange.ChangedFiles; ChangedFileCount counts them all. It matches the
// default length of a branch-overlaps file list.
const maximumCommitFilesListed = 200

// CommitChange is what a commit changed against its first parent, or against
// the empty tree for a root commit, as `git diff-tree --numstat` counts it.
// Renames are not detected, so a renamed file is its old path deleted and its
// new path added.
type CommitChange struct {
	// ComparedWith is the first parent's sha, or "" for a root commit.
	ComparedWith string `json:"compared_with"`
	Insertions   int    `json:"insertions"`
	Deletions    int    `json:"deletions"`
	// BinaryFileCount counts the changed files git gives no line counts for.
	BinaryFileCount int `json:"binary_file_count"`
	// ChangedFiles are the changed paths in git's order. At most 200 are
	// listed; ChangedFileCount counts them all.
	ChangedFiles          []string `json:"changed_files"`
	ChangedFileCount      int      `json:"changed_file_count"`
	ChangedFilesTruncated bool     `json:"changed_files_truncated"`
}

// CommitAgainstLiveDeploy is a commit beside its repo's newest deploy in
// repo-store's ledger, compared by history rather than by time.
type CommitAgainstLiveDeploy struct {
	// DeploymentID is the ledger row.
	DeploymentID int64  `json:"deployment_id"`
	CommitSHA    string `json:"commit_sha"`
	// DeployedAt is the ledger row's created_at, in unix seconds.
	DeployedAt int64 `json:"deployed_at"`
	// ContainsCommit says the deployed commit has this commit in its history,
	// so the commit is live. Null when Error says why it was not measured.
	ContainsCommit *bool `json:"contains_commit"`
	// CommitsBehind counts the commits in this commit's history that the
	// deployed commit lacks (`git rev-list --count <deployed>..<commit>`):
	// 0 when the commit is live. Null when Error says why it was not measured.
	CommitsBehind *int `json:"commits_behind"`
	// Error says why the deployed commit could not be compared with this one,
	// such as a ledger sha the clone does not have; empty when it was.
	Error string `json:"error,omitempty"`
}

// DeployLedger is the part of repo-store's deploy ledger a commit answer
// reads.
type DeployLedger interface {
	// NewestDeployOfRepo returns the repo's newest deploy, and found false
	// when the ledger has none for it.
	NewestDeployOfRepo(ctx context.Context, repoID int64) (deploy LedgerDeploy, found bool, err error)
}

// LedgerDeploy is one deploy as repo-store's ledger records it.
type LedgerDeploy struct {
	ID        int64
	CommitSHA string
	// CreatedAt is unix seconds.
	CreatedAt int64
}

// ResolveCommitMention finds the repo and the commit a mention names, and
// reads what the commit changed and how it stands against origin's default
// branch and the repo's newest deploy. A mention of a repo or commit nobody
// has wraps ErrNotFound; a short sha that fits two commits, or a GitHub
// owner/name that two repo-store repos share, wraps ErrAmbiguous; anything
// that is not a mention wraps errBadRequest.
func ResolveCommitMention(ctx context.Context, store *Store, repoStore RepoDirectory, ledger DeployLedger, mention string) (CommitAnswer, error) {
	match := commitMention.FindStringSubmatch(mention)
	if match == nil {
		return CommitAnswer{}, fmt.Errorf("%w: a commit mention is <repo>@<sha> or <owner>/<repo>@<sha>", errBadRequest)
	}
	owner, name, sha := match[1], match[2], strings.ToLower(match[3])

	var repo Repo
	var err error
	if owner == "" {
		repo, err = repoStore.RepoByName(ctx, name)
	} else {
		repo, err = RepoByGitHubURL(ctx, repoStore, "https://github.com/"+owner+"/"+name)
	}
	if err != nil {
		return CommitAnswer{}, err
	}
	if repo.Path == "" {
		return CommitAnswer{}, fmt.Errorf("repo-store has no path for repo %d, so there is no clone to read the commit from", repo.ID)
	}

	commit, err := readCommit(ctx, repo.Path, sha)
	if err != nil {
		return CommitAnswer{}, err
	}
	firstParent := ""
	if len(commit.Parents) > 0 {
		firstParent = commit.Parents[0]
	}
	authorships, err := store.CommitAuthorships(repo.ID, map[string]string{commit.SHA: firstParent})
	if err != nil {
		return CommitAnswer{}, err
	}
	if authorship, found := authorships[commit.SHA]; found {
		commit.MadeBy = &authorship
	}
	answer := CommitAnswer{Repo: repo, Commit: commit, DefaultBranch: DefaultBranchOf(ctx, repo.Path)}
	if answer.Change, err = readCommitChange(ctx, repo.Path, commit.SHA, firstParent); err != nil {
		return CommitAnswer{}, err
	}
	if answer.DefaultBranch != "" {
		if answer.OnOriginDefaultBranch, err = originDefaultBranchContains(ctx, repo.Path, answer.DefaultBranch, commit.SHA); err != nil {
			return CommitAnswer{}, err
		}
	}
	deploy, found, err := ledger.NewestDeployOfRepo(ctx, repo.ID)
	if err != nil {
		return CommitAnswer{}, err
	}
	if found {
		answer.LiveDeploy = compareWithDeploy(ctx, repo.Path, commit.SHA, deploy)
	}
	return answer, nil
}

// readCommitChange counts what sha changed against firstParent, or against the
// empty tree when firstParent is "" (a root commit). Both are full shas from
// git, so neither can be read as an option.
func readCommitChange(ctx context.Context, repositoryPath, sha, firstParent string) (CommitChange, error) {
	arguments := []string{"diff-tree", "-r", "--numstat", "-z", "--no-renames"}
	if firstParent == "" {
		arguments = append(arguments, "--root", "--no-commit-id", sha)
	} else {
		arguments = append(arguments, firstParent, sha)
	}
	output, err := git(ctx, repositoryPath, arguments...)
	if err != nil {
		return CommitChange{}, err
	}
	change := CommitChange{ComparedWith: firstParent, ChangedFiles: []string{}}
	for _, record := range strings.Split(output, "\x00") {
		if record == "" {
			continue
		}
		fields := strings.SplitN(record, "\t", 3)
		if len(fields) != 3 {
			return CommitChange{}, fmt.Errorf("git diff-tree --numstat for %s printed %q, not insertions, deletions and a path", sha, record)
		}
		change.ChangedFileCount++
		if len(change.ChangedFiles) < maximumCommitFilesListed {
			change.ChangedFiles = append(change.ChangedFiles, fields[2])
		} else {
			change.ChangedFilesTruncated = true
		}
		if fields[0] == "-" && fields[1] == "-" {
			change.BinaryFileCount++
			continue
		}
		insertions, insertionsError := strconv.Atoi(fields[0])
		deletions, deletionsError := strconv.Atoi(fields[1])
		if insertionsError != nil || deletionsError != nil {
			return CommitChange{}, fmt.Errorf("git diff-tree --numstat for %s printed %q, whose counts are not numbers", sha, record)
		}
		change.Insertions += insertions
		change.Deletions += deletions
	}
	return change, nil
}

// originDefaultBranchContains says whether origin's copy of defaultBranch has
// sha in its history. A clone with no such remote-tracking branch has nothing
// on origin's default branch, so the answer is no.
func originDefaultBranchContains(ctx context.Context, repositoryPath, defaultBranch, sha string) (bool, error) {
	ref := "refs/remotes/origin/" + defaultBranch
	if _, _, exitCode, err := gitExit(ctx, repositoryPath, nil, "show-ref", "--verify", "--quiet", ref); err != nil {
		return false, err
	} else if exitCode != 0 {
		return false, nil
	}
	contains, failure := isAncestor(ctx, repositoryPath, sha, ref)
	if failure != "" {
		return false, errors.New(failure)
	}
	return contains, nil
}

// isAncestor says whether descendant has ancestor in its history. failure is
// git's complaint when it could not answer, such as an object the clone lacks.
func isAncestor(ctx context.Context, repositoryPath, ancestor, descendant string) (contains bool, failure string) {
	arguments := []string{"merge-base", "--is-ancestor", ancestor, descendant}
	_, standardError, exitCode, err := gitExit(ctx, repositoryPath, nil, arguments...)
	switch {
	case err != nil:
		return false, err.Error()
	case exitCode == 0:
		return true, ""
	case exitCode == 1:
		return false, ""
	default:
		return false, gitFailure(arguments, exitCode, standardError).Error()
	}
}

// compareWithDeploy measures sha against the deployed commit. The ledger
// checks that a deploy's sha is 40 hex characters, so git cannot read it as
// an option. A deployed commit the clone cannot compare, such as one it has
// not fetched, is said in Error and leaves the measures null.
func compareWithDeploy(ctx context.Context, repositoryPath, sha string, deploy LedgerDeploy) *CommitAgainstLiveDeploy {
	against := &CommitAgainstLiveDeploy{DeploymentID: deploy.ID, CommitSHA: deploy.CommitSHA, DeployedAt: deploy.CreatedAt}
	contains, failure := isAncestor(ctx, repositoryPath, sha, deploy.CommitSHA)
	if failure != "" {
		against.Error = fmt.Sprintf("the clone cannot compare this commit with deployed commit %s: %s", deploy.CommitSHA, failure)
		return against
	}
	output, err := git(ctx, repositoryPath, "rev-list", "--count", deploy.CommitSHA+".."+sha)
	if err != nil {
		against.Error = fmt.Sprintf("the clone cannot count the commits deployed commit %s lacks: %v", deploy.CommitSHA, err)
		return against
	}
	behind, err := strconv.Atoi(strings.TrimSpace(output))
	if err != nil {
		against.Error = fmt.Sprintf("git rev-list --count %s..%s printed %q, not a count", deploy.CommitSHA, sha, output)
		return against
	}
	against.ContainsCommit = &contains
	against.CommitsBehind = &behind
	return against
}

// readCommit reads one commit from a clone. sha is hex, checked by the caller,
// so it cannot be read by git as an option.
func readCommit(ctx context.Context, repositoryPath, sha string) (Commit, error) {
	output, err := git(ctx, repositoryPath, "rev-parse", "--verify", "--end-of-options", sha+"^{commit}")
	if err != nil {
		if strings.Contains(err.Error(), "ambiguous") {
			return Commit{}, fmt.Errorf("%w: %s fits more than one object in %s", ErrAmbiguous, sha, repositoryPath)
		}
		return Commit{}, fmt.Errorf("%w: no commit %s in %s", ErrNotFound, sha, repositoryPath)
	}
	fullSHA := strings.TrimSpace(output)
	output, err = git(ctx, repositoryPath, "show", "-s", "--format=%H%x1f%P%x1f%ct%x1f%an%x1f%s", fullSHA)
	if err != nil {
		return Commit{}, err
	}
	fields := strings.Split(strings.TrimRight(output, "\n"), "\x1f")
	if len(fields) != 5 {
		return Commit{}, fmt.Errorf("git show %s printed %d fields, want 5", fullSHA, len(fields))
	}
	committedAt, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil {
		return Commit{}, fmt.Errorf("git show %s: commit time %q: %w", fullSHA, fields[2], err)
	}
	parents := strings.Fields(fields[1])
	if parents == nil {
		parents = []string{}
	}
	output, err = git(ctx, repositoryPath, "for-each-ref", "--count=1", "--format=%(refname)", "--contains", fullSHA, "refs/remotes/origin/")
	if err != nil {
		return Commit{}, err
	}
	return Commit{SHA: fields[0], Parents: parents, CommittedAt: committedAt, AuthorName: fields[3], Subject: fields[4],
		OnOriginBranch: strings.TrimSpace(output) != ""}, nil
}

// RepoByGitHubURL returns the one repo whose github_url is githubURL, compared
// without regard to case as GitHub compares owner and repo names.
func RepoByGitHubURL(ctx context.Context, directory RepoDirectory, githubURL string) (Repo, error) {
	repos, err := directory.Repos(ctx)
	if err != nil {
		return Repo{}, err
	}
	var found []Repo
	for _, repo := range repos {
		if repo.GitHubURL != "" && strings.EqualFold(repo.GitHubURL, githubURL) {
			found = append(found, repo)
		}
	}
	switch len(found) {
	case 0:
		return Repo{}, fmt.Errorf("%w: repo-store has no repo at %s", ErrNotFound, githubURL)
	case 1:
		return found[0], nil
	default:
		ids := make([]string, len(found))
		for index, repo := range found {
			ids[index] = strconv.FormatInt(repo.ID, 10)
		}
		return Repo{}, fmt.Errorf("%w: repo-store repos %s all have %s", ErrAmbiguous, strings.Join(ids, ", "), githubURL)
	}
}
