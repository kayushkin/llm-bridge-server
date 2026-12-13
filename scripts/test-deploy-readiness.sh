#!/usr/bin/env bash
# Exercise deploy decisions with a scripted server. No service or lock is touched.
set -euo pipefail
source "$(dirname "$0")/deploy-readiness.sh"
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
LAST_SUCCESS="$scratch/success"
SERVICE=test.service
HOST_SERVICE=test-host.service
SYSTEM_BIN="$scratch/bridge"
SOURCE_REVISIONS="server shared"
SERVICE_TOKEN=test
LLM_BRIDGE_SESSION_ID=my-session
DEPLOY_SKIP_IDLE_WAIT=""
DEPLOY_IDLE_WAIT_SECONDS=1200
DRAIN_STARTED=""
go() { echo " build vcs.revision=$installed"; }
systemctl() { [[ "$active" == true ]]; }
sleep() { echo WAIT >> "$scratch/calls"; }
curl() {
  local method=GET output=''
  while (($#)); do
    case "$1" in
      -X) method=$2; shift ;;
      -o) output=$2; shift ;;
    esac
    shift
  done
  echo "$method" >> "$scratch/calls"
  if [[ "$method" == GET ]]; then
    local sessions
    sessions=$(head -n 1 "$scratch/responses")
    sed -i '1d' "$scratch/responses"
    printf '{"busy_sessions":%s}\n' "$sessions" > "$output"
  fi
  printf '200'
}

installed=server
active=true
if bridge_already_installed; then exit 1; fi
echo "server shared" > "$LAST_SUCCESS"
bridge_already_installed
active=false
if bridge_already_installed; then exit 1; fi
active=true
installed=old
if bridge_already_installed; then exit 1; fi
installed=server
SOURCE_REVISIONS="server newer-shared"
if bridge_already_installed; then exit 1; fi

busy='[{"session_id":"other","state":"working","display_name":"running"}]'
ready='[{"session_id":"my-session","state":"working"}]'
# An existing turn must finish before a drain. Another one slips in
# before the POST, so its messages are released before waiting again.
printf '%s\n' "$busy" "$ready" "$busy" "$ready" "$ready" > "$scratch/responses"
bridge_wait_for_restart
[[ "$DRAIN_STARTED" == 1 ]]
diff -u <(printf '%s\n' GET WAIT GET POST GET DELETE WAIT GET POST GET) "$scratch/calls"

# A bounded wait still drains before stopping.
DRAIN_STARTED=""
DEPLOY_IDLE_WAIT_SECONDS=0
: > "$scratch/calls"
printf '%s\n' "$busy" "$busy" > "$scratch/responses"
bridge_wait_for_restart
[[ "$DRAIN_STARTED" == 1 ]]
diff -u <(printf '%s\n' GET POST GET) "$scratch/calls"
echo "Deploy readiness checks passed"
