"""Where the scheduler repo's code lives now that llm-bridge-server holds it.

The scorers here came from the scheduler repo, where every binary sat under
`cmd/` and every shared package under `internal/`, both beside `scripts/`.
In llm-bridge-server the scheduler itself is `internal/automation/scheduler`,
but its job binaries and their shared packages moved to
`internal/automation/workers`, and three packages were renamed on the way:

    cmd/<binary>/               -> workers/<binary>/cmd/<binary>/
    internal/kanbanclient/      -> workers/shared/issuesclient/
    internal/kanbanvocab/       -> workers/shared/boardvocabulary/
    internal/config/jobs.go     -> workers/shared/workersettings/workersettings.go
    internal/<other shared>/    -> workers/shared/<other shared>/

`sabotage.REPO` is the git work tree, which here is the module root, and the
engine runs `go` there, so a package is named by its path from MODULE.
"""

import os
from pathlib import Path

SCHEDULER = Path(__file__).resolve().parent.parent
WORKERS = SCHEDULER.parent / "workers"
SHARED = WORKERS / "shared"
MODULE = SCHEDULER.parents[2]


def binary(name):
    """The directory of a job binary's main package."""
    return WORKERS / name / "cmd" / name


def package(directory):
    """A `go test` argument for `directory`, which the engine runs from MODULE."""
    return "./" + os.path.relpath(directory, MODULE) + "/"
