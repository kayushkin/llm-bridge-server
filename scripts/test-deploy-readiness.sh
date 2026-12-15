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
systemctl() {
  if [[ "$1" == show ]]; then echo 123456; else [[ "$active" == true ]]; fi
}
sleep() { echo WAIT >> "$scratch/calls"; }
curl() {
  local method=GET output='' request=''
  while (($#)); do
    case "$1" in
      -X) method=$2; shift ;;
      -o) output=$2; shift ;;
      -d) request=$2; shift ;;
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
  if [[ "$method" == POST ]]; then
    printf '%s\n' "$request" > "$scratch/reason"
  fi
  if [[ "$method" != DELETE ]]; then printf '200'; fi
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

# A push while compiling must fail before the wait. A push after the
# build should not affect the staged units, commands or restart reason.
BUILD_DIR="$scratch/build"
REPO_DIR="$scratch/source"
vcs_revision=123456789abcdef
SOURCE_REVISIONS="$vcs_revision shared"
bridge_source_revisions() { echo "$current_revisions"; }
mkdir -p "$REPO_DIR/scripts"
for name in bridge-share-file bridge-button bridge-subscribe bridge-image bridge-ask-administrator; do
  echo 'echo original' > "$REPO_DIR/scripts/$name"
done
echo 'User=__USER__ Home=__HOME__' > "$REPO_DIR/$SERVICE"
echo 'MemoryHigh=__MEMORY_HIGH__' > "$REPO_DIR/$HOST_SERVICE"
current_revisions="$vcs_revision changed"
if bridge_stage_install_files 2>"$scratch/error"; then exit 1; fi
grep -q 'changed during the build' "$scratch/error"
current_revisions=$SOURCE_REVISIONS
bridge_stage_install_files
current_revisions='later changed'
mv "$REPO_DIR" "$scratch/old-source"
[[ "$(cat "$BUILD_DIR/$SERVICE")" == "User=$USER Home=$HOME" ]]
[[ "$(cat "$BUILD_DIR/$HOST_SERVICE")" == "MemoryHigh=123456" ]]
for name in bridge-share-file bridge-button bridge-subscribe bridge-image bridge-ask-administrator; do
  [[ "$(cat "$BUILD_DIR/commands/$name")" == 'echo original' ]]
done

busy='[{"session_id":"other","state":"working","display_name":"running"}]'
ready='[{"session_id":"my-session","state":"working"}]'
# An existing turn must finish before a drain. Another one slips in
# before the POST, so its messages are released before waiting again.
printf '%s\n' "$busy" "$ready" "$busy" "$ready" "$ready" > "$scratch/responses"
bridge_wait_for_restart
[[ "$DRAIN_STARTED" == 1 ]]
jq -e '.reason | startswith("deploy of 123456789 ")' "$scratch/reason" >/dev/null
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
