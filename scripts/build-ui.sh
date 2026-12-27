#!/usr/bin/env bash
# Build the front end that llm-bridge-server serves at /ui/, into ui/built/app,
# where the ui package embeds it at the next `go build`.
#
# Run this before building the server. A server compiled without it answers
# /ui/ with 503 user_interface_not_built, and a bridge-viewer compiled without
# it cannot build a page.
#
# bridge-ui reads each store's generated types from internal/<store>/ts in this
# repository, and llm-bridge's from the sibling checkout ../llm-bridge/ts, which
# scripts/bootstrap.sh clones.
set -euo pipefail

REPO_DIR="$(cd "$(dirname "$0")/.." && pwd)"

echo "==> Building chat-core..."
cd "$REPO_DIR/ui/chat-core"
npm ci --no-audit --no-fund

echo "==> Building bridge-ui for /ui/..."
cd "$REPO_DIR/ui/bridge-ui"
npm ci --no-audit --no-fund
npm run build:served-by-the-bridge

test -s "$REPO_DIR/ui/built/app/index.html" || {
  echo "ERROR: the build left no ui/built/app/index.html" >&2
  exit 1
}
# The page cmd/bridge-viewer fills with a session's models and drawings, embedded in
# that command the same way.
echo "==> Building the 3D viewer page..."
node scripts/build-viewer-page.mjs "$REPO_DIR/ui/built/viewer/viewer.html"
echo "==> Front end built: $(find "$REPO_DIR/ui/built/app" -type f | wc -l) files in ui/built/app"
