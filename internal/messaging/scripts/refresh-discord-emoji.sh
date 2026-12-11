#!/usr/bin/env bash
# Refreshes multichat's catalog of Discord custom emoji once: POST
# /emoji/discord/refresh, which lists each bridged server's custom emoji from
# Discord and replaces the catalog. The background work task
# discord_emoji_refresh runs it. It prints how many custom emoji the catalog
# holds and how each server's refresh went, and exits non-zero when any call
# fails, so the run shows the failure.
#
# Needs MULTICHAT_URL and LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN, which the task
# sets: MULTICHAT_URL is where llm-bridge-server serves multichat, with its
# prefix (the bridge's /messaging address), and the token is the task's own,
# an administrator's, since multichat's routes are operator routes. It reaches
# curl on stdin (-K -), never on a command line another process could read.
set -euo pipefail
: "${MULTICHAT_URL:?MULTICHAT_URL is not set}"
: "${LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN:?LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN is not set: the bridge answers 401 without it}"
if [ $# -ne 0 ]; then
  echo "usage: refresh-discord-emoji.sh" >&2
  exit 2
fi

answer=$(printf 'header = "Authorization: Bearer %s"\n' "$LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN" |
  curl -sS -K - --max-time 240 -X POST -w '\n%{http_code}' "$MULTICHAT_URL/emoji/discord/refresh")
status=${answer##*$'\n'}
body=${answer%$'\n'*}
if [[ $status != 200 ]]; then
  echo "POST /emoji/discord/refresh answered $status: $body" >&2
  exit 1
fi
jq -c '{custom_emoji: (.discord_custom_emoji | length), refreshes: .discord_refreshes}' <<<"$body"
