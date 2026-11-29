package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kayushkin/llm-bridge/servicesettings"

	schedulerconfig "github.com/kayushkin/llm-bridge-server/internal/automation/scheduler/config"
)

// The defaults that ship, and the wiring that carries them to the tick.
//
// Every one of these was unreachable until parseFlags was lifted out of main().
// The suite in priority_test.go, session_test.go and text_test.go builds its own
// fixtures, so every value it asserts is one the tests chose; the values this
// binary actually starts with had never been read by anything.
//
// Two families are worth more than the rest here:
//
//   - The NINE switches that turn a tick into a no-op. Eight are early exits
//     (-list-vocabularies, -register, -merge, -backfill-due,
//     -refile-unread-since, -sender, -message, -dump-digest) and the ninth
//     (-dry-run) neuters the writes. Any one of them shipping ON leaves a binary that runs
//     every 15 minutes, reads the board, logs, exits 0 and files nothing — which
//     from outside is a quiet mailbox.
//   - The TWO that decide spend. The model role picks which models read every
//     digest — the scheduler's stored setting, not a flag — and -max bounds
//     how much mail one tick pays to classify.

// noEnvironment is a process started with none of these
// variables set, which is how the scheduler runs this binary: jobs run as
// `sh -c` with only the scheduler's own thin environment.
var noEnvironment = servicesettings.MapEnvironment(map[string]string{})

// environmentWith answers only for the keys given to it, so a test states the
// environment it means rather than inheriting the one the test binary happens
// to have.
func environmentWith(values map[string]string) servicesettings.Environment {
	return servicesettings.MapEnvironment(values)
}

func TestTheDefaultsThatShipAreTheOnesThisBinaryStartsWith(t *testing.T) {
	cfg, err := parseFlags(nil, noEnvironment, "/home/someone")
	if err != nil {
		t.Fatalf("parsing an empty command line: %v", err)
	}

	// Spelled out one per line rather than as a struct literal comparison so a
	// failure names the flag that moved instead of printing two twenty-field
	// structs and leaving the reader to diff them.
	for _, check := range []struct {
		name string
		got  any
		want any
	}{
		{"-list-vocabularies", cfg.ListVocabularies, false},
		{"-register", cfg.RegisterJob, false},
		{"-dry-run", cfg.DryRun, false},
		{"-dump-digest", cfg.DumpDigest, false},
		{"-board-id", cfg.BoardID, ""},
		{"-bridge-url", cfg.BridgeURL, "http://localhost:8160"},
		{"-max", cfg.MaxEmails, 50},
		{"-backfill", cfg.Backfill, false},
		{"-merge", cfg.MergePass, false},
		{"-backfill-due", cfg.BackfillDue, false},
		{"-refile-unread-since", cfg.RefileUnreadSince, ""},
		{"-sender", cfg.SenderQuery, ""},
		{"-message", cfg.MessageQuery, ""},
		{"-note", cfg.NoteText, ""},
		{"-delete-note", cfg.DeleteNote, false},

		{"issues", cfg.IssuesURL, "http://localhost:8160/issues"},
		{"mail", cfg.MailURL, "http://localhost:8160/mail"},
		{"notes", cfg.NotesURL, "http://localhost:8160/notes"},
		{"principals", cfg.PrincipalsURL, "http://localhost:8160/principals"},
		{"scheduler", cfg.SchedulerURL, "http://localhost:8160/scheduler"},
		{"registered command", cfg.BinaryPath, "/home/someone/bin/email-classifier"},
	} {
		if check.got != check.want {
			t.Errorf("%s default = %v, want %v", check.name, check.got, check.want)
		}
	}
}

// TestThereIsNoBoardToDefaultTo pins that the board is named, never assumed.
//
// The board's classifier setting is what a tick files with — the vocabulary,
// the mailstack accounts, whether new cards are parked — so a tick with no
// board id has nothing to run with. Until 2026-09-11 an empty -board-id fell
// back to finding the board by the name "Email", which is the name-join fork
// pinning the id exists to prevent. -list-vocabularies reads no board and is
// the one mode exempt.
func TestThereIsNoBoardToDefaultTo(t *testing.T) {
	cfg, err := parseFlags(nil, noEnvironment, "/home/someone")
	if err != nil {
		t.Fatalf("parsing an empty command line: %v", err)
	}
	if cfg.BoardID != "" {
		t.Errorf("-board-id ships with a value (%q): every host would pin the same board", cfg.BoardID)
	}
	if err := cfg.validate(); err == nil {
		t.Error("a tick with no -board-id validated: it has no classifier setting to run with")
	}

	cfg, err = parseFlags([]string{"-list-vocabularies"}, noEnvironment, "/home/someone")
	if err != nil {
		t.Fatalf("parsing -list-vocabularies: %v", err)
	}
	if err := cfg.validate(); err != nil {
		t.Errorf("-list-vocabularies reads no board but was refused: %v", err)
	}
}

// TestTheStandaloneStoreFlagsAreGone pins that a job still passing an address
// or token of a standalone store fails at parse, loudly: every store is a path
// under -bridge-url now, and a flag quietly ignored would look like it worked.
func TestTheStandaloneStoreFlagsAreGone(t *testing.T) {
	for _, removed := range []string{"-kanban-url=http://localhost:8305", "-mail-url=http://localhost:8195", "-mail-token=changeme",
		"-noteboard-url=http://localhost:8191", "-principal-store-url=http://127.0.0.1:8314"} {
		if outcome := parseFlagsInChildProcess(t, removed); !outcome.Failed {
			t.Errorf("%s still parses; the store is a path under -bridge-url now", removed)
		}
	}
}

// TestTheFlagsTheBoardReplacedAreGone pins that a job still passing a flag the
// board now owns fails at parse, loudly, rather than having its value quietly
// ignored in favor of the board's — which would look like the flag working.
func TestTheFlagsTheBoardReplacedAreGone(t *testing.T) {
	for _, removed := range []string{"-board=Email", "-vocabulary=work", "-account=demo-work", "-hold-new-cards"} {
		if outcome := parseFlagsInChildProcess(t, removed); !outcome.Failed {
			t.Errorf("%s still parses; the board's classifier setting owns it now", removed)
		}
	}
}

// TestEveryNoOpSwitchShipsOff is separate from the table above even though it
// repeats six of its rows, because the reason these values matter is not that
// they are off but what ON would look like from outside: a tick that reads the
// board, logs a full pass, files nothing, and exits 0.
//
// This binary has nine of them where its siblings have one. Eight are early
// exits that return before any new mail is read at all, and -refile-unread-since
// is the one whose no-op is not harmless: shipped ON it would strip mail off the
// board every fifteen minutes.
func TestEveryNoOpSwitchShipsOff(t *testing.T) {
	cfg, err := parseFlags(nil, noEnvironment, "/home/someone")
	if err != nil {
		t.Fatalf("parsing an empty command line: %v", err)
	}
	for _, check := range []struct {
		flag       string
		on         bool
		whatItDoes string
	}{
		{"-list-vocabularies", cfg.ListVocabularies, "every tick prints the vocabulary names and exits before reading the board"},
		{"-register", cfg.RegisterJob, "every tick tries to register a cron job and exits before reading the board"},
		{"-merge", cfg.MergePass, "every tick runs the merge pass and returns, filing no new mail at all"},
		{"-backfill-due", cfg.BackfillDue, "every tick runs the one-off deadline recovery and returns, filing no new mail"},
		{"-refile-unread-since", cfg.RefileUnreadSince != "", "every tick unfiles mail off the board and returns, filing no new mail"},
		{"-sender", cfg.SenderQuery != "", "every tick reports on one address and returns, filing no new mail"},
		{"-message", cfg.MessageQuery != "", "every tick reports on one message and returns, filing no new mail"},
		{"-dump-digest", cfg.DumpDigest, "every tick prints the digest to stdout and never calls the model or writes a card"},
		{"-dry-run", cfg.DryRun, "every tick classifies at full model cost and writes nothing to the board"},
	} {
		if check.on {
			t.Errorf("%s ships ON: %s", check.flag, check.whatItDoes)
		}
	}
}

// TestTheTwoValuesThatDecideSpend covers what one tick can cost.
//
// The model role is the larger of the two. It is the scheduler's stored
// setting, read by run, so no flag or variable of this binary may set it: a
// second source would silently beat the settings page. The scheduler seeds
// that setting from schedulerconfig's default, so a default that drifted to a
// frontier role would multiply the bill for the same work with nothing
// failing; the two seeds are pinned here, where this binary's spend is.
func TestTheTwoValuesThatDecideSpend(t *testing.T) {
	cfg, err := parseFlags(nil, noEnvironment, "/home/someone")
	if err != nil {
		t.Fatalf("parsing an empty command line: %v", err)
	}
	if cfg.FilingModelRole != "" || cfg.MergeModelRole != "" {
		t.Errorf("parseFlags set a model role (%q, %q); only run, reading the scheduler's settings, may", cfg.FilingModelRole, cfg.MergeModelRole)
	}
	if schedulerconfig.DefaultEmailClassifierModelRole != "default" {
		t.Errorf("schedulerconfig.DefaultEmailClassifierModelRole is %q, want \"default\": filing runs every 15 minutes and a drift here is a silent bill", schedulerconfig.DefaultEmailClassifierModelRole)
	}
	if schedulerconfig.DefaultEmailClassifierMergeModelRole != "balanced" {
		t.Errorf("schedulerconfig.DefaultEmailClassifierMergeModelRole is %q, want \"balanced\"", schedulerconfig.DefaultEmailClassifierMergeModelRole)
	}
	for _, flagName := range []string{"-model", "-merge-model"} {
		if _, err := parseFlags([]string{flagName, "balanced"}, noEnvironment, "/home/someone"); err == nil {
			t.Errorf("%s was accepted", flagName)
		}
	}
	for _, variable := range []string{"EMAIL_CLASSIFIER_MODEL", "EMAIL_CLASSIFIER_MERGE_MODEL"} {
		if _, err := parseFlags(nil, environmentWith(map[string]string{variable: "balanced"}), "/home/someone"); !errors.Is(err, errSettingsRefused) {
			t.Errorf("%s left set = %v, want the settings refusal", variable, err)
		}
	}
	if cfg.MaxEmails != maxEmailsPerTick {
		t.Errorf("-max default = %d, want maxEmailsPerTick (%d)", cfg.MaxEmails, maxEmailsPerTick)
	}
}

// TestEachStoreIsItsOwnPathUnderTheBridge is the test the store addresses
// were given named fields for.
//
// Five addresses land in this config, all strings that would be accepted in
// each other's place and all derived from one variable, so a swap compiles
// clean and passes every other test in the package. Asserting each field's
// path under a distinct bridge address is what makes a swap fail.
func TestEachStoreIsItsOwnPathUnderTheBridge(t *testing.T) {
	cfg, err := parseFlags(nil, environmentWith(map[string]string{
		"EMAIL_BOARD_ID": "board-from-the-environment",
		"LLM_BRIDGE_URL": "http://bridge.example",
	}), "/home/someone")
	if err != nil {
		t.Fatalf("parsing an empty command line: %v", err)
	}

	for _, check := range []struct {
		field string
		got   string
		want  string
	}{
		{"BoardID", cfg.BoardID, "board-from-the-environment"},
		{"BridgeURL", cfg.BridgeURL, "http://bridge.example"},
		{"IssuesURL", cfg.IssuesURL, "http://bridge.example/issues"},
		{"MailURL", cfg.MailURL, "http://bridge.example/mail"},
		{"NotesURL", cfg.NotesURL, "http://bridge.example/notes"},
		{"PrincipalsURL", cfg.PrincipalsURL, "http://bridge.example/principals"},
		{"SchedulerURL", cfg.SchedulerURL, "http://bridge.example/scheduler"},
	} {
		if check.got != check.want {
			t.Errorf("%s = %q, want %q", check.field, check.got, check.want)
		}
	}

	// -bridge-url beats the variable, and the stores follow it.
	cfg, err = parseFlags([]string{"-bridge-url=http://flag.example/"}, environmentWith(map[string]string{
		"LLM_BRIDGE_URL": "http://bridge.example",
	}), "/home/someone")
	if err != nil {
		t.Fatalf("parsing -bridge-url: %v", err)
	}
	if cfg.IssuesURL != "http://flag.example/issues" || cfg.MailURL != "http://flag.example/mail" {
		t.Errorf("the stores did not follow -bridge-url: issues %q, mail %q", cfg.IssuesURL, cfg.MailURL)
	}
}

// TestTheServicePrincipalTokenReachesItsField pins that the credential is
// read, and that a standalone store's token left in the environment stops
// nothing: no binary owns those names, and none reads them.
func TestTheServicePrincipalTokenReachesItsField(t *testing.T) {
	cfg, err := parseFlags(nil, environmentWith(map[string]string{
		"LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN": "llm-bridge-service-principal-token-v1.test",
		"MAILSTACK_TOKEN":                    "mail-token-value",
		"KANBAN_STORE_SERVICE_TOKEN":         "kanban-token-value",
	}), "/home/someone")
	if err != nil {
		t.Fatalf("parsing an empty command line: %v", err)
	}
	if cfg.BridgeServicePrincipalToken != "llm-bridge-service-principal-token-v1.test" {
		t.Errorf("BridgeServicePrincipalToken = %q", cfg.BridgeServicePrincipalToken)
	}
}

func TestTheRegisteredCommandIsBuiltFromTheGivenHome(t *testing.T) {
	cfg, err := parseFlags(nil, noEnvironment, "/tmp/elsewhere")
	if err != nil {
		t.Fatalf("parsing an empty command line: %v", err)
	}
	if want := filepath.Join("/tmp/elsewhere", "bin", "email-classifier"); cfg.BinaryPath != want {
		t.Errorf("registered command = %q, want %q", cfg.BinaryPath, want)
	}
}

func TestExplicitArgumentsBeatBothTheEnvironmentAndTheDefault(t *testing.T) {
	cfg, err := parseFlags(
		[]string{"-dry-run", "-max=7", "-board-id=from-the-argument"},
		environmentWith(map[string]string{
			"EMAIL_BOARD_ID": "from-the-environment",
		}),
		"/home/someone",
	)
	if err != nil {
		t.Fatalf("parsing: %v", err)
	}
	if !cfg.DryRun {
		t.Error("-dry-run was not applied")
	}
	if cfg.MaxEmails != 7 {
		t.Errorf("-max = %d, want 7", cfg.MaxEmails)
	}
	// This has to win over the variable, not merely over the built-in
	// default: the variable is what supplies the flag's default, so a
	// precedence bug here looks like the flag being ignored only on hosts that
	// set it — and this host sets EMAIL_BOARD_ID.
	if cfg.BoardID != "from-the-argument" {
		t.Errorf("-board-id = %q, want the argument, not the environment", cfg.BoardID)
	}
}

// TestATickWithNoBudgetIsRefusedRatherThanReportingSuccess covers the one input
// in this configuration that fails silently instead of loudly.
//
// collectUnfiled's budget check is `len(out) >= cfg.MaxEmails`, which is already
// true at zero — so a -max of 0 walks no page, reads no message, logs "nothing
// new to file" and exits 0, every 15 minutes, while mail piles up.
//
// The board id is given so that -max is the only thing wrong. Without it,
// validate refuses the missing board instead, and the test stays green with
// the -max guard deleted.
func TestATickWithNoBudgetIsRefusedRatherThanReportingSuccess(t *testing.T) {
	for _, max := range []string{"-max=0", "-max=-1"} {
		cfg, err := parseFlags([]string{"-board-id=board-42", max}, noEnvironment, "/home/someone")
		if err != nil {
			t.Fatalf("parsing %s: %v", max, err)
		}
		if err := cfg.validate(); err == nil {
			t.Errorf("%s validated: the tick would file nothing and still report success", max)
		}
	}
}

// TestTheDefaultsWithABoardValidate: the shipped defaults plus the one thing a
// tick must be told — which board — are a configuration that runs.
func TestTheDefaultsWithABoardValidate(t *testing.T) {
	cfg, err := parseFlags([]string{"-board-id=board-42"}, noEnvironment, "/home/someone")
	if err != nil {
		t.Fatalf("parsing an empty command line: %v", err)
	}
	if err := cfg.validate(); err != nil {
		t.Fatalf("the configuration this binary ships with does not validate: %v", err)
	}
}

// TestTheRegisteredJobIsTheOneTheSchedulerCanActuallyRun pins the payload
// -register POSTs.
//
// This is written once per host, by hand, and a wrong one fails every tick until
// someone reads the run log. The timeout
// is the quiet one: 0 means the scheduler's 5-minute default, and a tick that
// makes one live provider round trip per message routinely outruns that, so it
// would be killed mid-run — reported as `timeout`, with the board half-written.
func TestTheRegisteredJobIsTheOneTheSchedulerCanActuallyRun(t *testing.T) {
	cfg, err := parseFlags([]string{"-board-id=board-42"}, noEnvironment, "/home/someone")
	if err != nil {
		t.Fatalf("parsing an empty command line: %v", err)
	}
	payload := schedulerJob(cfg).Payload()

	for _, check := range []struct {
		key  string
		want any
	}{
		{"name", "email-classifier-tick"},
		{"schedule", "*/15 * * * *"},
		{"type", "shell"},
		{"timeout_seconds", 900},
		{"command", "/home/someone/bin/email-classifier -board-id board-42"},
	} {
		if got := payload[check.key]; got != check.want {
			t.Errorf("registered job %s = %v, want %v", check.key, got, check.want)
		}
	}
	if payload["timeout_seconds"] == 0 {
		t.Error("the job registers with no timeout, so the scheduler's 5-minute default kills every tick that runs long")
	}
}

// TestAPinnedBoardIdReachesTheRegisteredCommand is the reason registeredCommand
// is a function.
//
// The scheduler runs jobs as `sh -c` with its own thin environment, so
// EMAIL_BOARD_ID does not reach the process — the id has to be baked into the
// command string or the job has no board to read its classifier setting from.
func TestAPinnedBoardIdReachesTheRegisteredCommand(t *testing.T) {
	if got := registeredCommand("/home/someone/bin/email-classifier", "board-42"); got != "/home/someone/bin/email-classifier -board-id board-42" {
		t.Errorf("registered command = %q, want the board id baked in", got)
	}

	// And it has to arrive from the flag, not only from the environment: before
	// the seam, registerSchedulerJob read EMAIL_BOARD_ID directly and ignored
	// -board-id entirely, so `-register -board-id X` warned that no id was
	// pinned and then registered a job without one.
	cfg, err := parseFlags([]string{"-board-id=board-42"}, noEnvironment, "/home/someone")
	if err != nil {
		t.Fatalf("parsing: %v", err)
	}
	if got := schedulerJob(cfg).Payload()["command"]; got != "/home/someone/bin/email-classifier -board-id board-42" {
		t.Errorf("-board-id did not reach the registered command: %v", got)
	}
}

// TestHelpIsDistinguishableFromABadArgument pins the two error shapes main maps
// to different exit codes. Without the sentinel check, `-h` would exit 2.
func TestHelpIsDistinguishableFromABadArgument(t *testing.T) {
	help := parseFlagsInChildProcess(t, "-h")
	if !help.Help {
		t.Fatalf("-h did not return flag.ErrHelp, so main would exit 2 rather than 0: %s", help.Message)
	}

	unknown := parseFlagsInChildProcess(t, "-nonsense")
	if !unknown.Failed {
		t.Fatal("an unknown flag parsed cleanly")
	}
	if unknown.Help {
		t.Fatal("an unknown flag was reported as help, so main would exit 0 on a typo")
	}
}

// parseFlagsOutcome is what parseFlags returned in the child process: whether
// it returned an error, the error's text, and whether that error was
// flag.ErrHelp.
type parseFlagsOutcome struct {
	Failed  bool
	Message string
	Help    bool
}

const (
	parseFlagsChildArgumentsVariable = "PARSE_FLAGS_CHILD_ARGUMENTS"
	parseFlagsChildOutcomePrefix     = "parse-flags-child-outcome: "
)

// parseFlagsInChildProcess runs parseFlags on args in a fresh copy of this test
// binary and reports what it returned.
//
// Every test that hands parseFlags a bad argument goes through here. If the
// flag set goes back to ExitOnError, a bad argument calls os.Exit, and
// in-process that ends the whole test binary: whichever bad-argument test runs
// first takes every later test with it and prints no failure line naming
// itself. In a child the exit ends only the child, and the parent reports it
// as this test's failure.
func parseFlagsInChildProcess(t *testing.T, args ...string) parseFlagsOutcome {
	t.Helper()
	encoded, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("encoding %q for the child process: %v", args, err)
	}
	child := exec.Command(os.Args[0], "-test.run=^TestParseFlagsAsTheChildProcess$")
	child.Env = append(os.Environ(), parseFlagsChildArgumentsVariable+"="+string(encoded))
	output, runErr := child.CombinedOutput()
	for _, line := range strings.Split(string(output), "\n") {
		if reported, found := strings.CutPrefix(line, parseFlagsChildOutcomePrefix); found {
			var outcome parseFlagsOutcome
			if err := json.Unmarshal([]byte(reported), &outcome); err != nil {
				t.Fatalf("reading the child's outcome %q: %v", reported, err)
			}
			return outcome
		}
	}
	childExit := fmt.Sprint(runErr)
	if runErr == nil {
		childExit = child.ProcessState.String()
	}
	t.Fatalf("parseFlags(%q) ended the process instead of returning an error (%s), "+
		"so main's exit codes are the flag package's and any caller dies with it:\n%s",
		args, childExit, output)
	return parseFlagsOutcome{}
}

// TestParseFlagsAsTheChildProcess is the child half of parseFlagsInChildProcess.
// Run directly, it skips.
func TestParseFlagsAsTheChildProcess(t *testing.T) {
	encoded, isChild := os.LookupEnv(parseFlagsChildArgumentsVariable)
	if !isChild {
		t.Skip("runs only as the child of parseFlagsInChildProcess")
	}
	var args []string
	if err := json.Unmarshal([]byte(encoded), &args); err != nil {
		t.Fatalf("reading the arguments %q: %v", encoded, err)
	}
	_, err := parseFlags(args, noEnvironment, "/home/someone")
	outcome := parseFlagsOutcome{Failed: err != nil, Help: errors.Is(err, flag.ErrHelp)}
	if err != nil {
		outcome.Message = err.Error()
	}
	reported, err := json.Marshal(outcome)
	if err != nil {
		t.Fatalf("encoding the outcome: %v", err)
	}
	fmt.Println(parseFlagsChildOutcomePrefix + string(reported))
}

// TestParsingTwiceDoesNotPanic is the property that makes every test above
// possible. On the package-level flag.CommandLine the second call redefines
// every flag and panics, and the failure reads as a broken fixture rather than
// as the seam being unusable.
func TestParsingTwiceDoesNotPanic(t *testing.T) {
	if _, err := parseFlags(nil, noEnvironment, "/home/someone"); err != nil {
		t.Fatalf("first parse: %v", err)
	}
	if _, err := parseFlags(nil, noEnvironment, "/home/someone"); err != nil {
		t.Fatalf("second parse: %v", err)
	}
}

// A misspelled EMAIL_CLASSIFIER_MODEL or EMAIL_BOARD_ID used to be ignored. It
// now stops the binary, and main prints why.
func TestAMisspelledEmailClassifierVariableIsRefused(t *testing.T) {
	for _, misspelled := range []string{"EMAIL_CLASSIFIER_MODLE", "EMAIL_BOARD_IDS"} {
		_, err := parseFlags(nil, environmentWith(map[string]string{misspelled: "x"}), "/home/someone")
		if !errors.Is(err, errSettingsRefused) {
			t.Errorf("%s: parseFlags = %v, want errSettingsRefused", misspelled, err)
		}
	}
}
