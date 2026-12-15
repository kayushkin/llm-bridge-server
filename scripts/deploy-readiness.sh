#!/usr/bin/env bash
# Sourced by deploy.sh after the detached deploy has the exclusive lock and
# has passed the shared deploy gate.
bridge_source_revisions() {
  local server shared
  server=$(git -C "$REPO_DIR" rev-parse HEAD) || return 1
  shared=$(git -C "$REPO_DIR/../llm-bridge" rev-parse HEAD) || return 1
  printf '%s %s\n' "$server" "$shared"
}

# The wait can be much longer than the build. Take every remaining file
# from the selected revision before waiting, alongside the built programs.
# A newer push during the wait belongs to the next deploy.
bridge_stage_install_files() {
  local command memory_high
  memory_high=$(systemctl show -p MemoryHigh --value "$SERVICE")
  mkdir -p "$BUILD_DIR/commands"
  for command in bridge-share-file bridge-button bridge-subscribe bridge-image bridge-ask-administrator; do
    cp "$REPO_DIR/scripts/$command" "$BUILD_DIR/commands/$command"
    bash -n "$BUILD_DIR/commands/$command"
  done
  sed -e "s|__USER__|$USER|g" -e "s|__HOME__|$HOME|g" \
    "$REPO_DIR/$SERVICE" > "$BUILD_DIR/$SERVICE"
  sed -e "s|__USER__|$USER|g" -e "s|__MEMORY_HIGH__|$memory_high|g" \
    "$REPO_DIR/$HOST_SERVICE" > "$BUILD_DIR/$HOST_SERVICE"

  if [ "$(bridge_source_revisions)" != "$SOURCE_REVISIONS" ]; then
    echo "ERROR: source revisions changed during the build. The running service was not touched." >&2
    return 1
  fi
}

bridge_already_installed() {
  local revision
  [ -f "$LAST_SUCCESS" ] && [ "$(cat "$LAST_SUCCESS")" = "$SOURCE_REVISIONS" ] || return 1
  revision=$(go version -m "$SYSTEM_BIN" | awk -F= '$1 ~ /[[:space:]]vcs\.revision$/ {print $2}') || return 1
  [ "$revision" = "${SOURCE_REVISIONS%% *}" ] &&
    systemctl is-active --quiet "$SERVICE" && systemctl is-active --quiet "$HOST_SERVICE"
}

# Leave sends and answers flowing throughout the wait. Start the drain only
# for the final cutover and check again with it in place.
bridge_wait_for_restart() {
  local IDLE_WAIT_SECONDS WAIT_STARTED LAST_WAITING_ON DRAIN_ASKED READINESS_BODY READINESS_STATUS WAITING_ON elapsed DRAIN_BODY DRAIN_STATUS
  IDLE_WAIT_SECONDS="${DEPLOY_IDLE_WAIT_SECONDS:-1200}"
  echo "==> Waiting for sessions to finish their work (at most ${IDLE_WAIT_SECONDS}s)..."
  if [ -n "${DEPLOY_SKIP_IDLE_WAIT:-}" ]; then
    echo "    skipped: DEPLOY_SKIP_IDLE_WAIT=$DEPLOY_SKIP_IDLE_WAIT"
  else
    WAIT_STARTED=$(date +%s)
    LAST_WAITING_ON=""
    DRAIN_ASKED=""
    while :; do
      READINESS_BODY=$(mktemp)
      READINESS_STATUS=$(curl -sS -o "$READINESS_BODY" -w '%{http_code}' \
        -H "X-LLM-Bridge-Service-Token: $SERVICE_TOKEN" http://localhost:8160/restart-readiness 2>/dev/null) || READINESS_STATUS="unreachable"
      if [ "$READINESS_STATUS" = "unreachable" ] || [ "$READINESS_STATUS" = "000" ]; then
        echo "    $SERVICE is not answering, so no session is running on it; not waiting"
        rm -f "$READINESS_BODY"; break
      fi
      if [ "$READINESS_STATUS" = "404" ]; then
        echo "    the running server has no /restart-readiness (it predates the idle wait); not waiting"
        rm -f "$READINESS_BODY"; break
      fi
      if [ "$READINESS_STATUS" != "200" ]; then
        echo "ERROR: /restart-readiness answered $READINESS_STATUS: $(head -c 500 "$READINESS_BODY"); the service was not touched"
        rm -f "$READINESS_BODY"; exit 1
      fi
      WAITING_ON=$(jq -r --arg own "${LLM_BRIDGE_SESSION_ID:-}" '.busy_sessions[] | select(.session_id != $own)
        | "      \(.session_id) \(.state) \(.display_name)" + ([.background_tasks[]? | "\n        - \(.description) (\(.task_type), task \(.task_id))"] | join(""))' "$READINESS_BODY")
      rm -f "$READINESS_BODY"
      elapsed=$(( $(date +%s) - WAIT_STARTED ))
      if [ -z "$DRAIN_ASKED" ] && { [ -z "$WAITING_ON" ] || [ "$elapsed" -ge "$IDLE_WAIT_SECONDS" ]; }; then
        DRAIN_ASKED=1
        DRAIN_BODY=$(jq -n --argjson seconds 600 \
          --arg reason "deploy of ${vcs_revision:0:9} started by ${LLM_BRIDGE_SESSION_ID:-a shell}" \
          '{maximum_seconds: $seconds, reason: $reason}')
        DRAIN_STATUS=$(curl -sS -o /dev/null -w '%{http_code}' -X POST -H "X-LLM-Bridge-Service-Token: $SERVICE_TOKEN" \
          -H 'Content-Type: application/json' -d "$DRAIN_BODY" http://localhost:8160/restart-drain)
        case "$DRAIN_STATUS" in
          200) DRAIN_STARTED=1; echo "    holding new turns for the restart"; continue ;;
          404|405) echo "    the running server cannot hold new turns (it predates the drain); new turns may still start" ;;
          *) echo "ERROR: POST /restart-drain answered $DRAIN_STATUS; the service was not touched"; exit 1 ;;
        esac
      fi
      if [ -z "$WAITING_ON" ]; then
        echo "    no running work needs to stop after $(( $(date +%s) - WAIT_STARTED ))s"
        break
      fi
      if [ "$WAITING_ON" != "$LAST_WAITING_ON" ]; then
        echo "    waiting on, after $(( $(date +%s) - WAIT_STARTED ))s:"
        echo "$WAITING_ON"
        LAST_WAITING_ON="$WAITING_ON"
      fi
      if [ $(( $(date +%s) - WAIT_STARTED )) -ge "$IDLE_WAIT_SECONDS" ]; then
        echo "    WARNING: still busy after ${IDLE_WAIT_SECONDS}s; restarting anyway, and the sessions above get the restart report"
        break
      fi
      # A new interruptible turn started between the readiness check and
      # the drain. Release its replies before waiting again.
      if [ -n "$DRAIN_STARTED" ]; then
        curl -fsS -o /dev/null -X DELETE -H "X-LLM-Bridge-Service-Token: $SERVICE_TOKEN" http://localhost:8160/restart-drain
        DRAIN_STARTED=""
        DRAIN_ASKED=""
      fi
      sleep 15
    done
  fi
}
