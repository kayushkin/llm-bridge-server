#!/usr/bin/env bash
set -euo pipefail

# One shared gate decides whether this tree may be deployed. It lives in
# healthcheck/scripts/deploy-gate.sh. Do not inline or copy it.
( cd "$(dirname "$0")" && "$HOME/bin/deploy-gate" check )

REPO_DIR="$(cd "$(dirname "$0")" && pwd)"
BIN_DIR="$HOME/bin"
SERVICE="gmessages-web-bridge.service"
BINARY="gmessages-web-bridge"
UNIT_DEST="$HOME/.config/systemd/user/$SERVICE"
SECRETS_DROPIN="$HOME/.config/systemd/user/$SERVICE.d/secrets.conf"

cd "$REPO_DIR"
export PATH="$HOME/.local/share/mise/shims:$PATH"
export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"
export DBUS_SESSION_BUS_ADDRESS="${DBUS_SESSION_BUS_ADDRESS:-unix:path=${XDG_RUNTIME_DIR}/bus}"

if [ ! -e "$SECRETS_DROPIN" ]; then
  echo "ERROR: $SECRETS_DROPIN is missing. Run scripts/make-secrets.sh once, then scripts/install-synapse-registration.sh." >&2
  exit 1
fi

echo "==> Testing..."
go test ./...
node --check extension/content.js
node --check extension/background.js

echo "==> Building $BINARY..."
go build -o "$BINARY" ./cmd/gmessages-web-bridge

# go build writes no vcs.revision from a worktree and does not fail, so refuse
# a binary nothing can tie to a commit before the live one is stopped.
echo "==> Checking provenance..."
vcs_revision="$(go version -m "$BINARY" | awk -F= '$1 ~ /[[:space:]]vcs\.revision$/ {print $2}')"
if [ -z "$vcs_revision" ]; then
  echo "REFUSING TO INSTALL: the binary carries no vcs.revision. Build from the main clone." >&2
  exit 1
fi
echo "    vcs.revision=$vcs_revision"

echo "==> Installing unit and binary..."
mkdir -p "$(dirname "$UNIT_DEST")" "$BIN_DIR"
cp "$SERVICE" "$UNIT_DEST"
systemctl --user stop "$SERVICE" 2>/dev/null || true
cp "$BINARY" "$BIN_DIR/$BINARY"
systemctl --user daemon-reload
systemctl --user enable "$SERVICE" >/dev/null
systemctl --user start "$SERVICE"

echo "==> Verifying..."
sleep 2
if ! systemctl --user is-active --quiet "$SERVICE"; then
  echo "ERROR: $SERVICE failed to start" >&2
  journalctl --user -u "$SERVICE" -n 30 --no-pager >&2
  exit 1
fi
extension_address="$(sed -n 's/^Environment=GMESSAGES_WEB_BRIDGE_EXTENSION_ADDR=//p' "$SERVICE")"
curl -sfS "http://$extension_address/health" >/dev/null || { echo "ERROR: /health did not answer on $extension_address" >&2; exit 1; }
journalctl --user -u "$SERVICE" -n 5 --no-pager | grep -v '^--' || true

echo "==> Done."
( cd "$(dirname "$0")" && "$HOME/bin/deploy-gate" record )
