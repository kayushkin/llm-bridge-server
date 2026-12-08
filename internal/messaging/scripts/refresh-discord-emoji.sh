#!/usr/bin/env bash
# Refreshes multichat's catalog of Discord custom emoji once: POST
# /emoji/discord/refresh, which lists each bridged server's custom emoji from
# Discord and replaces the catalog. Run from a scheduler shell job. It prints
# how many custom emoji the catalog holds and how each server's refresh went,
# and exits non-zero when any call fails, so the job's run shows the failure.
#
# Needs MULTICHAT_URL, AUTH_STORE_URL and AUTH_STORE_TOKEN, as
# assign-short-names.sh does. MULTICHAT_URL is where llm-bridge-server serves
# multichat, with its prefix (the bridge's /messaging address), and the bearer
# is resolved from auth-store provider "multichat" on each run: a bridge
# credential of an administrator. Both tokens reach curl on stdin (-K -),
# never on a command line another process could read.
set -euo pipefail
: "${MULTICHAT_URL:?MULTICHAT_URL is not set}"
: "${AUTH_STORE_URL:?AUTH_STORE_URL is not set}"
: "${AUTH_STORE_TOKEN:?AUTH_STORE_TOKEN is not set}"
if [ $# -ne 0 ]; then
  echo "usage: refresh-discord-emoji.sh" >&2
  exit 2
fi

resolved=$(printf 'header = "Authorization: Bearer %s"\n' "$AUTH_STORE_TOKEN" |
  curl -sfS -K - -H 'X-Auth-App: multichat-emoji-refresh' -H 'X-Auth-Reason: refresh the Discord emoji catalog' \
    "$AUTH_STORE_URL/api/resolve/multichat")
multichat_token=$(jq -er 'select(.auth_type == "api_key") | .api_key' <<<"$resolved")

answer=$(printf 'header = "Authorization: Bearer %s"\n' "$multichat_token" |
  curl -sS -K - --max-time 240 -X POST -w '\n%{http_code}' "$MULTICHAT_URL/emoji/discord/refresh")
status=${answer##*$'\n'}
body=${answer%$'\n'*}
if [[ $status != 200 ]]; then
  echo "POST /emoji/discord/refresh answered $status: $body" >&2
  exit 1
fi
jq -c '{custom_emoji: (.discord_custom_emoji | length), refreshes: .discord_refreshes}' <<<"$body"
