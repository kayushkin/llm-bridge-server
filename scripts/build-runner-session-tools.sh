#!/usr/bin/env bash
# Builds the bundle of session commands a runner machine unpacks, one per
# system, into the folder named as the only argument:
#
#   scripts/build-runner-session-tools.sh <folder>
#
# Each bundle is a gzipped tar of plain files at its top level, written as
# llm-bridge-session-tools-<os>-<arch>, the name GET /api/runner/binary serves
# for ?name=session-tools. scripts/runner-session-tools.txt lists what goes in.
# Every Go command must carry the commit it was built from: once a runner has
# it, the stamp is the only record of its source. Run scripts/build-ui.sh first:
# bridge-viewer embeds the viewer page that script writes.
set -euo pipefail

if [ $# -ne 1 ]; then
  echo "usage: $0 <folder>" >&2
  exit 2
fi
OUT_DIR="$1"
REPO_DIR="$(cd "$(dirname "$0")/.." && pwd)"
LIST="$REPO_DIR/scripts/runner-session-tools.txt"
TARGETS=("linux amd64" "linux arm64" "darwin amd64" "darwin arm64")

test -s "$REPO_DIR/ui/built/viewer/viewer.html" || {
  echo "ERROR: ui/built/viewer/viewer.html is missing; run scripts/build-ui.sh first" >&2
  exit 1
}

mkdir -p "$OUT_DIR"
STAGING="$(mktemp -d)"
trap 'rm -rf "$STAGING"' EXIT

entries=()
while IFS= read -r entry; do
  [ -e "$REPO_DIR/$entry" ] || { echo "ERROR: $LIST names $entry, which is not here" >&2; exit 1; }
  entries+=("$entry")
done < <(grep -v -e '^[[:space:]]*#' -e '^[[:space:]]*$' "$LIST")

cd "$REPO_DIR"
for target in "${TARGETS[@]}"; do
  read -r os arch <<< "$target"
  folder="$STAGING/$os-$arch"
  mkdir -p "$folder"
  names=()
  for entry in "${entries[@]}"; do
    name="$(basename "$entry")"
    case "$entry" in
      cmd/*)
        GOOS="$os" GOARCH="$arch" CGO_ENABLED=0 go build -o "$folder/$name" "./$entry"
        revision="$(go version -m "$folder/$name" | awk -F= '$1 ~ /[[:space:]]vcs\.revision$/ {print $2}')"
        if [ -z "$revision" ]; then
          echo "ERROR: $name for $os/$arch carries no vcs.revision; build from a real clone, not a worktree" >&2
          exit 1
        fi
        ;;
      scripts/*)
        bash -n "$entry"
        install -m 0755 "$entry" "$folder/$name"
        ;;
      *)
        echo "ERROR: $LIST names $entry, which is neither under cmd/ nor under scripts/" >&2
        exit 1
        ;;
    esac
    names+=("$name")
  done
  tar -czf "$OUT_DIR/llm-bridge-session-tools-$os-$arch" -C "$folder" "${names[@]}"
  echo "    llm-bridge-session-tools-$os-$arch: ${names[*]}"
done
