package config

import (
	"github.com/kayushkin/llm-bridge-server/internal/filestorage/files"
	"github.com/kayushkin/llm-bridge-server/internal/productiondefaults"
	"github.com/kayushkin/llm-bridge/msg"
	"github.com/kayushkin/llm-bridge/servicesettings"
)

// Keys of the settings of the repositories, file_storage and references
// modules: repo-store, work-graph-store, file-store and reference-store.
const (
	SettingReposPullRequestSyncEnabled                 = "repos.pull_request_sync.enabled"
	SettingReposPullRequestSyncInterval                = "repos.pull_request_sync.interval"
	SettingReposGitHubCommandLine                      = "repos.github_command_line_program"
	SettingGitActivityIngestEnabled                    = "git_activity.ingest.enabled"
	SettingGitActivitySpoolPath                        = "git_activity.spool_path"
	SettingGitActivityBranchOverlapsMaximumBranches    = "git_activity.branch_overlaps.maximum_branches"
	SettingGitActivityBranchOverlapsMaximumFilesListed = "git_activity.branch_overlaps.maximum_files_listed"
	SettingFilesDataDirectory                          = "files.data_directory"
	SettingFilesMaximumFileBytes                       = "files.maximum_file_bytes"
	SettingFilesInlineContentTypes                     = "files.inline_content_types"
	SettingReferencesServiceURLs                       = "references.service_urls"
	SettingReferencesSiteURLs                          = "references.site_urls"
	SettingReferencesAuthStoreProviders                = "references.auth_store_providers"
	SettingReferencesRecordCacheSeconds                = "references.record_cache_seconds"
	SettingReferencesMissCacheSeconds                  = "references.miss_cache_seconds"
	SettingReferencesAccessCacheSeconds                = "references.access_cache_seconds"
	SettingReferencesLookupTimeout                     = "references.lookup_timeout_seconds"
	SettingReferencesLookupConcurrency                 = "references.lookup_concurrency_per_ask"
)

// repositoriesAndReferencesSettingDefinitions declares the settings above.
func repositoriesAndReferencesSettingDefinitions() []servicesettings.Definition {
	const (
		wiring   = msg.ServiceSettingKindWiring
		path     = msg.ServiceSettingKindPath
		behavior = msg.ServiceSettingKindBehavior
		text     = msg.ServiceSettingValueTypeString
		pairs    = msg.ServiceSettingValueTypeStringMap
		integer  = msg.ServiceSettingValueTypeInteger
		boolean  = msg.ServiceSettingValueTypeBoolean
	)
	return []servicesettings.Definition{
		{Key: SettingReposPullRequestSyncEnabled, EnvironmentVariable: "LLMBRIDGE_REPOS_PULL_REQUEST_SYNC_ENABLED", Kind: behavior, ValueType: boolean, Default: "false",
			Description: "Read every repo's GitHub pull requests into repo-store in this server, every repos.pull_request_sync.interval. Off by default, while the standalone repo-store still runs the sync; POST /repos/repos/{id}/pull-requests/sync syncs one repo either way. Read at start."},
		{Key: SettingReposPullRequestSyncInterval, EnvironmentVariable: "LLMBRIDGE_REPOS_PULL_REQUEST_SYNC_INTERVAL", Kind: behavior, ValueType: msg.ServiceSettingValueTypeDuration, Default: "10m",
			Description: "How long the pull-request sync waits between passes when it is on. Shorter makes GET /repos/pull-requests fresher and spends more of the GitHub account's hourly allowance: each pass makes at least one request per repo with a github_url. Read at start."},
		{Key: SettingReposGitHubCommandLine, EnvironmentVariable: "LLMBRIDGE_REPOS_GITHUB_CLI", Kind: path, ValueType: text, Default: "gh",
			Description: "The gh program repo-store runs (`gh api …`) to read pull requests, as whatever account gh is logged in to under this server's HOME. A full path, or a name on PATH; the server will not start if it cannot find it. Changing it may change which GitHub account the pull requests are read as."},
		{Key: SettingGitActivityIngestEnabled, EnvironmentVariable: "LLMBRIDGE_GIT_ACTIVITY_INGEST_ENABLED", Kind: behavior, ValueType: boolean, Editable: true, Default: "true",
			Description: "Move the git hook's spool into work-graph-store, every two seconds. The ingest renames the spool aside and deletes it once stored, so only one reader may run. Off, the spool grows until it is on again, and nothing is lost. Read each time the work would run, so a change applies at once."},
		{Key: SettingGitActivitySpoolPath, EnvironmentVariable: "LLMBRIDGE_GIT_ACTIVITY_SPOOL_PATH", Kind: path, ValueType: text, Default: productiondefaults.WorkGraphHookSpoolPath(),
			Description: "The file the git hook (work-graph-hook) appends ref updates to, which the ingest reads. The hook always writes to the default, so changing this makes the ingest read a file nobody writes."},
		{Key: SettingGitActivityBranchOverlapsMaximumBranches, EnvironmentVariable: "LLMBRIDGE_GIT_ACTIVITY_BRANCH_OVERLAPS_MAXIMUM_BRANCHES", Kind: behavior, ValueType: integer, Default: "40",
			Description: "The most unmerged branches GET /git-activity/repos/{id}/branch-overlaps measures in one repo, the newest first. Every pair of them may be merged to look for conflicts, so the work grows with the square of this. An answer that left branches out says so and names them. At least 1; read at start."},
		{Key: SettingGitActivityBranchOverlapsMaximumFilesListed, EnvironmentVariable: "LLMBRIDGE_GIT_ACTIVITY_BRANCH_OVERLAPS_MAXIMUM_FILES_LISTED", Kind: behavior, ValueType: integer, Default: "200",
			Description: "The most paths one file list in a branch-overlaps answer holds: a branch's changed files, or the files a pair shares. The counts beside each list are always whole, and conflicts are found from every file, listed or not. At least 1; read at start."},
		{Key: SettingFilesDataDirectory, EnvironmentVariable: "LLMBRIDGE_FILES_DATA_DIRECTORY", Kind: path, ValueType: text, Default: productiondefaults.FileStoreDataDirectory(),
			Description: "The directory the file-store module keeps every file's bytes in (blobs/<aa>/<bb>/<sha256>); the records are in Postgres. Moving it leaves the bytes behind: move blobs/ along, or every file reads as damaged. Only this server may write it."},
		{Key: SettingFilesMaximumFileBytes, EnvironmentVariable: "LLMBRIDGE_FILES_MAXIMUM_FILE_BYTES", Kind: behavior, ValueType: integer, Editable: true, Default: files.DefaultMaximumFileBytes,
			Description: "The largest file file-store takes, in bytes; a larger upload is refused with 413 and nothing is kept. Lowering it does not touch files already stored."},
		{Key: SettingFilesInlineContentTypes, EnvironmentVariable: "LLMBRIDGE_FILES_INLINE_CONTENT_TYPES", Kind: behavior, ValueType: msg.ServiceSettingValueTypeStringList, Editable: true, Default: files.DefaultInlineContentTypes,
			Description: "The declared content types file-store serves for display when a download asks ?inline=true; every other file is served as an attachment. A type a browser runs as a page or a script (text/html, image/svg+xml, XML, JavaScript) is refused."},
		{Key: SettingReferencesServiceURLs, EnvironmentVariable: "LLMBRIDGE_REFERENCES_SERVICE_URLS", Kind: wiring, ValueType: pairs,
			Description: "service:url pairs for the owning services reference-store asks over HTTP: every service a reference type names that does not run in this server. A lookup or search in a service that is in neither this list nor this server answers an error naming it. Naming a service that runs in this server stops the start."},
		{Key: SettingReferencesSiteURLs, EnvironmentVariable: "LLMBRIDGE_REFERENCES_SITE_URLS", Kind: wiring, ValueType: pairs,
			Description: "site:url pairs for record pages served somewhere other than the page that draws the chip, e.g. music:https://example.com. A type whose page names a site missing here has no page link."},
		{Key: SettingReferencesAuthStoreProviders, EnvironmentVariable: "LLMBRIDGE_REFERENCES_AUTH_STORE_PROVIDERS", Kind: wiring, ValueType: pairs,
			Description: "service:provider pairs: the auth-store provider whose api_key reference-store sends as a bearer token to that service, e.g. multichat:multichat. auth-store is auth_store.url, asked with auth_store.token."},
		{Key: SettingReferencesRecordCacheSeconds, EnvironmentVariable: "LLMBRIDGE_REFERENCES_RECORD_CACHE_SECONDS", Kind: behavior, ValueType: integer, Default: "60",
			Description: "How long a record a store answered is reused before the store is asked again. Read at start."},
		{Key: SettingReferencesMissCacheSeconds, EnvironmentVariable: "LLMBRIDGE_REFERENCES_MISS_CACHE_SECONDS", Kind: behavior, ValueType: integer, Default: "15",
			Description: "How long an id no store knows is remembered as unknown. Read at start."},
		{Key: SettingReferencesAccessCacheSeconds, EnvironmentVariable: "LLMBRIDGE_REFERENCES_ACCESS_CACHE_SECONDS", Kind: behavior, ValueType: integer, Default: "30",
			Description: "How long a caller's administrator flag and can_see_references grants are reused before principal-store and grant-store are read again. Read at start."},
		{Key: SettingReferencesLookupTimeout, EnvironmentVariable: "LLMBRIDGE_REFERENCES_LOOKUP_TIMEOUT_SECONDS", Kind: behavior, ValueType: integer, Default: "5",
			Description: "How long one store is given to answer for one id. Read at start."},
		{Key: SettingReferencesLookupConcurrency, EnvironmentVariable: "LLMBRIDGE_REFERENCES_LOOKUP_CONCURRENCY_PER_ASK", Kind: behavior, ValueType: integer, Default: "8",
			Description: "How many stores one POST /references/resolve asks at once. Read at start."},
	}
}
