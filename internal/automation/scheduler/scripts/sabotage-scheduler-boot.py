#!/usr/bin/env python3
"""Score the scheduler's boot inside llm-bridge-server by breaking it on purpose.

The scoring engine, and the rules it enforces as refusals, lives in
scripts/sabotage.py. This file is only the case list: one edit per boot
decision the suite is meant to pin.

    POSTGRESTEST_ADMINISTRATOR_URL="$(scripts/test-postgres.sh url)" \\
        python3 internal/automation/scheduler/scripts/sabotage-scheduler-boot.py [--diffs|--crosstable]

(scripts/test-postgres.sh is at the module root. Without that variable the
suite cannot reach a database, and the known-positive control says so.)

The target is `enableScheduler` in cmd/llm-bridge-server/automation_modules.go,
which replaced the scheduler repo's cmd/scheduler/main.go when the scheduler
moved into this server. This replaces sabotage-cmd-scheduler.py, which aimed
at that file. Its tests are cmd/llm-bridge-server/automation_modules_test.go,
written for this scorer on 2026-11-29: until then no test called
enableScheduler, and internal/server's enableSchedulerOnTestDatabase copies its
runs-off wiring by hand rather than calling it.

What the old case list became:

  - Re-aimed, because the mechanism is still here: the known-positive control,
    the agent executor wired or not, stranded runs reconciled or not, a failed
    reconciliation swallowed, the routes' token, and a bus that cannot be
    reached (it stops the boot here too).
  - Gone with the daemon: the listen address, the serve error, the signal
    wait and the shutdown log lines. This server owns its own listener and
    shutdown, and enableScheduler hands back a close function instead.
  - Declared unnoticed, because they need NATS and nothing in this module can
    run a NATS server in a test: the client name on the bus, the bus handler's
    start, the event-trigger subscription, and every case about publishing the
    reconciled runs (the run log goes to NATS only).

New here: runs switched off (the jobs are served and a live run is left
alone), the notes address a runs-on boot requires, the order of the bus
connect and the reconciliation, the stored settings the agent executor
reads its model role from, and the ticker starting only with runs on.

Dropped: the old "token never reaches the API" case. api.New still takes a
token, but this server serves Routes(), the bare mux, so the token is never
checked here; see the note where the case would be.
"""

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from sabotage import REPO, Case, score  # noqa: E402

TARGET = REPO / "cmd/llm-bridge-server/automation_modules.go"
PACKAGES = ["./cmd/llm-bridge-server/"]

NO_NATS_IN_TESTS = ("the bus half of the boot needs a NATS server, and nothing in this "
                    "module can run one in a test")

RECONCILE = (
    "\t\tinterrupted, err := store.ReconcileOrphanedRuns()\n"
    "\t\tif err != nil {\n"
    "\t\t\treturn fail(fmt.Errorf(\"closing the runs the last process left going: %w\", err))\n"
    "\t\t}\n")


CASES = [
    # ---- controls ----
    Case(
        "CONTROL known-positive: the scheduler refuses every boot",
        [("\trunsEnabled := settings.Boolean(config.SettingSchedulerRunsEnabled)\n",
          "\tif cfg != nil {\n\t\treturn nil, fmt.Errorf(\"sabotage\")\n\t}\n"
          "\trunsEnabled := settings.Boolean(config.SettingSchedulerRunsEnabled)\n")],
    ),
    Case(
        "CONTROL known-negative: reword the agent-job principal log line",
        [('log.Printf("scheduler: agent jobs start sessions as %s", agentJobPrincipalID)',
          'log.Printf("scheduler: agent job sessions run as %s", agentJobPrincipalID)')],
        expected_unnoticed="an operator log line no test reads",
    ),

    # ---- runs on or off ----
    Case(
        "the runs setting is read upside down",
        [("\tif !runsEnabled {\n", "\tif runsEnabled {\n")],
    ),
    Case(
        "runs are never switched off, so run now works on a server told to run nothing",
        [("\t\tscheduler.SwitchRunsOff(config.SettingSchedulerRunsEnabled + \" is off on this server\")\n",
          "")],
    ),
    Case(
        "the runs-off refusal no longer names the setting that would switch runs on",
        [('scheduler.SwitchRunsOff(config.SettingSchedulerRunsEnabled + " is off on this server")',
          'scheduler.SwitchRunsOff("runs are off on this server")')],
    ),
    Case(
        "runs on with no notes address boots, so agent prompts name no workspace",
        [("\tif runsEnabled && notesURL == \"\" {\n", "\tif false && notesURL == \"\" {\n")],
    ),
    Case(
        "the missing-notes refusal no longer names the notes setting",
        [("config.SettingSchedulerRunsEnabled, config.SettingSchedulerNotesURL)",
          "config.SettingSchedulerRunsEnabled, \"the notes address\")")],
    ),

    # ---- a bus that cannot be reached ----
    Case(
        "the bus setting is ignored, so a box whose bus is down boots on with no bus",
        [("\t\tif natsURL != \"\" {\n", "\t\tif false {\n")],
    ),
    Case(
        "a failed bus connect is swallowed and the boot goes on",
        [("\t\t\t\treturn fail(fmt.Errorf(\"%s: %w\", config.SettingSchedulerNATSURL, err))\n",
          "\t\t\t\tnatsClient = nil\n")],
    ),
    Case(
        "a failed bus connect no longer names the setting",
        [("fmt.Errorf(\"%s: %w\", config.SettingSchedulerNATSURL, err)",
          "fmt.Errorf(\"connecting to NATS: %w\", err)")],
    ),
    Case(
        "the reconciliation runs before the bus connect, so a boot that stops on its "
        "bus has already closed runs a standalone scheduler may still own",
        [(RECONCILE, ""),
         ("\t\tvar natsClient *natsbus.Client\n", RECONCILE + "\t\tvar natsClient *natsbus.Client\n")],
    ),
    Case(
        "the scheduler names itself differently on the bus",
        [('const schedulerNATSClientName = "llm-bridge-server scheduler"',
          'const schedulerNATSClientName = "scheduler"')],
        expected_unnoticed=NO_NATS_IN_TESTS,
    ),
    Case(
        "the run log never goes to the bus",
        [("\t\t\tlogger = logging.New(natsClient)\n", "")],
        expected_unnoticed=NO_NATS_IN_TESTS,
    ),

    # ---- what runs before the first tick ----
    Case(
        "stranded runs are never reconciled, so they read as live duplicates forever",
        [("interrupted, err := store.ReconcileOrphanedRuns()",
          "interrupted, err := []schedulerdb.InterruptedRun(nil), error(nil)")],
    ),
    Case(
        "a failed reconciliation is swallowed and the boot continues",
        [("\t\t\treturn fail(fmt.Errorf(\"closing the runs the last process left going: %w\", err))\n",
          "\t\t\tinterrupted = nil\n")],
        expected_unnoticed="no test makes the reconciliation fail: it is one UPDATE on "
                           "a database the boot has just migrated",
    ),
    Case(
        "the runs reconciliation closed are never published",
        [("\t\t\tlogger.LogJobFinish(run.JobID, run.JobName, run.Schedule, run.RunID, "
          "runstatus.Interrupted, run.Output, run.FinishedAt.Sub(run.StartedAt))\n",
          "\t\t\t_, _ = run, runstatus.Interrupted\n")],
        expected_unnoticed=NO_NATS_IN_TESTS,
    ),

    # ---- the agent executor ----
    Case(
        "no agent executor is ever wired, so every agent job fails as not configured",
        [("\t\tscheduler.SetAgentExecutor(agents)\n", "\t\t_ = agents\n")],
    ),
    Case(
        "the agent executor reads another job's model role",
        [("func() string { return storedSettings.ModelRole(schedulerconfig.SettingAgentJobModelRole) }",
          "func() string { return storedSettings.ModelRole(schedulerconfig.SettingHeraldModelRole) }")],
    ),
    Case(
        "the stored settings are never attached, so every stored model role reads its default",
        [("\tif err := storedSettings.AttachStoredValues(store.ServiceSettingValues(), nil); err != nil {\n",
          "\tif err := error(nil); err != nil {\n")],
    ),
    Case(
        "a stored model role is never checked with model-store on write",
        [("\t\tstoredSettings.SetValidator(key, roles.CheckRole)\n", "\t\t_ = key\n")],
        expected_unnoticed="the boot tests write no setting through the routes",
    ),
    Case(
        "agent jobs get no notes address, so their prompts name no workspace",
        [("executor.NewAgentExecutor(srv.SchedulerBridge(), notesURL, agentJobPrincipalID,",
          "executor.NewAgentExecutor(srv.SchedulerBridge(), \"\", agentJobPrincipalID,")],
        expected_unnoticed="the test server has no model registry, so the agent job "
                           "stops on its model role before it writes a prompt",
    ),
    Case(
        "agent jobs start their sessions as no principal",
        [("executor.NewAgentExecutor(srv.SchedulerBridge(), notesURL, agentJobPrincipalID,",
          "executor.NewAgentExecutor(srv.SchedulerBridge(), notesURL, \"\",")],
        expected_unnoticed="the test server has no model registry, so the agent job "
                           "stops on its model role before it starts a session",
    ),

    # ---- the bus half, wired only with a connection ----
    Case(
        "the bus handler is built with no connection behind it",
        [("\t\tif natsClient != nil {\n\t\t\tbusHandler, err",
          "\t\tif true {\n\t\t\tbusHandler, err")],
    ),
    Case(
        "the bus handler is never started, so no bus command is answered",
        [("\t\t\tif err := busHandler.Start(); err != nil {\n",
          "\t\t\tif err := error(nil); err != nil {\n")],
        expected_unnoticed=NO_NATS_IN_TESTS,
    ),
    Case(
        "event triggers are never subscribed",
        [("\t\t\tif err := consumer.Subscribe(natsClient); err != nil {\n",
          "\t\t\tif err := error(nil); consumer == nil && err != nil {\n")],
        expected_unnoticed=NO_NATS_IN_TESTS,
    ),

    # ---- the ticker, the routes and the close function ----
    Case(
        "the cron ticker is never started",
        [("\tif err := scheduler.Start(); err != nil {\n", "\tif err := error(nil); err != nil {\n")],
    ),
    # Not a case: the routes' token. api.New takes one, but this server serves
    # Routes(), the bare mux, so the token is never checked here and the
    # server's own gate decides who may call. Mutating it changes nothing a
    # caller can see; the old daemon's "token never reaches the API" case has
    # no mechanism left to aim at.
    Case(
        "the scheduler's routes are never served",
        [("\tsrv.EnableScheduler(routes)\n", "")],
    ),
    Case(
        "scheduler jobs are never readable as references",
        [("\tsrv.EnableSchedulerJobReferences(routes)\n", "")],
        expected_unnoticed="the reference readers are tested in internal/server, through "
                           "enableSchedulerOnTestDatabase's copy of this wiring",
    ),
    Case(
        "the close function leaves the ticker running",
        [("\tclosers = append(closers, scheduler.Stop)\n", "")],
        expected_unnoticed="a ticker left running does not stop a second boot, and no "
                           "test watches for a tick after close",
    ),
    Case(
        "the close function leaves the pool open",
        [("\t\tif err := pool.Close(); err != nil {\n\t\t\tlog.Printf(\"postgres: closing the scheduler module",
          "\t\tif err := error(nil); err != nil {\n\t\t\tlog.Printf(\"postgres: closing the scheduler module")],
        expected_unnoticed="postgrestest drops the database at the end of the test "
                           "whatever pools are open, so a leaked pool is never seen",
    ),
]


if __name__ == "__main__":
    sys.exit(score([TARGET], PACKAGES, CASES))
