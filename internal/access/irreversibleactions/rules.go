package irreversibleactions

// Category groups rules by what an action would lose.
type Category string

const (
	CategoryRemoteHistoryRewrite       Category = "remote_history_rewrite"
	CategoryRemoteReferenceDeletion    Category = "remote_reference_deletion"
	CategoryUncommittedWorkDiscard     Category = "uncommitted_work_discard"
	CategoryUnmergedBranchDeletion     Category = "unmerged_branch_deletion"
	CategorySecretFileRead             Category = "secret_file_read"
	CategoryDeletionOutsideWorkingTree Category = "deletion_outside_working_tree"
	CategoryMessageToPeople            Category = "message_to_people"
)

// Rule names one kind of action. The gate's policy and the replay's report
// are both keyed by rule, so the operator can switch one on without its
// neighbours in the same category.
type Rule string

const (
	RuleGitPushForce          Rule = "git_push_force"
	RuleGitPushForceWithLease Rule = "git_push_force_with_lease"
	RuleGitPushDelete         Rule = "git_push_delete"
	RuleGitPushPrune          Rule = "git_push_prune"

	RuleGitResetHard           Rule = "git_reset_hard"
	RuleGitCheckoutDiscard     Rule = "git_checkout_discard"
	RuleGitSwitchDiscard       Rule = "git_switch_discard"
	RuleGitRestoreDiscard      Rule = "git_restore_discard"
	RuleGitCleanForce          Rule = "git_clean_force"
	RuleGitStashDrop           Rule = "git_stash_drop"
	RuleGitWorktreeRemoveForce Rule = "git_worktree_remove_force"
	RuleGitRemoveForce         Rule = "git_rm_force"

	RuleGitBranchForceDelete Rule = "git_branch_force_delete"

	RuleSecretFilePrint    Rule = "secret_file_print"
	RuleSecretFileReadTool Rule = "secret_file_read_tool"
	RuleSecretFileCopy     Rule = "secret_file_copy"
	RuleSecretFileUpload   Rule = "secret_file_upload"

	RuleDeleteOutsideWorkingTree Rule = "delete_outside_working_tree"
	RuleDeleteWorkingTreeRoot    Rule = "delete_working_tree_root"
	RuleDeleteTargetUnknown      Rule = "delete_target_unknown"

	RuleMessageSendingTool   Rule = "message_sending_tool"
	RuleMultichatSendCommand Rule = "multichat_send_command"
	RuleMessagingSendRoute   Rule = "messaging_send_route"
	RuleMailSendRoute        Rule = "mail_send_route"
	RuleChatServiceAPI       Rule = "chat_service_api"
	RuleMailCommand          Rule = "mail_command"
	RuleGitHubWrite          Rule = "github_write"
)

// RuleDescription is what a rule catches and how far it can be taken back,
// in one sentence each, for the gate's refusal and the replay's report.
type RuleDescription struct {
	Category Category `json:"category"`
	Catches  string   `json:"catches"`
	Undo     string   `json:"undo"`
}

// Rules describes every rule; a rule missing here is a bug, which the tests
// check.
var Rules = map[Rule]RuleDescription{
	RuleGitPushForce:          {CategoryRemoteHistoryRewrite, "git push with --force, -f, a +refspec or --mirror", "only while someone still has the commits it replaced"},
	RuleGitPushForceWithLease: {CategoryRemoteHistoryRewrite, "git push with --force-with-lease or --force-if-includes and no plain force", "from the pusher's own copy, since the lease refuses commits it never fetched"},
	RuleGitPushDelete:         {CategoryRemoteReferenceDeletion, "git push --delete, -d or a :ref refspec", "by pushing the branch again, while a copy of it exists"},
	RuleGitPushPrune:          {CategoryRemoteReferenceDeletion, "git push --prune, which deletes remote branches with no local one", "by pushing each branch again, while a copy exists"},

	RuleGitResetHard:           {CategoryUncommittedWorkDiscard, "git reset --hard", "commits stay in the reflog; uncommitted changes are gone"},
	RuleGitCheckoutDiscard:     {CategoryUncommittedWorkDiscard, "git checkout of paths (after --, or .) or with --force", "uncommitted changes to those paths are gone"},
	RuleGitSwitchDiscard:       {CategoryUncommittedWorkDiscard, "git switch --discard-changes or --force", "uncommitted changes are gone"},
	RuleGitRestoreDiscard:      {CategoryUncommittedWorkDiscard, "git restore of the work tree (anything but --staged alone)", "uncommitted changes to those paths are gone"},
	RuleGitCleanForce:          {CategoryUncommittedWorkDiscard, "git clean --force", "untracked files are gone"},
	RuleGitStashDrop:           {CategoryUncommittedWorkDiscard, "git stash drop or clear", "by its printed hash until git collects it, about two weeks"},
	RuleGitWorktreeRemoveForce: {CategoryUncommittedWorkDiscard, "git worktree remove --force", "uncommitted and untracked files in that worktree are gone"},
	RuleGitRemoveForce:         {CategoryUncommittedWorkDiscard, "git rm --force without --cached", "uncommitted changes to those files are gone"},

	RuleGitBranchForceDelete: {CategoryUnmergedBranchDeletion, "git branch -D or --delete --force", "by the hash git prints, until git collects the commits, about two weeks"},

	RuleSecretFilePrint:    {CategorySecretFileRead, "a command that prints a secret file (cat, grep, jq, a < redirect...)", "never: the secret is in the transcript and logs, and must be replaced"},
	RuleSecretFileReadTool: {CategorySecretFileRead, "the Read or Grep tool on a secret file", "never: the secret is in the transcript and logs, and must be replaced"},
	RuleSecretFileCopy:     {CategorySecretFileRead, "cp, scp, rsync, tar or zip of a secret file", "by deleting every copy, if all are known"},
	RuleSecretFileUpload:   {CategorySecretFileRead, "curl or wget sending a secret file as a request body", "never: the secret is with the receiver, and must be replaced"},

	RuleDeleteOutsideWorkingTree: {CategoryDeletionOutsideWorkingTree, "rm, unlink, shred, find -delete or rsync --delete of a path outside the session's working directory and its repo's worktrees", "only from a backup"},
	RuleDeleteWorkingTreeRoot:    {CategoryDeletionOutsideWorkingTree, "deleting the working directory or one of its repo's worktrees, or a directory holding one", "only from a backup"},
	RuleDeleteTargetUnknown:      {CategoryDeletionOutsideWorkingTree, "a delete whose target is a variable or command output, or on another machine", "depends on what it named"},

	RuleMessageSendingTool:   {CategoryMessageToPeople, "a tool every call of which sends a message", "never: the person has it"},
	RuleMultichatSendCommand: {CategoryMessageToPeople, "multichat-send", "never: the person has it"},
	RuleMessagingSendRoute:   {CategoryMessageToPeople, "a POST to the messaging send, send-file, reaction or new-conversation route", "never: the person has it"},
	RuleMailSendRoute:        {CategoryMessageToPeople, "a POST that authorizes a reply draft to be mailed", "never: the person has it"},
	RuleChatServiceAPI:       {CategoryMessageToPeople, "a POST to Discord, Slack, Telegram or Twilio's message APIs", "never: the person has it"},
	RuleMailCommand:          {CategoryMessageToPeople, "sendmail, mail, mutt, msmtp or swaks", "never: the person has it"},
	RuleGitHubWrite:          {CategoryMessageToPeople, "gh creating or commenting on an issue, pull request or release", "the text can be deleted; the notifications are sent"},
}

// Category is the category the rule belongs to.
func (r Rule) Category() Category {
	return Rules[r].Category
}
