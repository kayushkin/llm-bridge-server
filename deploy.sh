#!/usr/bin/env bash
set -euo pipefail

# One deploy at a time. Two detached runs that overlap both stop the service,
# and on 2026-11-03 and again on 2026-11-04 the second one failed after its stop
# and left the bridge down for hours. The lock is taken before the gate check, so
# a run that waited checks the tree as it is when its turn comes. A run that
# cannot get the lock in two hours gives up before it touches anything.
if [ -n "${DEPLOY_DETACHED:-}" ]; then
  mkdir -p "$HOME/.cache"
  exec 9>>"$HOME/.cache/llm-bridge-deploy.lock"
  if ! flock -n 9; then
    echo "==> Another llm-bridge deploy is running; waiting for it to finish (at most 2h)..."
    if ! flock -w 7200 9; then
      echo "ERROR: another llm-bridge deploy still holds $HOME/.cache/llm-bridge-deploy.lock after 2h; the service was not touched"
      exit 1
    fi
  fi
fi

# One shared gate decides whether this tree may be deployed (main clone, default
# branch, clean, pushed, not behind, and the same for every tree the build reads).
# It lives in healthcheck/scripts/deploy-gate.sh. Do not inline or copy it.
( cd "$(dirname "$0")" && "$HOME/bin/deploy-gate" check )

# New Go code must lint clean before anything is built: scripts/lint.sh holds
# the lines changed since the revision installed now to .golangci.yml, and old
# code is held to it only once someone changes it. It runs before the detach,
# so a refusal prints in the deploying shell and the service is never touched.
# LINT_BASE=<commit> names the base by hand, for a binary with no vcs.revision.
if [ -z "${DEPLOY_DETACHED:-}" ]; then
  if [ -n "${LINT_BASE:-}" ]; then
    echo "==> Linting against LINT_BASE=$LINT_BASE, named by hand"
    lint_base="$LINT_BASE"
  else
    lint_base="$(go version -m /usr/local/bin/llm-bridge | awk -F= '$1 ~ /[[:space:]]vcs\.revision$/ {print $2}')"
    if [ -z "$lint_base" ]; then
      echo "REFUSING TO DEPLOY: /usr/local/bin/llm-bridge carries no vcs.revision, so new code has no base to be linted against." >&2
      echo "    Name the last deployed commit by hand: LINT_BASE=<commit> ./deploy.sh" >&2
      exit 1
    fi
  fi
  ( cd "$(dirname "$0")" && scripts/lint.sh "$lint_base" )
fi

# The deploy stops llm-bridge.service, and an agent that runs this from a bridge
# session is inside that service's cgroup, so the stop would kill the deploy
# with the agent. deploy-gate detach re-runs this script in a transient unit
# outside that cgroup and returns at once; when the deploy ends, pass or fail,
# it sends the outcome to the session that started it, which the restart may
# have left idle with nothing else to wake it.
if [ -z "${DEPLOY_DETACHED:-}" ]; then
  cd "$(dirname "$0")"
  exec "$HOME/bin/deploy-gate" detach "$HOME/.cache/llm-bridge-deploy.log" \
    --setenv AUTH_STORE_URL --setenv AUTH_STORE_TOKEN --setenv GOWORK \
    --setenv DEPLOY_IDLE_WAIT_SECONDS --setenv DEPLOY_SKIP_IDLE_WAIT \
    -- bash "$(pwd)/$(basename "$0")" "$@"
fi

REPO_DIR="$(cd "$(dirname "$0")" && pwd)"
BIN_NAME="llm-bridge"
SYSTEM_BIN="/usr/local/bin/$BIN_NAME"
SERVICE="llm-bridge.service"
DROPIN_DIR="/etc/systemd/system/$SERVICE.d"
DROPIN="$DROPIN_DIR/local.conf"
# Backups are timestamped and never overwritten. A fixed-filename backup is
# not a rollback point: verification necessarily runs *after* the new binary
# is installed, so a re-run of a failed deploy would copy the NEW binary over
# the backup and destroy the only good copy.
STAMP="$(date +%Y%m%dT%H%M%S)"
BACKUP_BIN="$SYSTEM_BIN.backup-$STAMP"
# Every binary this run builds goes in a folder of its own, never the repo root,
# so no other run can replace or delete one between the build and the install.
mkdir -p "$HOME/.cache"
BUILD_DIR="$(mktemp -d "$HOME/.cache/llm-bridge-build.XXXXXX")"
BACKUP_DROPIN=""
# file-store.conf gave an older server file-store's address and token (session
# files). file-store now runs in this server, and this binary refuses to start
# on LLMBRIDGE_FILE_STORE_URL, so the deploy removes the drop-in; a rollback
# puts back the one it backed up, which the older binary needs.
FILE_STORE_DROPIN="$DROPIN_DIR/file-store.conf"
BACKUP_FILE_STORE_DROPIN=""
# session-actions.conf gave an older server the scheduler's address for the
# scheduler job actions. The scheduler now runs in this server, and this binary
# refuses to start on LLMBRIDGE_SCHEDULER_URL, so the deploy removes the
# drop-in; a rollback puts back the one it backed up.
SESSION_ACTIONS_DROPIN="$DROPIN_DIR/session-actions.conf"
BACKUP_SESSION_ACTIONS_DROPIN=""
# reference-store.conf gave an older server reference-store's address for the
# /reference-store/ proxy. reference-store now runs in this server, and this
# binary refuses to start on LLMBRIDGE_REFERENCE_STORE_URL, so the deploy
# removes the drop-in; a rollback puts back the one it backed up.
REFERENCE_STORE_DROPIN="$DROPIN_DIR/reference-store.conf"
BACKUP_REFERENCE_STORE_DROPIN=""
# chat-links.conf gave an older binary multichat's address. multichat runs in
# this server now, and this binary refuses LLMBRIDGE_MULTICHAT_URL, so the
# deploy removes it; a rollback puts back the one it backed up.
CHAT_LINKS_DROPIN="$DROPIN_DIR/chat-links.conf"
BACKUP_CHAT_LINKS_DROPIN=""
# The job programs (scripts/job-programs.txt) go into ~/bin with the server,
# since each calls the server's routes. The ones they replace are kept here,
# and a rollback puts them back and removes any this run added.
# Both lists are copied into the build folder before anything is built, and
# the build and the install read only those copies: the clone can move to a
# newer commit while the deploy waits for sessions, and on 2026-12-08 the
# install read a list one program longer than the build had, and rolled back.
PROGRAMS_LIST="$BUILD_DIR/job-programs.txt"
cp "$REPO_DIR/scripts/job-programs.txt" "$PROGRAMS_LIST"
# The job scripts (scripts/job-scripts.txt) go into the same folder, copied
# from this commit, and are kept and put back the same way.
SCRIPTS_LIST="$BUILD_DIR/job-scripts.txt"
cp "$REPO_DIR/scripts/job-scripts.txt" "$SCRIPTS_LIST"
# The server's background work runs five of them from the folder its
# background_work.programs_directory setting names, whose default is this one
# (productiondefaults.JobProgramsDirectory); change both together.
PROGRAMS_DIR="$HOME/bin"
PROGRAMS_BACKUP_DIR="$HOME/.cache/llm-bridge-programs.backup-$STAMP"
PROGRAMS_INSTALLED=""

# rollback restores the binary and drop-in this run replaced, restarts, and
# confirms the service actually answers again. Called from the failure paths
# below, which are the only reason this deploy is safe to run against a
# gateway with live sessions on it.
rollback() {
  ROLLBACK_RAN=1
  echo "==> ROLLING BACK to $BACKUP_BIN"
  if [ ! -f "$BACKUP_BIN" ]; then
    echo "FATAL: no backup at $BACKUP_BIN — cannot roll back; service left down"
    return 1
  fi
  sudo systemctl stop "$SERVICE" 2>/dev/null || true
  sudo cp -p "$BACKUP_BIN" "$SYSTEM_BIN"
  if [ -n "$BACKUP_DROPIN" ] && [ -f "$BACKUP_DROPIN" ]; then
    sudo cp -p "$BACKUP_DROPIN" "$DROPIN"
  fi
  if [ -n "$BACKUP_FILE_STORE_DROPIN" ] && [ -f "$BACKUP_FILE_STORE_DROPIN" ]; then
    sudo cp -p "$BACKUP_FILE_STORE_DROPIN" "$FILE_STORE_DROPIN"
  else
    sudo rm -f "$FILE_STORE_DROPIN"
  fi
  if [ -n "$BACKUP_SESSION_ACTIONS_DROPIN" ] && [ -f "$BACKUP_SESSION_ACTIONS_DROPIN" ]; then
    sudo cp -p "$BACKUP_SESSION_ACTIONS_DROPIN" "$SESSION_ACTIONS_DROPIN"
  else
    sudo rm -f "$SESSION_ACTIONS_DROPIN"
  fi
  if [ -n "$BACKUP_REFERENCE_STORE_DROPIN" ] && [ -f "$BACKUP_REFERENCE_STORE_DROPIN" ]; then
    sudo cp -p "$BACKUP_REFERENCE_STORE_DROPIN" "$REFERENCE_STORE_DROPIN"
  else
    sudo rm -f "$REFERENCE_STORE_DROPIN"
  fi
  if [ -n "$BACKUP_CHAT_LINKS_DROPIN" ] && [ -f "$BACKUP_CHAT_LINKS_DROPIN" ]; then
    sudo cp -p "$BACKUP_CHAT_LINKS_DROPIN" "$CHAT_LINKS_DROPIN"
  else
    sudo rm -f "$CHAT_LINKS_DROPIN"
  fi
  if [ -n "$PROGRAMS_INSTALLED" ]; then
    restore_programs
  fi
  sudo systemctl daemon-reload
  sudo systemctl start "$SERVICE"
  sleep 2
  # The restored binary may predate the gate, so /health is the check that is
  # true either way.
  if curl -fsS http://localhost:8160/health >/dev/null 2>&1; then
    echo "    rollback OK — previous binary is serving again"
  else
    echo "FATAL: rollback restarted the service but it is not answering on :8160"
  fi
  return 1
}

# job_programs prints the package folder of every job program, one a line.
job_programs() {
  grep -v -e '^[[:space:]]*#' -e '^[[:space:]]*$' "$PROGRAMS_LIST"
}

# job_scripts prints the path of every job script, one a line.
job_scripts() {
  grep -v -e '^[[:space:]]*#' -e '^[[:space:]]*$' "$SCRIPTS_LIST"
}

# restore_programs puts back each job program and job script this run
# replaced, and removes each it installed where there was none.
restore_programs() {
  local package name
  while IFS= read -r package; do
    name="$(basename "$package")"
    if [ -f "$PROGRAMS_BACKUP_DIR/$name" ]; then
      install -m 755 "$PROGRAMS_BACKUP_DIR/$name" "$PROGRAMS_DIR/$name"
    else
      rm -f "$PROGRAMS_DIR/$name"
    fi
  done < <(job_programs; job_scripts)
  echo "    job programs and scripts put back from $PROGRAMS_BACKUP_DIR"
}

# on_exit runs however the script ends. A step that failed after the stop used to
# end the run with the service stopped and nothing to start it again; now any
# exit after the stop that did not reach "Done" and did not already roll back
# rolls back. Before the stop, it only ends the drain (the server then sends the
# turns it held). It always removes this run's build folder.
SERVICE_STOPPED=""
DEPLOY_FINISHED=""
ROLLBACK_RAN=""
DRAIN_STARTED=""
SERVICE_TOKEN=""
on_exit() {
  local status=$?
  set +e
  if [ -n "$DRAIN_STARTED" ] && [ -z "$SERVICE_STOPPED" ]; then
    echo "    the deploy ended before the stop; the server stops holding new turns and sends what it held"
    curl -sS -o /dev/null -X DELETE -H "X-LLM-Bridge-Service-Token: $SERVICE_TOKEN" http://localhost:8160/restart-drain
  fi
  if [ -n "$SERVICE_STOPPED" ] && [ -z "$DEPLOY_FINISHED" ] && [ -z "$ROLLBACK_RAN" ]; then
    echo "ERROR: the deploy failed (exit $status) after $SERVICE was stopped"
    rollback
  fi
  rm -rf "$BUILD_DIR"
  exit "$status"
}
trap on_exit EXIT
# bash runs the EXIT trap on a signal only when the signal itself is trapped, so
# a deploy unit stopped mid-run (SIGTERM) still rolls back.
trap 'exit 143' TERM
trap 'exit 130' INT
trap 'exit 129' HUP

cd "$REPO_DIR"

# Add go to PATH if managed by mise
export PATH="$HOME/.local/share/mise/shims:$PATH"

echo "==> Building $BIN_NAME..."
# GOWORK is passed through from the caller's environment. go.mod replaces the
# sibling modules (../llm-bridge and the rest) with their checkouts, and a
# sibling checked out on somebody's branch can fail this build through no
# fault of this repo. A go.work that points the replace at a clean worktree
# is the way to build past that without touching their checkout.
if [ -n "${GOWORK:-}" ]; then
  echo "    building with GOWORK=$GOWORK"
fi
# The front end the server serves at /ui/ is embedded at compile time, so it
# is built first; a server compiled without it answers /ui/ with 503. A failed
# front-end build stops the deploy here, before anything is touched.
echo "==> Building the front end..."
"$REPO_DIR/scripts/build-ui.sh"
go build -o "$BUILD_DIR/$BIN_NAME" ./cmd/llm-bridge-server
# bridge-mcp: the MCP server tool-store offers sessions, built beside the
# server so a refused build stops the deploy before anything is touched.
go build -o "$BUILD_DIR/bridge-mcp" ./cmd/bridge-mcp
# bridge-agent: how an agent starts a delegate. It signs in with the calling
# session's posting token, so a copy older than the server's delegate routes
# cannot start anything; build it with the server it talks to.
go build -o "$BUILD_DIR/bridge-agent" ./cmd/bridge-agent
# bridge-sessions: how an agent finds and reads past sessions on this server,
# read-only, with the same posting token.
go build -o "$BUILD_DIR/bridge-sessions" ./cmd/bridge-sessions
# bridge-peer: how an agent sends a connected server a request or a notice,
# and reads this server's messages to and from connected servers.
go build -o "$BUILD_DIR/bridge-peer" ./cmd/bridge-peer
# The same commands for sessions on runner machines, one bundle per system
# (scripts/runner-session-tools.txt), published beside the runner binaries
# once the service is back, below.
echo "==> Building the session commands for runner machines..."
"$REPO_DIR/scripts/build-runner-session-tools.sh" "$BUILD_DIR/runner-session-tools"
# The job programs, from the same commit as the server whose routes they call.
# One go build for all of them, which builds in parallel and writes each
# under its folder's last name.
mkdir -p "$BUILD_DIR/programs"
PROGRAM_PACKAGES=()
while IFS= read -r package; do
  [ -d "$REPO_DIR/$package" ] || { echo "ERROR: $PROGRAMS_LIST names $package, which is not a folder here; the service was not touched"; exit 1; }
  PROGRAM_PACKAGES+=("./$package")
done < <(job_programs)
go build -o "$BUILD_DIR/programs/" "${PROGRAM_PACKAGES[@]}"
# The job scripts are copied, not built; a missing one or a syntax error stops
# the deploy here, before anything is touched. A Python script is parsed as
# Python, without writing a bytecode cache; any other as bash.
while IFS= read -r script; do
  [ -f "$REPO_DIR/$script" ] || { echo "ERROR: $SCRIPTS_LIST names $script, which is not a file here; the service was not touched"; exit 1; }
  case "$script" in
    *.py) python3 -I -c 'import ast, sys; ast.parse(open(sys.argv[1]).read(), sys.argv[1])' "$REPO_DIR/$script" ;;
    *) bash -n "$REPO_DIR/$script" ;;
  esac || { echo "ERROR: $script does not parse; the service was not touched"; exit 1; }
  cp "$REPO_DIR/$script" "$BUILD_DIR/programs/$(basename "$script")"
done < <(job_scripts)
echo "    built: $(ls -lh "$BUILD_DIR/$BIN_NAME" | awk '{print $5}'), and $(find "$BUILD_DIR/programs" -type f | wc -l) job programs"

# Checked before the backup, and so before the stop and the install: an unidentifiable
# binary compiles perfectly and reads clean in the log, so going any further would take
# the gateway down for a binary that cannot be traced to a commit. Refusing here leaves
# the running service untouched and needs no rollback.
echo "==> Checking provenance..."
buildinfo="$(go version -m "$BUILD_DIR/$BIN_NAME")"
vcs_revision="$(printf '%s\n' "$buildinfo" | awk -F= '$1 ~ /[[:space:]]vcs\.revision$/ {print $2}')"
vcs_modified="$(printf '%s\n' "$buildinfo" | awk -F= '$1 ~ /[[:space:]]vcs\.modified$/ {print $2}')"
if [ -z "$vcs_revision" ]; then
  echo "    REFUSING TO INSTALL: this binary carries no vcs.revision, so nothing can tie" >&2
  echo "    it back to a commit. 'go build' writes no VCS stamp when it cannot find a .git" >&2
  echo "    DIRECTORY, and it does not fail when that happens -- not even with -buildvcs=true." >&2
  echo "    The usual cause is building from a git worktree, whose .git is a pointer file." >&2
  echo "    Build from a real clone or checkout instead. The service was not touched." >&2
  exit 1
fi
echo "    vcs.revision=$vcs_revision"
if [ "$vcs_modified" = "true" ]; then
  echo "    WARNING: built from a DIRTY tree (vcs.modified=true). $vcs_revision names the" >&2
  echo "    commit this binary was built NEAR, not the source it was built FROM, and that" >&2
  echo "    source is not recoverable from any commit. Commit first for a reproducible build." >&2
fi

echo "==> Backing up the binary and drop-in currently serving..."
if [ -f "$SYSTEM_BIN" ]; then
  sudo cp -p "$SYSTEM_BIN" "$BACKUP_BIN"
  echo "    binary  -> $BACKUP_BIN"
else
  echo "    no existing binary at $SYSTEM_BIN (first install) — rollback unavailable"
fi
if [ -f "$DROPIN" ]; then
  BACKUP_DROPIN="$DROPIN.backup-$STAMP"
  sudo cp -p "$DROPIN" "$BACKUP_DROPIN"
  echo "    drop-in -> $BACKUP_DROPIN"
fi
if [ -f "$FILE_STORE_DROPIN" ]; then
  BACKUP_FILE_STORE_DROPIN="$FILE_STORE_DROPIN.backup-$STAMP"
  sudo cp -p "$FILE_STORE_DROPIN" "$BACKUP_FILE_STORE_DROPIN"
  echo "    file-store drop-in -> $BACKUP_FILE_STORE_DROPIN"
fi
if [ -f "$REFERENCE_STORE_DROPIN" ]; then
  BACKUP_REFERENCE_STORE_DROPIN="$REFERENCE_STORE_DROPIN.backup-$STAMP"
  sudo cp -p "$REFERENCE_STORE_DROPIN" "$BACKUP_REFERENCE_STORE_DROPIN"
  echo "    reference-store drop-in -> $BACKUP_REFERENCE_STORE_DROPIN"
fi
if [ -f "$SESSION_ACTIONS_DROPIN" ]; then
  BACKUP_SESSION_ACTIONS_DROPIN="$SESSION_ACTIONS_DROPIN.backup-$STAMP"
  sudo cp -p "$SESSION_ACTIONS_DROPIN" "$BACKUP_SESSION_ACTIONS_DROPIN"
  echo "    session-actions drop-in -> $BACKUP_SESSION_ACTIONS_DROPIN"
fi
if [ -f "$CHAT_LINKS_DROPIN" ]; then
  BACKUP_CHAT_LINKS_DROPIN="$CHAT_LINKS_DROPIN.backup-$STAMP"
  sudo cp -p "$CHAT_LINKS_DROPIN" "$BACKUP_CHAT_LINKS_DROPIN"
  echo "    chat-links drop-in -> $BACKUP_CHAT_LINKS_DROPIN"
fi

# Every route but /health is gated. The idle wait below and the readiness poll
# after the start read the service token the unit carries, from the same
# host-local file, so both checks exercise the real credential.
TOKEN_FILE="${LLM_BRIDGE_TOKEN_FILE:-/home/kayushkincom/.config/principal-gating-tokens.env}"
SERVICE_TOKEN="${LLMBRIDGE_SERVICE_TOKEN:-}"
if [ -z "$SERVICE_TOKEN" ] && [ -r "$TOKEN_FILE" ]; then
  SERVICE_TOKEN="$(sed -n 's/^LLMBRIDGE_SERVICE_TOKEN=//p' "$TOKEN_FILE" | head -1)"
fi
if [ -z "$SERVICE_TOKEN" ]; then
  echo "ERROR: no LLMBRIDGE_SERVICE_TOKEN (looked in the environment and $TOKEN_FILE); the service was not touched"
  exit 1
fi

# Wait for work to finish before the stop kills it. GET /restart-readiness names
# every session with a turn in progress or background agents running and a live
# harness process. The session that started this deploy is left out: its turn
# ends as soon as deploy.sh returns, and deploy-gate's report wakes it after.
# DEPLOY_IDLE_WAIT_SECONDS (default 1200) caps the wait; past it the deploy goes
# ahead, and each session it cut off gets the bridge's restart report.
# DEPLOY_SKIP_IDLE_WAIT="why" skips the wait, for an emergency; the log keeps why.
IDLE_WAIT_SECONDS="${DEPLOY_IDLE_WAIT_SECONDS:-1200}"
echo "==> Waiting for sessions to finish their work (at most ${IDLE_WAIT_SECONDS}s)..."
if [ -n "${DEPLOY_SKIP_IDLE_WAIT:-}" ]; then
  echo "    skipped: DEPLOY_SKIP_IDLE_WAIT=$DEPLOY_SKIP_IDLE_WAIT"
else
  WAIT_STARTED=$(date +%s)
  LAST_WAITING_ON=""
  DRAIN_ASKED=""
  # While it waits, the server holds every new turn instead of starting it, so
  # the work running can finish (POST /restart-drain). A held message is sent
  # by the restarted server, or by this one at once if the deploy stops before
  # the service does: on_exit ends the drain. The drain's own limit
  # outlasts the wait, so a deploy killed outright still frees what it held.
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
    if [ -z "$DRAIN_ASKED" ]; then
      DRAIN_ASKED=1
      DRAIN_BODY=$(jq -n --argjson seconds "$(( IDLE_WAIT_SECONDS + 600 ))" \
        --arg reason "deploy of $(git rev-parse --short HEAD) started by ${LLM_BRIDGE_SESSION_ID:-a shell}" \
        '{maximum_seconds: $seconds, reason: $reason}')
      DRAIN_STATUS=$(curl -sS -o /dev/null -w '%{http_code}' -X POST -H "X-LLM-Bridge-Service-Token: $SERVICE_TOKEN" \
        -H 'Content-Type: application/json' -d "$DRAIN_BODY" http://localhost:8160/restart-drain)
      case "$DRAIN_STATUS" in
        200) DRAIN_STARTED=1; echo "    the server now holds new turns until the restart" ;;
        404|405) echo "    the running server cannot hold new turns (it predates the drain); new turns may still start" ;;
        *) echo "ERROR: POST /restart-drain answered $DRAIN_STATUS; the service was not touched"; rm -f "$READINESS_BODY"; exit 1 ;;
      esac
    fi
    WAITING_ON=$(jq -r --arg own "${LLM_BRIDGE_SESSION_ID:-}" '.busy_sessions[] | select(.session_id != $own)
      | "      \(.session_id) \(.state) \(.display_name)" + ([.background_tasks[]? | "\n        - \(.description) (\(.task_type), task \(.task_id))"] | join(""))' "$READINESS_BODY")
    rm -f "$READINESS_BODY"
    if [ -z "$WAITING_ON" ]; then
      echo "    no session is mid-work after $(( $(date +%s) - WAIT_STARTED ))s"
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
    sleep 15
  done
fi

echo "==> Stopping $SERVICE..."
SERVICE_STOPPED=1
sudo systemctl stop "$SERVICE" 2>/dev/null || true
sleep 1

echo "==> Installing binary to $SYSTEM_BIN..."
sudo cp "$BUILD_DIR/$BIN_NAME" "$SYSTEM_BIN"

echo "==> Installing bridge-share-file..."
# How an agent shows the user a file: it uploads into the agent's own session
# with the token every harness child is given. On PATH for every child because
# the unit's PATH is the deploying user's, which holds ~/bin.
install -m 755 "$REPO_DIR/scripts/bridge-share-file" "$HOME/bin/bridge-share-file"

echo "==> Installing bridge-button..."
# How an agent puts a button in the chat, with the same token.
install -m 755 "$REPO_DIR/scripts/bridge-button" "$HOME/bin/bridge-button"

echo "==> Installing bridge-subscribe..."
# How an agent waits for a message on the incoming messages feed, with the
# same token.
install -m 755 "$REPO_DIR/scripts/bridge-subscribe" "$HOME/bin/bridge-subscribe"

echo "==> Installing bridge-image..."
# How an agent makes images from a shell and shows them in the chat.
install -m 755 "$REPO_DIR/scripts/bridge-image" "$HOME/bin/bridge-image"

echo "==> Installing bridge-mcp..."
# The same routes as MCP tools (generate_image, share_file, offer_button), for a
# session tool-store offers the "bridge" tool to. install writes a new file, so
# a session's running copy keeps the binary it loaded.
install -m 755 "$BUILD_DIR/bridge-mcp" "$HOME/bin/bridge-mcp"

echo "==> Installing bridge-agent..."
install -m 755 "$BUILD_DIR/bridge-agent" "$HOME/bin/bridge-agent"

echo "==> Installing bridge-sessions..."
install -m 755 "$BUILD_DIR/bridge-sessions" "$HOME/bin/bridge-sessions"

echo "==> Installing bridge-peer..."
install -m 755 "$BUILD_DIR/bridge-peer" "$HOME/bin/bridge-peer"

echo "==> Installing the job programs into $PROGRAMS_DIR..."
# Kept first, so a rollback can put each back. install writes a new file, so a
# job running the old one keeps the binary it loaded.
mkdir -p "$PROGRAMS_BACKUP_DIR" "$PROGRAMS_DIR"
while IFS= read -r package; do
  name="$(basename "$package")"
  if [ -f "$PROGRAMS_DIR/$name" ]; then cp -p "$PROGRAMS_DIR/$name" "$PROGRAMS_BACKUP_DIR/$name"; fi
done < <(job_programs; job_scripts)
PROGRAMS_INSTALLED=1
while IFS= read -r package; do
  install -m 755 "$BUILD_DIR/programs/$(basename "$package")" "$PROGRAMS_DIR/$(basename "$package")"
done < <(job_programs; job_scripts)
echo "    $(job_programs | wc -l) programs and $(job_scripts | wc -l) scripts installed; the ones replaced are in $PROGRAMS_BACKUP_DIR"

echo "==> Installing service file..."
# The committed unit file uses __USER__ / __HOME__ placeholders so the repo
# stays portable. Expand them for the local machine before installing.
TMP_SVC=$(mktemp)
sed -e "s|__USER__|$USER|g" -e "s|__HOME__|$HOME|g" \
    "$REPO_DIR/llm-bridge.service" > "$TMP_SVC"
sudo cp "$TMP_SVC" /etc/systemd/system/"$SERVICE"
rm -f "$TMP_SVC"

echo "==> Installing host-local drop-in..."
# The committed unit intentionally has no Environment=PATH/HOME so it stays
# portable. Inject the deploying user's live PATH and HOME via a drop-in so
# the service can exec tools managed by the local toolchain (e.g. mise shims
# for `claude`, `node`). Without this systemd uses its default PATH and
# harness spawning fails with "executable file not found".
sudo mkdir -p "$DROPIN_DIR"
DEPLOY_PATH=$(echo "$PATH" | tr ':' '\n' | awk '!seen[$0]++' | paste -sd:)
DEPLOY_AUTH_STORE_URL="${AUTH_STORE_URL:-http://127.0.0.1:8303}"
DEPLOY_AUTH_STORE_TOKEN="${AUTH_STORE_TOKEN:-}"
if [ -z "$DEPLOY_AUTH_STORE_TOKEN" ]; then
  # Writing an empty token here would silently de-auth the service against
  # auth-store, and every harness spawn resolves its credential through it.
  # If the drop-in we are about to replace already carries a token, this
  # deploy is a downgrade, not a config change — refuse rather than warn.
  if [ -n "$BACKUP_DROPIN" ] && sudo grep -q '^Environment=AUTH_STORE_TOKEN=.\+$' "$BACKUP_DROPIN"; then
    echo "ERROR: AUTH_STORE_TOKEN is unset in the deploy environment, but the"
    echo "       currently-deployed drop-in has one. Writing the drop-in now would"
    echo "       blank it and leave the gateway unauthed against auth-store."
    echo "       Re-run with AUTH_STORE_TOKEN exported. Rolling back to the"
    echo "       previous binary and drop-in now."
    rollback
    exit 1
  fi
  echo "WARNING: AUTH_STORE_TOKEN not set in deploy env; service will be unauthed against auth-store"
fi
# mailstack runs in this server, so the LLMBRIDGE_MAILSTACK_TOKEN an older
# binary read is gone from local.conf: this binary refuses to start on a set
# LLMBRIDGE_ variable it does not declare. A rollback puts the old drop-in
# back with the old binary.
TMP_DROPIN=$(mktemp)
# CODEX_DISABLE_SANDBOX: this host's kernel rejects bwrap loopback setup
# ("RTM_NEWADDR: Operation not permitted") so codex's workspace-write
# sandbox can't initialize. Without disabling it, every codex tool call
# fails at sandbox setup BEFORE the bridge prehook can gate it — the
# user sees "auto-deny" with no banner. The bridge prehook +
# permission-store remain the security gate; codex's sandbox was always
# defense-in-depth. Remove this line once the host's user-namespace +
# CAP_NET_ADMIN config supports unprivileged bwrap loopback.
cat > "$TMP_DROPIN" <<EOF
[Service]
Environment=PATH=$DEPLOY_PATH
Environment=HOME=$HOME
Environment=AUTH_STORE_URL=$DEPLOY_AUTH_STORE_URL
Environment=AUTH_STORE_TOKEN=$DEPLOY_AUTH_STORE_TOKEN
Environment=CODEX_DISABLE_SANDBOX=1
EOF
sudo cp "$TMP_DROPIN" "$DROPIN_DIR/local.conf"
rm -f "$TMP_DROPIN"
# Remove the hand-rolled drop-in left over from before deploy.sh owned this.
sudo rm -f "$DROPIN_DIR/path.conf"

# Session files: file-store runs in this server, so the drop-in that gave an
# older binary its address and token goes.
sudo rm -f "$FILE_STORE_DROPIN"

# The scheduler runs in this server, so the drop-in that gave an older binary
# its address goes.
sudo rm -f "$SESSION_ACTIONS_DROPIN"

# reference-store runs in this server, so the drop-in that gave an older
# binary its address goes.
sudo rm -f "$REFERENCE_STORE_DROPIN"

# multichat runs in this server, and the chat links call it in process, so
# the drop-in that gave an older binary multichat's address goes: this binary
# refuses LLMBRIDGE_MULTICHAT_URL. multichat's own settings (messaging.*) and
# gmessages-web-bridge's (google_messages_web.*) live in a host-local drop-in
# the operator writes; nothing here writes them.
sudo rm -f "$CHAT_LINKS_DROPIN"

sudo systemctl daemon-reload

echo "==> Starting $SERVICE..."
sudo systemctl start "$SERVICE"

# The readiness poll proves both that a gated route answers the service token
# read before the stop and that a bare call is refused.

echo "==> Verifying..."
# `is-active` proves a process exists, not that the binary answers: a
# duplicate route registration compiles, vets, and then panics at boot. Poll
# the HTTP surface itself, and give it a bounded window rather than a fixed
# sleep that is either too short or wasted.
READY=""
for _ in $(seq 1 30); do
  if curl -fsS -H "X-LLM-Bridge-Service-Token: $SERVICE_TOKEN" http://localhost:8160/sessions >/dev/null 2>&1; then READY=1; break; fi
  if ! systemctl is-active --quiet "$SERVICE"; then break; fi
  sleep 1
done
if [ -z "$READY" ]; then
  echo "ERROR: $SERVICE is not answering the service token on :8160/sessions after 30s"
  journalctl -u "$SERVICE" -n 30 --no-pager 2>&1
  rollback
  exit 1
fi
echo "    $SERVICE is running and answering the service token on :8160"
if [ "$(curl -s -o /dev/null -w '%{http_code}' http://localhost:8160/sessions)" != "401" ]; then
  echo "ERROR: /sessions answered an unauthenticated call with something other than 401"
  rollback
  exit 1
fi
echo "    an unauthenticated /sessions is refused"
journalctl -u "$SERVICE" -n 5 --no-pager 2>&1 | grep -v '^--'

echo "==> Smoke test..."
# 2. Every dir from the drop-in's PATH is present in the running service's
# PATH. This is the exact regression that took out harness spawning when
# the unit was first templatized — without mise shims reachable, the
# service couldn't exec `claude`.
SVC_PID=$(systemctl show -p MainPID --value "$SERVICE")
if [ -n "$SVC_PID" ] && [ "$SVC_PID" != "0" ]; then
  # Read as root: /proc/<pid>/environ of the running service is owned by
  # root (measured 2026-09-17), and the unprivileged read this used to do
  # failed under `set -e`, ending every deploy here — after the new binary was
  # live, before the backups were pruned and the ledger was written. A read
  # that fails now fails the deploy by name instead.
  SVC_ENVIRON=$(sudo cat /proc/"$SVC_PID"/environ | tr '\0' '\n') || {
    echo "ERROR: cannot read /proc/$SVC_PID/environ, so the service PATH is unchecked"
    rollback
    exit 1
  }
  SVC_PATH=$(grep '^PATH=' <<< "$SVC_ENVIRON" | head -1 | cut -d= -f2-)
  MISSING=""
  IFS=':' read -ra DEP_DIRS <<< "$DEPLOY_PATH"
  for dir in "${DEP_DIRS[@]}"; do
    case ":$SVC_PATH:" in
      *":$dir:"*) ;;
      *) MISSING="$MISSING $dir" ;;
    esac
  done
  if [ -n "$MISSING" ]; then
    echo "ERROR: service PATH missing dirs from drop-in:$MISSING"
    echo "  service PATH: $SVC_PATH"
    echo "  drop-in PATH: $DEPLOY_PATH"
    rollback
    exit 1
  fi
fi
echo "    smoke test OK"

# Keep the backups bounded, newest 5, oldest pruned. Never overwrite one in
# place — a re-run of a failed deploy must not be able to clobber the last
# known-good binary.
sudo find /usr/local/bin -maxdepth 1 -name "$BIN_NAME.backup-*" -printf '%f\n' 2>/dev/null \
  | sort -r | tail -n +6 | while read -r old; do sudo rm -f "/usr/local/bin/$old"; done
sudo find "$DROPIN_DIR" -maxdepth 1 -name 'local.conf.backup-*' -printf '%f\n' 2>/dev/null \
  | sort -r | tail -n +6 | while read -r old; do sudo rm -f "$DROPIN_DIR/$old"; done
find "$HOME/.cache" -maxdepth 1 -name 'llm-bridge-programs.backup-*' -printf '%f\n' 2>/dev/null \
  | sort -r | tail -n +6 | while read -r old; do rm -rf "$HOME/.cache/${old:?}"; done

DEPLOY_FINISHED=1

# The session commands for runner machines. This runs after the deploy is
# finished, so a failure here cannot roll back a working server: it is
# reported, and runners keep the bundle they have.
echo "==> Publishing the session commands for runner machines..."
RUNNER_ASSETS_DIR="${LLMBRIDGE_RUNNER_ASSETS_DIR:-/usr/local/lib/llm-bridge-runner-binaries}"
for bundle in "$BUILD_DIR"/runner-session-tools/llm-bridge-session-tools-*; do
  if sudo install -D -m 0644 "$bundle" "$RUNNER_ASSETS_DIR/$(basename "$bundle")"; then
    echo "    -> $RUNNER_ASSETS_DIR/$(basename "$bundle")"
  else
    echo "ERROR: could not publish $(basename "$bundle"); sessions on runner machines keep their old session commands"
  fi
done
echo "==> Done. Rollback point: $BACKUP_BIN"

# Last act: write this deploy to repo-store's ledger, so the next agent sees what is live.
( cd "$(dirname "$0")" && "$HOME/bin/deploy-gate" record )
