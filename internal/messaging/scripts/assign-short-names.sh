#!/usr/bin/env bash
# Runs multichat's short-name pass once: POST /short-names/assign, which
# names every chat with no current name in short-name-store. The background
# work task chat_short_names runs it; pass --dry-run to see the proposals
# without writing. Names are permanent once written.
#
# Needs MULTICHAT_URL and LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN, which the task
# sets: MULTICHAT_URL is where llm-bridge-server serves multichat, with its
# prefix (the bridge's /messaging address), and the token is the task's own,
# an administrator's, since multichat's routes are operator routes. It reaches
# curl on stdin (-K -), never on a command line another process could read.
set -euo pipefail
: "${MULTICHAT_URL:?MULTICHAT_URL is not set}"
: "${LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN:?LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN is not set: the bridge answers 401 without it}"
query=""
case "${1:-}" in
  "") ;;
  --dry-run) query="?dry_run=true" ;;
  *) echo "usage: assign-short-names.sh [--dry-run]" >&2; exit 2 ;;
esac

# A run asks a model about 40 rooms at a time; the first run over every chat
# takes several minutes.
answer=$(printf 'header = "Authorization: Bearer %s"\n' "$LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN" |
  curl -sS -K - --max-time 1700 -X POST -w '\n%{http_code}' "$MULTICHAT_URL/short-names/assign$query")
status=${answer##*$'\n'}
body=${answer%$'\n'*}
jq '{dry_run, model_role, models_used, candidate_count, named_count, refused_count, skipped_count,
     server_short_names, named: [.named[]? | "\(.path) <- \(.room_name) (\(.platform), \(.message_count))"],
     refused: [.refused[]? | "\(.room_name) (\(.platform), \(.message_count)): \(.proposed_path) refused: \(.why)"]}' \
  <<<"$(jq '.result // .' <<<"$body")"
if [[ $status != 200 ]]; then
  echo "POST /short-names/assign answered $status: $(jq -r '.error // .' <<<"$body")" >&2
  exit 1
fi
