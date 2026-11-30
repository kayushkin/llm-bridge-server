#!/usr/bin/env bash
# Writes the three tokens to the unit's host-local secrets drop-in, once. It
# refuses to overwrite: new tokens would orphan Synapse's registration and the
# extension's token.txt.
set -euo pipefail
dropin="$HOME/.config/systemd/user/gmessages-web-bridge.service.d/secrets.conf"
if [ -e "$dropin" ]; then
  echo "$dropin already exists; not replacing it" >&2
  exit 1
fi
mkdir -p "$(dirname "$dropin")"
umask 077
{
  echo "[Service]"
  echo "Environment=GMESSAGES_WEB_BRIDGE_AS_TOKEN=$(openssl rand -hex 32)"
  echo "Environment=GMESSAGES_WEB_BRIDGE_HS_TOKEN=$(openssl rand -hex 32)"
  echo "Environment=GMESSAGES_WEB_BRIDGE_EXTENSION_TOKEN=$(openssl rand -hex 32)"
} > "$dropin"
chmod 600 "$dropin"
echo "wrote $dropin"
