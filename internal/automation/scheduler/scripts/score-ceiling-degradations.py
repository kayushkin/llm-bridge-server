#!/usr/bin/env python3
"""Score cmd/spend-ceiling-guard's degradation tests by breaking the code they pin.

The guard's paged item read moved out of its main.go into the shared
workers/shared/issueitemsclient package, which has no tests of its own; the
guard's suite is what pins it. So an arm names the file it plants its defect in,
MAIN or ITEMS, and every arm is scored against the guard's package.

A green suite is a claim about a suite, not about the code. This plants one
defect at a time and asks whether anything goes red.

Three outcomes, not two. A mutation that does not COMPILE exits non-zero exactly
as a red suite does, so a scorer reading only the exit code scores a build
failure as a catch and reports a test that tested nothing. Every arm here is
therefore judged on the output as well: `build failed`, `undefined:`,
`imported and not used` and friends are ABORTED, and an ABORTED arm is a hole in
the scorer, not a win.

The repository is resolved from __file__ and printed, so running this from one
checkout can never score another (card cdb2e1fc). Files are restored from bytes
captured in this process, never with `git checkout` -- a harness that restores
with git can only score COMMITTED work, and an uncommitted repair scores as a
repair that failed.
"""
import pathlib
import re
import subprocess
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
from consolidated_layout import MODULE, SHARED, binary, package  # noqa: E402

REPO = MODULE
MAIN = binary("spend-ceiling-guard") / "main.go"
ITEMS = SHARED / "issueitemsclient" / "issueitemsclient.go"
TARGETS = (MAIN, ITEMS)
PKG = package(binary("spend-ceiling-guard"))

# name -> (target, old, new, expectation). expectation "caught" = at least one
# test must go red; "survives" = the suite must stay green.
ARMS = [
    ("drop-the-unpriceable-subtree-record", MAIN,
     '\t\t\tdegraded.Record("item %s: spend unreadable (%v) — its ceiling went unenforced this tick", it.ID, err)\n',
     '',
     "caught"),
    ("drop-the-failed-hold-record", MAIN,
     '\t\t\tdegraded.Record("item %s is OVER CEILING ($%.2f of $%.2f) and the hold FAILED (%v) — it is still dispatchable",\n\t\t\t\tit.ID, spent, ceiling, err)\n',
     '',
     "caught"),
    ("drop-the-truncation-record", MAIN,
     '\t\tdegraded.Record("read only %d issue items before hitting the %d-page safety bound: the spend tree is incomplete and every ceiling below it is priced too LOW",\n\t\t\tlen(items), issueitemsclient.MaxPages)\n',
     '',
     "caught"),
    ("the-run-always-exits-zero", MAIN,
     "\treturn degraded.ExitCode()\n}",
     "\t_ = degraded\n\treturn 0\n}",
     "caught"),
    ("the-failed-hold-does-not-name-the-task", MAIN,
     'degraded.Record("item %s is OVER CEILING ($%.2f of $%.2f) and the hold FAILED (%v) — it is still dispatchable",\n\t\t\t\tit.ID, spent, ceiling, err)',
     'degraded.Record("a task is OVER CEILING ($%.2f of $%.2f) and the hold FAILED (%v) — it is still dispatchable",\n\t\t\t\tspent, ceiling, err)',
     "caught"),
    ("the-read-stops-after-one-page", ITEMS,
     "\tfor page := 0; page < MaxPages; page++ {",
     "\tfor page := 0; page < 1; page++ {",
     "caught"),
    ("a-short-page-is-not-the-end", ITEMS,
     "\t\tif len(batch) < PageSize {\n\t\t\treturn items, false, nil\n\t\t}",
     "\t\tif false {\n\t\t\treturn items, false, nil\n\t\t}",
     "caught"),
    ("the-bound-is-reached-quietly", ITEMS,
     "\treturn items, true, nil\n}",
     "\treturn items, false, nil\n}",
     "caught"),
    ("an-item-seen-twice-is-counted-twice", ITEMS,
     "\t\t\tif seen[it.ID] {\n\t\t\t\tcontinue\n\t\t\t}",
     "\t\t\tif false && seen[it.ID] {\n\t\t\t\tcontinue\n\t\t\t}",
     "caught"),
    ("the-read-forgets-include_held", ITEMS,
     '"%s/items?include_held=true&limit=%d&offset=%d"',
     '"%s/items?limit=%d&offset=%d"',
     "caught"),
    ("an-already-parked-task-is-priced-again", MAIN,
     "\t\tif it.HeldAt != nil {\n\t\t\tcontinue // already parked; no reason to price it out again\n\t\t}",
     "\t\tif false && it.HeldAt != nil {\n\t\t\tcontinue // already parked; no reason to price it out again\n\t\t}",
     "caught"),
    ("a-dry-run-writes-anyway", MAIN,
     "\t\tif cfg.dryRun {",
     "\t\tif false && cfg.dryRun {",
     "caught"),
    # --- controls. These must NOT redden, or the suite is going red on anything.
    ("reword-a-log-line-no-test-reads", MAIN,
     'log.Printf("loaded %d items", len(items))',
     'log.Printf("items: %d", len(items))',
     "survives"),
    ("halve-the-page-size", ITEMS,
     "\tPageSize = 1000",
     "\tPageSize = 500",
     "survives"),
]

ABORT_MARKERS = ("build failed", "undefined:", "imported and not used",
                 "declared and not used", "syntax error", "cannot use",
                 "[build failed]", "no required module")


def run_tests():
    p = subprocess.run(["go", "test", "-count=1", PKG], cwd=REPO,
                       capture_output=True, text=True)
    return p.returncode, p.stdout + p.stderr


def main():
    if "--list-sabotages" in sys.argv:
        for name, _, _, _, _ in ARMS:
            print(name)
        return 0

    print(f"scoring repository: {REPO}")
    head = subprocess.run(["git", "rev-parse", "HEAD"], cwd=REPO,
                          capture_output=True, text=True).stdout.strip()
    dirty = subprocess.run(["git", "status", "--porcelain", "--", *map(str, TARGETS)],
                           cwd=REPO, capture_output=True, text=True).stdout.strip()
    print(f"scoring commit:     {head}{' (a target is DIRTY -- you are scoring uncommitted bytes)' if dirty else ''}")

    originals = {target: target.read_text() for target in TARGETS}

    code, out = run_tests()
    if code != 0:
        print("BASELINE IS RED -- fix that before scoring any arm:\n" + out)
        return 2
    print("baseline: GREEN\n")

    only = None
    if "--sabotage" in sys.argv:
        only = sys.argv[sys.argv.index("--sabotage") + 1]

    caught = missed = aborted = survived = wrong = 0
    for name, target, old, new, expect in ARMS:
        if only and name != only:
            continue
        original = originals[target]
        if old not in original:
            print(f"  ABORTED  {name}  -- anchor not found in {target.name}; the arm points at code that moved")
            aborted += 1
            continue
        if original.count(old) != 1:
            print(f"  ABORTED  {name}  -- anchor matches {original.count(old)} times in {target.name}; the edit would be one nobody chose")
            aborted += 1
            continue
        target.write_text(original.replace(old, new, 1))
        try:
            code, out = run_tests()
        finally:
            target.write_text(original)

        if any(m in out for m in ABORT_MARKERS):
            print(f"  ABORTED  {name}  -- the mutation did not compile, so nothing was tested")
            aborted += 1
            continue

        red = code != 0
        if expect == "caught":
            if red:
                names = sorted(set(re.findall(r"--- FAIL: (\w+)", out)))
                print(f"  CAUGHT   {name}  by {', '.join(names) or 'the package'}")
                caught += 1
            else:
                print(f"  MISSED   {name}  -- no test noticed")
                missed += 1
        else:
            if red:
                names = sorted(set(re.findall(r"--- FAIL: (\w+)", out)))
                print(f"  WRONG    {name}  -- a control went red ({', '.join(names)}): the suite is pinning the constant, not the behavior")
                wrong += 1
            else:
                print(f"  SURVIVES {name}  (control, as intended)")
                survived += 1

    print(f"\nCAUGHT {caught} / MISSED {missed} / ABORTED {aborted}"
          f"  |  controls SURVIVED {survived} / WRONG {wrong}")
    return 0 if (missed == 0 and aborted == 0 and wrong == 0) else 1


if __name__ == "__main__":
    sys.exit(main())
