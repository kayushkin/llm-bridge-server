# work-graph-store routes

> In llm-bridge-server these routes are under `/git-activity/`, for the operator only; `GET /settings` is the bridge's.

Rooted at `/`, JSON unless a route says otherwise. A repo is named by
repo-store's numeric id. Times ending `_unix_nano` are nanoseconds; `committed_at`
is git's unix seconds. An unknown query parameter on `/ref-updates` is 400.

| Method | Path | What it does |
|---|---|---|
| `GET` | `/health` | `{"status":"ok"}` |
| `GET` | `/settings` | The service's settings, read-only |
| `GET` | `/ref-updates` | `{"ref_updates":[…]}`, newest first. Query: `repo_store_id`, `session_id`, `ref` (full name, `refs/heads/main`), `since_unix_nano`, `limit` (default 200, max 5000) |
| `GET` | `/repos/{repo_store_id}/graph` | The repo's newest `max_commits` (default 300, max 5000) commits across local and remote-tracking branches, in git's topological order, each with `made_by` (the session that made it, or null) and `on_origin_branch` (a branch of the `origin` remote contains it, so it was pushed where `github_url` points), and every branch with its head, `merged_into_default`, `worktree_path` and the `sessions` that moved or checked it out. 404 when repo-store has no such repo |
| `GET` | `/repos/{repo_store_id}/branch-overlaps` | Every local branch the default branch lacks, newest first and at most `git_activity.branch_overlaps.maximum_branches` (default 40; the rest are named in `branches_not_considered`): its merge base, commits ahead and behind, worktree, sessions, changed files, and whether merging it into the default branch now would conflict, and in which files. `overlaps` lists every pair of those branches that changes a file in common, with the shared files and whether merging the two would conflict. File lists hold at most `git_activity.branch_overlaps.maximum_files_listed` (default 200) paths; the counts beside them are whole. Merges run with `git merge-tree --write-tree` against a scratch object directory, so the repository gains nothing. `?format=text` is the same for an agent to read. 404 when repo-store has no such repo, 409 when the repo has no default branch, 500 when repo-store's database fails, 400 for any other parameter |
| `GET` | `/session-repos` | `{"session_repos":[{session_id, repo_store_id, ref_updates, last_at_unix_nano}]}`: for every session, how many refs it moved in each repo repo-store knows since `since_unix_nano` (required). Git commands no session ran are left out |
| `GET` | `/activity` | For each repo a session touched in the last `hours` (default 72): the local branches sessions moved or checked out, where each stands, and the touched branches since deleted. A repo whose branches cannot be read (repo-store no longer has it, its folder is gone, or git fails in it) gets `error` naming why in its own entry, and the rest are answered; 500 only when the ref updates or repo-store's database cannot be read. `?format=text` is the same for an agent to read |
| `GET` | `/commits/{mention}` | `{"repo":…,"commit":…}` for a commit mention as a chat message writes it: `<repo>@<sha>` with repo-store's name (`dash@8487d32`), or `<owner>/<repo>@<sha>` with the GitHub owner and name (`kayushkin/dash@8487d32`, as kanban card links write commits). The sha is 7 to 40 hex characters; the answer has it in full, with `made_by` as in the graph, and the repo as repo-store has it, `github_url` included. It also carries `default_branch`; `on_origin_default_branch` (origin's copy of the default branch contains the commit, as of the clone's last fetch); `change`, what the commit changed against its first parent or, for a root commit, the empty tree (`compared_with`, `insertions`, `deletions`, `binary_file_count`, and `changed_files` holding at most 200 paths beside the whole `changed_file_count` and `changed_files_truncated`; renames count as a deletion and an addition); and `live_deploy`, the commit beside the repo's newest deploy in repo-store's ledger (`deployment_id`, `commit_sha`, `deployed_at`, `contains_commit`: the deployed commit has this one in its history, and `commits_behind`: `git rev-list --count <deployed>..<commit>`), or null when the ledger has no deploy of the repo. When the clone cannot compare the two, such as a deployed sha it has not fetched, `contains_commit` and `commits_behind` are null and `error` says why. 404 for an unknown repo or commit, 409 when a short sha or a GitHub page fits more than one, 400 for anything not a mention. The chat's reference resolver calls it through kanban-store's entity-type registry |

## A ref update

`session_id` is `LLM_BRIDGE_SESSION_ID` in the git command's environment, or
`""`. `hook` is `reference-transaction` (a ref moved) or `post-checkout` (a
worktree switched to `ref`; `HEAD` when detached). `git_subcommand` is the git
command without its arguments. `repository_path` is the main clone, whichever
worktree the command ran in; `worktree_path` is where it ran. `repo_store_id`
is 0 when repo-store has no repo at `repository_path`. Only `HEAD`,
`refs/heads/*` and `refs/remotes/*` are recorded, and only moves (old ≠ new).
