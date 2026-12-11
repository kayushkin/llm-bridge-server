#!/usr/bin/env bash
# Starts the contact review agent job when people-store's review queue holds
# handles and no review session holds a claim. The background work task
# contact_review_trigger runs it, with LLM_BRIDGE_URL and
# LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN set to the server's address and the
# task's token:
#   contact-review-trigger.sh <agent job id>
# The scheduler is <bridge>/scheduler and people-store <bridge>/people, and
# every call carries the token as a bearer header.
# The queue (GET /reviews/pending) is the handles the operator talks with that
# nobody has reviewed; its activity comes from the hourly people-store
# multichat import.
set -euo pipefail
headers=$(mktemp)
trap 'rm -f "$headers"' EXIT
usage='usage: contact-review-trigger.sh <agent job id>'
agent_job_id=${1:?$usage}
(( $# == 1 )) || { echo "$usage" >&2; exit 2; }
: "${LLM_BRIDGE_URL:?LLM_BRIDGE_URL is not set: where llm-bridge-server answers}"
: "${LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN:?LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN is not set: the bridge answers 401 without it}"
scheduler_url=${LLM_BRIDGE_URL%/}/scheduler
people_store_url=${LLM_BRIDGE_URL%/}/people
# A header file (mktemp makes it mode 600), so the token is never on a command line.
printf 'Authorization: Bearer %s\n' "$LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN" > "$headers"

queue=$(curl -sfS -H @"$headers" "$people_store_url/reviews/pending?limit=1")
waiting=$(jq -er .total <<<"$queue")
claims=$(jq -er .active_claims <<<"$queue")
if (( waiting == 0 )); then
  echo "nobody waiting for review"
  exit 0
fi
if (( claims > 0 )); then
  echo "$waiting waiting; a review session holds $claims claims"
  exit 0
fi
# A session takes a minute or two to claim its batch; don't start a second one meanwhile.
last_started=$(curl -sfS -H @"$headers" "$scheduler_url/api/jobs/$agent_job_id/runs" | jq -r '.[0].started_at // empty')
if [[ -n $last_started ]] && (( $(date +%s) - $(date -d "$last_started" +%s) < 900 )); then
  echo "$waiting waiting; job $agent_job_id started at $last_started and may not have claimed yet"
  exit 0
fi
curl -sfS -H @"$headers" -X POST "$scheduler_url/api/jobs/$agent_job_id/run" >/dev/null
echo "$waiting waiting; started job $agent_job_id"
