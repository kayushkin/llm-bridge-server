#!/usr/bin/env bash
# Lints the Go lines changed since a base commit with .golangci.yml, and fails
# on any finding in them. Old code is not held to the rules until someone
# changes it.
#
#   scripts/lint.sh            lines changed since the merge base with origin/main
#                              (run on your branch before you merge it)
#   scripts/lint.sh <commit>   lines changed since <commit> (deploy.sh passes the
#                              revision installed now)
#
# It installs the pinned golangci-lint into ~/.cache on first use.
set -euo pipefail

golangci_lint_version="v2.15.0"
repo_dir="$(cd "$(dirname "$0")/.." && pwd)"
tool_dir="$HOME/.cache/llm-bridge-server-tools/golangci-lint-$golangci_lint_version"
golangci_lint="$tool_dir/golangci-lint"

if [ ! -x "$golangci_lint" ]; then
  echo "==> Installing golangci-lint $golangci_lint_version into $tool_dir" >&2
  GOBIN="$tool_dir" go install "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$golangci_lint_version"
fi

cd "$repo_dir"
if [ "$#" -gt 1 ]; then
  echo "usage: scripts/lint.sh [base-commit]" >&2
  exit 2
fi
if [ "$#" -eq 1 ]; then
  base="$1"
else
  base="$(git merge-base HEAD origin/main)"
fi
git rev-parse --verify --quiet "$base^{commit}" >/dev/null || {
  echo "scripts/lint.sh: $base is not a commit in this repository" >&2
  exit 2
}

echo "==> golangci-lint on the lines changed since $(git rev-parse --short "$base")" >&2
# --allow-serial-runners waits for another run (another agent, a deploy)
# instead of failing on its lock.
"$golangci_lint" run --allow-serial-runners --new-from-rev="$base" ./...
