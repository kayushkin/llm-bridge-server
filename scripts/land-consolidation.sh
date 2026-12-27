#!/usr/bin/env bash
# Land the consolidation: move every standalone store the server absorbed into
# its Postgres modules, start the consolidated server, and point the callers
# at it.
#
#   scripts/land-consolidation.sh <phase> <host settings file> [options] [--yes]
#
# Phases, in the order a landing runs them:
#
#   check            read-only: settings, tools, disk, Postgres, sources,
#                    healthcheck entries, bridge drop-ins, callers left
#   backup           sqlite3 .backup of every source file into the backup
#                    folder; the imports read these copies, never the originals
#   stop-standalone  stop (and disable) the units of one group; --group before
#                    (default) first has the operator sign in with a link
#                    made the way it is made today (SIGN_IN_LINK_COMMAND),
#                    then pauses the PAUSE_UNIT units and stops the bridge
#                    itself; --group after stops what the deploy needed
#   configure-postgres
#                    write POSTGRES_SETTING into the cluster's conf.d file and
#                    restart it, and grant the login the dump rights, so the
#                    imports run on the settings the bridge will run on;
#                    after stop-standalone (nothing may hold a connection)
#                    and before import, which refuses to run without it
#   import           run each import-… subcommand of one group in order, then
#                    compare row counts with the copy it read
#   configure        rewrite the bridge drop-ins this build refuses, and write
#                    the landing's settings drop-in and secrets file
#   start            run BRIDGE_START_COMMAND (deploy.sh on a real host) and
#                    wait for it; --background-work instead writes the
#                    background drop-in, restarts the unit and starts the
#                    paused units
#   switch-callers   first the sign-in callers (SIGN_IN_SWITCH), then a link
#                    made through the new bridge, which the operator signs in
#                    with before anything else changes; then
#                    service principals and their tokens, narrow principals
#                    for one job's sessions, scheduler jobs, host prompt
#                    sections,
#                    tool rows, nginx, other units' drop-ins, other programs'
#                    settings files, nginx sites a repository renders from
#                    those files (deploy.sh, run by start, installs the job
#                    programs into bin)
#   verify           read-only: the bridge, every route group, row counts,
#                    units, and callers still naming an absorbed port
#   rollback         back to the standalone services; says what it costs,
#                    and ends with the operator signing in through them
#   confirm-sign-in  --through standalone|bridge: make a link and have the
#                    operator sign in with it, again (after a failed answer)
#
# The operator must never be locked out. Every step that cuts a way in first
# shows the operator a sign-in link on the terminal (never on standard
# output) and waits for them to type signed-in; --yes alone is not enough.
#
# Every path, address and unit name comes from the host settings file; nothing
# here names a host. A phase that changes something prints what it would do
# and does it only with --yes. check and verify change nothing.
#
# The settings file holds KEY=value lines, read literally (no shell expansion).
# Keys that name a record (STORE, BRIDGE_SETTING, …) may repeat, one record per
# line, with fields separated by " :: ". The test fixture
# internal/landing/testdata/made-up-host.env shows every key.
set -uo pipefail

SCRIPT_DIRECTORY="$(cd "$(dirname "$0")" && pwd)"
# systemctl --user needs the user's runtime folder and bus, which a shell not
# started by a login (cron, a transient unit, some agents) does not have.
export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"
export DBUS_SESSION_BUS_ADDRESS="${DBUS_SESSION_BUS_ADDRESS:-unix:path=$XDG_RUNTIME_DIR/bus}"
SCRIPT_REPOSITORY="$(cd "$SCRIPT_DIRECTORY/.." && pwd)"
FIELD_SEPARATOR=" :: "

# ---------------------------------------------------------------------------
# Output

say() { printf '%s\n' "$*"; }
step() { printf '==> %s\n' "$*"; }
fail() { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

FINDINGS_BLOCKING=0
FINDINGS_WARNING=0
ok() { printf '  ok     %s\n' "$*"; }
warn() { printf '  WARN   %s\n' "$*"; FINDINGS_WARNING=$((FINDINGS_WARNING + 1)); }
block() { printf '  BLOCK  %s\n' "$*"; FINDINGS_BLOCKING=$((FINDINGS_BLOCKING + 1)); }

# ---------------------------------------------------------------------------
# Settings

declare -A SETTING=()
declare -A SETTING_LIST=()
REPEATABLE_KEYS=" SIGN_IN_SWITCH STORE UNIT_TO_STOP PAUSE_UNIT SKIP_REPOSITORY BRIDGE_SETTING SECRET BACKGROUND_SETTING SERVICE_PRINCIPAL NARROW_SERVICE_PRINCIPAL SCHEDULER_JOB_SESSION_PRINCIPAL PROMPT_SECTION_REWRITE SCHEDULER_JOB_DISABLE SCHEDULER_JOB_REPLACE SCHEDULER_JOB_REWRITE TOOL_ROW_UPDATE NGINX_REPLACE DROP_IN_WRITE CALLER_FILE_WRITE NGINX_SITE_INSTALL VERIFY_ROUTE FROZEN_REPOSITORY POSTGRES_SETTING SCHEDULER_JOB_CREATE "
# RETIRED_KEYS name settings a newer script no longer reads, each with what
# took its place, so a settings file that still sets one is refused rather
# than half followed.
declare -A RETIRED_KEYS=(
  [PROGRAM_INSTALL]="deploy.sh builds and installs the job programs listed in scripts/job-programs.txt, so the settings file no longer names them"
  [REPOSITORY_DIRECTORY]="the programs it was the source of are built by deploy.sh from the repository it runs in"
  [POSTGRES_GRANT_CREATEDB]="POSTGRES_GRANT_DUMP_RIGHTS=yes grants CREATEDB and BYPASSRLS together: postgres-dump refuses tables that force row-level security without the second"
)
REQUIRED_KEYS="LANDING_NAME STATE_DIRECTORY BACKUP_DIRECTORY LANDING_SERVER_BINARY BRIDGE_URL BRIDGE_UNIT BRIDGE_UNIT_SCOPE BRIDGE_DROP_IN_DIRECTORY BRIDGE_SETTINGS_DROP_IN BRIDGE_BACKGROUND_DROP_IN BRIDGE_SECRETS_FILE BRIDGE_START_COMMAND SERVICE_TOKEN_FILE SERVICE_TOKEN_VARIABLE OPERATOR_PRINCIPAL_ID RECORD_OWNER_PRINCIPAL_ID POSTGRES_URL_FILE POSTGRES_MAJOR_VERSION POSTGRES_DATA_DIRECTORY POSTGRES_SPACE_NEEDED_GIGABYTES STANDALONE_UNIT_SCOPE SIGN_IN_LINK_COMMAND"

read_settings() { # <file>
  local file="$1" line key value number=0
  [ -f "$file" ] || fail "no settings file at $file"
  while IFS= read -r line || [ -n "$line" ]; do
    number=$((number + 1))
    case "$line" in ''|'#'*) continue ;; esac
    if [[ ! "$line" =~ ^([A-Z][A-Z0-9_]*)=(.*)$ ]]; then
      fail "$file line $number is not KEY=value"
    fi
    key="${BASH_REMATCH[1]}"
    value="${BASH_REMATCH[2]}"
    [ -z "${RETIRED_KEYS[$key]+set}" ] || fail "$file line $number sets $key, which this script no longer reads: ${RETIRED_KEYS[$key]}"
    if [[ "$REPEATABLE_KEYS" == *" $key "* ]]; then
      SETTING_LIST[$key]+="$value"$'\n'
    else
      [ -z "${SETTING[$key]+set}" ] || fail "$file line $number sets $key a second time"
      SETTING[$key]="$value"
    fi
  done < "$file"
  for key in $REQUIRED_KEYS; do
    [ -n "${SETTING[$key]:-}" ] || fail "$file does not set $key"
  done
  case "${SETTING[BRIDGE_UNIT_SCOPE]}" in user|system) ;; *) fail "BRIDGE_UNIT_SCOPE is user or system" ;; esac
  case "${SETTING[STANDALONE_UNIT_SCOPE]}" in user|system) ;; *) fail "STANDALONE_UNIT_SCOPE is user or system" ;; esac
  case "${SETTING[STANDALONE_SERVICES_ON_THIS_HOST]:-yes}" in yes|no) ;; *) fail "STANDALONE_SERVICES_ON_THIS_HOST is yes or no" ;; esac
  case "${SETTING[POSTGRES_UNIT_SCOPE]:-system}" in user|system) ;; *) fail "POSTGRES_UNIT_SCOPE is user or system" ;; esac
}

# standalone_services_here: no when the host runs none of the standalone
# services and its sources are copies brought from the host being landed (a
# rehearsal). Then no store unit is looked for, stopped or started again, and
# the bridge unit is stopped only once it exists.
standalone_services_here() { [ "${SETTING[STANDALONE_SERVICES_ON_THIS_HOST]:-yes}" = yes ]; }

# as_owner_of_scope <scope> <command…>: runs the command as root for system
# units' files, and as this user for user units' files.
as_owner_of_scope() {
  local scope="$1"; shift
  if [ "$scope" = system ]; then sudo -n "$@"; else "$@"; fi
}

setting() { printf '%s' "${SETTING[$1]:-}"; }

# records <key> prints one record per line.
records() { printf '%s' "${SETTING_LIST[$1]:-}"; }

# split_fields <record> fills FIELDS with the record's fields.
FIELDS=()
split_fields() {
  local rest="$1"
  FIELDS=()
  while [[ "$rest" == *"$FIELD_SEPARATOR"* ]]; do
    FIELDS+=("${rest%%"$FIELD_SEPARATOR"*}")
    rest="${rest#*"$FIELD_SEPARATOR"}"
  done
  FIELDS+=("$rest")
}

# A STORE record: name :: unit :: group :: import command :: sources ::
# extra arguments :: schemas :: port :: tables left behind on purpose.
# sources is a comma list of "path" (read with -sqlite) or "-flag=path".
STORE_NAME="" STORE_UNIT="" STORE_GROUP="" STORE_COMMAND="" STORE_SOURCES="" STORE_ARGUMENTS="" STORE_SCHEMAS="" STORE_PORT="" STORE_LEFT_BEHIND=""
read_store() { # <record>
  split_fields "$1"
  [ "${#FIELDS[@]}" -eq 9 ] || fail "a STORE record has 9 fields, not ${#FIELDS[@]}: $1"
  STORE_NAME="${FIELDS[0]}" STORE_UNIT="${FIELDS[1]}" STORE_GROUP="${FIELDS[2]}" STORE_COMMAND="${FIELDS[3]}"
  STORE_SOURCES="${FIELDS[4]}" STORE_ARGUMENTS="${FIELDS[5]}" STORE_SCHEMAS="${FIELDS[6]}" STORE_PORT="${FIELDS[7]}" STORE_LEFT_BEHIND="${FIELDS[8]}"
  case "$STORE_GROUP" in before|after) ;; *) fail "store $STORE_NAME: group is before or after, not '$STORE_GROUP'" ;; esac
  [[ "$STORE_NAME" =~ ^[a-z0-9-]+$ ]] || fail "store name '$STORE_NAME' is not lower-case letters, digits and hyphens"
}

# source_entries prints "flag<TAB>path" for each source of the current store.
source_entries() {
  local entry
  local -a entries
  IFS=',' read -r -a entries <<< "$STORE_SOURCES"
  for entry in "${entries[@]}"; do
    [ -n "$entry" ] || continue
    if [[ "$entry" == -*=* ]]; then
      printf '%s\t%s\n' "${entry%%=*}" "${entry#*=}"
    else
      printf '%s\t%s\n' "-sqlite" "$entry"
    fi
  done
}

copy_path_of() { # <source path>
  printf '%s/%s/%s' "$(setting BACKUP_DIRECTORY)" "$STORE_NAME" "$(basename "$1")"
}

# ---------------------------------------------------------------------------
# Confirmation

CONFIRMED=""
# plan_or_do <description> <command…>: prints the step; runs it only with --yes.
plan_or_do() {
  local description="$1"; shift
  if [ -n "$CONFIRMED" ]; then
    step "$description"
    "$@" || fail "$description: failed"
  else
    say "  would: $description"
  fi
}

finish_plan() {
  if [ -z "$CONFIRMED" ]; then
    say "Nothing was changed. Run again with --yes to do the steps above."
  fi
}

# ---------------------------------------------------------------------------
# State

state_directory() { printf '%s' "$(setting STATE_DIRECTORY)"; }
mark_done() { # <name> [text]
  mkdir -p "$(state_directory)/done"
  printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "${2:-}" > "$(state_directory)/done/$1"
}
is_done() { [ -f "$(state_directory)/done/$1" ]; }
done_time() { cut -d' ' -f1 "$(state_directory)/done/$1" 2>/dev/null; }

# ---------------------------------------------------------------------------
# Units

unit_command() { # <scope> <systemctl arguments…>
  local scope="$1"; shift
  if [ "$scope" = user ]; then
    systemctl --user "$@"
  else
    sudo -n systemctl "$@"
  fi
}

unit_state() { # <scope> <unit>
  local state
  if [ "$1" = user ]; then
    state="$(systemctl --user is-active "$2" 2>/dev/null)"
  else
    state="$(systemctl is-active "$2" 2>/dev/null)"
  fi
  printf '%s' "${state:-unknown}"
}

unit_exists() { # <scope> <unit>
  if [ "$1" = user ]; then
    systemctl --user cat "$2" >/dev/null 2>&1
  else
    systemctl cat "$2" >/dev/null 2>&1
  fi
}

# ---------------------------------------------------------------------------
# Secrets: read from files, never printed, never on a command line.

# value_from_file <file> <variable> prints the value of VARIABLE=… or
# Environment=VARIABLE=… in file, reading it with sudo when it is not readable.
value_from_file() {
  local file="$1" variable="$2" content
  if [ -r "$file" ]; then
    content="$(cat "$file")"
  else
    content="$(sudo -n cat "$file" 2>/dev/null)" || return 1
  fi
  printf '%s\n' "$content" | sed -n -E "s/^(Environment=)?\"?${variable}=//p" | sed -E 's/"$//' | head -n 1
}

postgres_url() {
  local file
  file="$(setting POSTGRES_URL_FILE)"
  [ -r "$file" ] || fail "cannot read POSTGRES_URL_FILE $file"
  head -n 1 "$file"
}

# RUN_DIRECTORY holds this run's header and secrets files, mode 700, and goes
# when the run ends. It is made once, in the main shell, before a phase runs:
# one made inside a $(…) subshell would be deleted when the subshell exits.
RUN_DIRECTORY=""
make_run_directory() {
  [ -n "$RUN_DIRECTORY" ] && return 0
  [ "$BASH_SUBSHELL" -eq 0 ] || fail "make_run_directory must run in the main shell"
  RUN_DIRECTORY="$(mktemp -d "${TMPDIR:-/tmp}/land-consolidation.XXXXXX")"
  chmod 700 "$RUN_DIRECTORY"
  trap 'rm -rf "$RUN_DIRECTORY"' EXIT
}

# bridge_headers writes the service token and the operator as a curl header
# file, mode 600, and prints its path. The token never reaches a command line.
bridge_headers() {
  [ -n "$RUN_DIRECTORY" ] || fail "no run folder for the bridge headers"
  local file="$RUN_DIRECTORY/bridge-headers" token
  if [ ! -f "$file" ]; then
    token="$(value_from_file "$(setting SERVICE_TOKEN_FILE)" "$(setting SERVICE_TOKEN_VARIABLE)")" ||
      fail "cannot read $(setting SERVICE_TOKEN_VARIABLE) from $(setting SERVICE_TOKEN_FILE)"
    [ -n "$token" ] || fail "$(setting SERVICE_TOKEN_FILE) holds no $(setting SERVICE_TOKEN_VARIABLE)"
    ( umask 077; printf 'X-LLM-Bridge-Service-Token: %s\nX-Principal-Id: %s\n' "$token" "$(setting OPERATOR_PRINCIPAL_ID)" > "$file" )
  fi
  printf '%s' "$file"
}

# bridge <method> <path> [body]: one call to the bridge as the operator,
# answering the body; fails on a status that is not 2xx.
bridge() {
  local method="$1" path="$2" body="${3:-}" headers
  headers="$(bridge_headers)"
  if [ -n "$body" ]; then
    curl -sS --fail-with-body -X "$method" -H @"$headers" -H 'Content-Type: application/json' --data-binary @- "$(setting BRIDGE_URL)$path" <<< "$body"
  else
    curl -sS --fail-with-body -X "$method" -H @"$headers" "$(setting BRIDGE_URL)$path"
  fi
}

bridge_status() { # <path>: the status code of a GET as the operator
  local headers
  headers="$(bridge_headers)"
  curl -s -o /dev/null -w '%{http_code}' --max-time 20 -H @"$headers" "$(setting BRIDGE_URL)$1"
}

# ---------------------------------------------------------------------------
# Postgres and SQLite

postgres_query() { # <sql>: prints rows, fields separated by |
  psql -X -A -t -q -v ON_ERROR_STOP=1 -d "$(postgres_url)" -c "$1"
}

sqlite_tables() { # <file>: ordinary tables, not FTS virtual tables or their shadows
  sqlite3 -readonly "$1" "
    WITH virtual_tables AS (SELECT name FROM sqlite_master WHERE type='table' AND sql LIKE 'CREATE VIRTUAL TABLE%')
    SELECT name FROM sqlite_master m WHERE type='table' AND name NOT LIKE 'sqlite_%'
      AND name NOT IN (SELECT name FROM virtual_tables)
      AND NOT EXISTS (SELECT 1 FROM virtual_tables v WHERE m.name LIKE v.name || '\\_%' ESCAPE '\\')
    ORDER BY name;"
}

sqlite_count() { # <file> <table>
  sqlite3 -readonly "$1" "SELECT count(*) FROM \"$2\";"
}

# The switches the stores whose tables force row-level security by owner read
# to let one read see every owner's rows: possessions' owner_in_reach and
# budget's finding_the_owner policy (which also asks for a read-only
# transaction). A count without them is 0 for every such table.
POSTGRES_READ_EVERY_OWNER_SETTINGS="SET possessions.every_owner = 'on'; SET budget_store.reads_every_owner = 'on'"

# postgres_count <schemas comma list> <table> prints the sum of the table's
# rows over the schemas that hold it, or "absent".
postgres_count() {
  local schemas="$1" table="$2" schema owner exists count total=0 found=""
  local -a list
  IFS=',' read -r -a list <<< "$schemas"
  for schema in "${list[@]}"; do
    exists="$(postgres_query "SELECT to_regclass('\"$schema\".\"$table\"') IS NOT NULL")" || return 1
    [ "$exists" = t ] || continue
    owner="$(postgres_query "SELECT nspowner::regrole::text FROM pg_namespace WHERE nspname='$schema'")" || return 1
    # Counted as the module's role, in a read-only transaction that turns on
    # each owner-narrowed store's read-every-owner switch: their tables force
    # row-level security, and without it the role sees no row at all.
    count="$(psql -X -A -t -q -v ON_ERROR_STOP=1 -d "$(postgres_url)" -c "SET ROLE $owner" \
      -c "$POSTGRES_READ_EVERY_OWNER_SETTINGS" -c "BEGIN READ ONLY" -c "SELECT count(*) FROM \"$schema\".\"$table\"" -c "COMMIT" | tail -n 1)" || return 1
    [[ "$count" =~ ^[0-9]+$ ]] || { say "    $schema.$table: Postgres answered no count"; return 1; }
    total=$((total + count))
    found=1
  done
  if [ -n "$found" ]; then printf '%s' "$total"; else printf 'absent'; fi
}

# import_rows_dropped_on_purpose <table> prints how many rows of the table the
# current store's import reported leaving out by design: the
# rows_dropped_on_purpose object of the JSON it printed (import-skills drops
# repeated seed file versions), 0 when it printed none. It fails when the
# import's output is missing or its JSON does not parse.
import_rows_dropped_on_purpose() { # <table>
  local output report
  output="$(state_directory)/imports/$STORE_NAME.out"
  [ -f "$output" ] || { say "    $1: no import output at $output to read deliberate drops from"; return 1; }
  # The importer prints its counts as indented JSON: one object from a "{"
  # line to a "}" line, both at the start of a line.
  report="$(sed -n '/^{$/,/^}$/p' "$output")"
  if [ -z "$report" ]; then printf '0'; return 0; fi
  jq -r --arg table "$1" '.rows_dropped_on_purpose[$table] // 0' <<< "$report" || { say "    $1: the JSON in $output does not parse"; return 1; }
}

# compare_counts compares every table of the current store's copies with its
# schemas, and answers non-zero on a difference. A table the import reported
# dropping rows of on purpose must hold exactly the copy's rows less those.
#
# compare_counts since-import is for after start: the bridge writes from then
# on, and later imports add rows to an earlier module (photos to files), so a
# count that moved is shown, with how far, but is not a difference. The
# import's own check, recorded when it ran, is the verdict on the copy.
compare_counts() {
  local mode="${1:-exact}" flag path copy table source_count target_count dropped differences=0
  while IFS=$'\t' read -r flag path; do
    copy="$(copy_path_of "$path")"
    if [ ! -f "$copy" ]; then
      say "    $STORE_NAME: no copy at $copy, so nothing to compare"
      return 1
    fi
    while IFS= read -r table; do
      [ -n "$table" ] || continue
      source_count="$(sqlite_count "$copy" "$table")" || { say "    $table: cannot count in $copy"; differences=$((differences + 1)); continue; }
      if [[ ",$STORE_LEFT_BEHIND," == *",$table,"* ]]; then
        printf '    %-40s %12s  left behind on purpose\n' "$table" "$source_count"
        continue
      fi
      target_count="$(postgres_count "$STORE_SCHEMAS" "$table")" || { say "    $table: cannot count in Postgres"; differences=$((differences + 1)); continue; }
      if [ "$target_count" = absent ]; then
        printf '    %-40s %12s  not in schemas %s: read the import output\n' "$table" "$source_count" "$STORE_SCHEMAS"
        differences=$((differences + 1))
      elif [ "$target_count" = "$source_count" ]; then
        printf '    %-40s %12s  = %s\n' "$table" "$source_count" "$target_count"
      elif [ "$mode" = since-import ]; then
        printf '    %-40s %12s  now %s in Postgres (%+d since the copy was taken)\n' "$table" "$source_count" "$target_count" "$((target_count - source_count))"
      elif ! dropped="$(import_rows_dropped_on_purpose "$table")"; then
        differences=$((differences + 1))
      elif [ "$dropped" -gt 0 ] && [ "$((target_count + dropped))" = "$source_count" ]; then
        printf '    %-40s %12s  = %s + %s the import dropped on purpose\n' "$table" "$source_count" "$target_count" "$dropped"
      else
        printf '    %-40s %12s  DIFFERS: %s in Postgres\n' "$table" "$source_count" "$target_count"
        differences=$((differences + 1))
      fi
    done < <(sqlite_tables "$copy")
  done < <(source_entries)
  [ "$differences" -eq 0 ]
}

# ---------------------------------------------------------------------------
# Helpers over the records

each_store() { # <function> [group]: calls function for each store, in order
  local record
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    read_store "$record"
    if [ -n "${2:-}" ] && [ "$STORE_GROUP" != "$2" ]; then continue; fi
    "$1"
  done < <(records STORE)
}

absorbed_ports() { # prints every STORE port, one per line
  local record
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    read_store "$record"
    [ -n "$STORE_PORT" ] && printf '%s\n' "$STORE_PORT"
  done < <(records STORE)
}

absorbed_port_pattern() { # ":(8301|8302|…)\b" for grep -E
  local ports
  ports="$(absorbed_ports | sort -u | paste -sd'|')"
  [ -n "$ports" ] && printf ':(%s)([^0-9]|$)' "$ports"
}

bytes_of() { # <file>: size with its WAL, 0 when missing
  local size=0 wal=0
  [ -f "$1" ] && size="$(stat -c %s "$1")"
  [ -f "$1-wal" ] && wal="$(stat -c %s "$1-wal")"
  printf '%s' $((size + wal))
}

gigabytes() { awk -v b="$1" 'BEGIN { printf "%.1f", b / 1073741824 }'; }

# nearest_existing <path>: path, or its nearest folder that exists. A folder
# the landing has yet to create lands on the file system of that one.
nearest_existing() {
  local path="$1"
  while [ ! -e "$path" ] && [ "$path" != / ]; do path="$(dirname "$path")"; done
  printf '%s' "$path"
}

free_bytes_at() { # <path>: free bytes on the file system holding path
  df -P -B1 "$(nearest_existing "$1")" 2>/dev/null | awk 'NR == 2 { print $4 }'
}

device_of() { # <path>: the device number of the file system holding path
  stat -c %d "$(nearest_existing "$1")" 2>/dev/null
}

# declared_variables prints every LLMBRIDGE_ variable this tree's server
# declares, from its own settings source: the build being landed is the one
# that will refuse the rest.
declared_variables() {
  grep -rhoE '"LLMBRIDGE_[A-Z0-9_]+"' "$SCRIPT_REPOSITORY/internal/config" --include='*.go' | tr -d '"' | sort -u
}

# refused_drop_in_variables prints "file<TAB>variable" for every LLMBRIDGE_
# variable a bridge drop-in sets that this build does not declare.
refused_drop_in_variables() {
  local directory file variable declared content
  directory="$(setting BRIDGE_DROP_IN_DIRECTORY)"
  declared="$(declared_variables)"
  for file in "$directory"/*.conf; do
    [ -e "$file" ] || continue
    if [ -r "$file" ]; then content="$(cat "$file")"; else content="$(sudo -n cat "$file" 2>/dev/null)" || { printf '%s\t%s\n' "$(basename "$file")" "(unreadable)"; continue; }; fi
    while IFS= read -r variable; do
      [ -n "$variable" ] || continue
      grep -qx "$variable" <<< "$declared" || printf '%s\t%s\n' "$(basename "$file")" "$variable"
    done < <(printf '%s\n' "$content" | sed -n -E 's/^Environment="?(LLMBRIDGE_[A-Z0-9_]+)=.*/\1/p')
  done
}

# ---------------------------------------------------------------------------
# The operator's way in
#
# SIGN_IN_LINK_COMMAND is the command the operator's way back in runs (the
# one a chat button offers), split on spaces: it prints a one-time sign-in
# link on standard output and, on standard error, a line saying which store
# made it ("made through llm-bridge-server" when it was the bridge). Which
# store it asks is decided by its own settings file, which switch-callers
# writes, so the same command tests today's path before the stop and the new
# one after the switch.
#
# A SIGN_IN_SWITCH record names a record of switch-callers that sign-in needs
# switched before the operator can sign in through the bridge:
#   caller-file :: <path>                          a CALLER_FILE_WRITE
#   drop-in :: <scope> :: <unit> :: <file name>    a DROP_IN_WRITE
#   nginx-site :: <repository directory>           a NGINX_SITE_INSTALL
# switch-callers applies them first, in the order listed, then makes a link
# through the bridge and waits for the operator, and only then goes on.

SIGN_IN_ANSWER=signed-in
BRIDGE_LINK_NOTE="made through llm-bridge-server"

# operator_terminal is where the link is shown and the answer read: the
# controlling terminal. LAND_CONSOLIDATION_OPERATOR_TERMINAL replaces it in
# the script's tests only.
operator_terminal() { printf '%s' "${LAND_CONSOLIDATION_OPERATOR_TERMINAL:-/dev/tty}"; }

# confirm_operator_signs_in <standalone|bridge>: makes a link with
# SIGN_IN_LINK_COMMAND, checks which store made it, shows it on the operator's
# terminal only, and waits for the operator to type signed-in.
confirm_operator_signs_in() {
  local through="$1" terminal link_file note_file answer
  local -a command
  [ -n "$RUN_DIRECTORY" ] || fail "no run folder for the sign-in link"
  terminal="$(operator_terminal)"
  if ! { : >> "$terminal"; } 2>/dev/null; then
    say "    no terminal at $terminal to show the link on and read the answer from: run this phase in a terminal the operator watches"
    return 1
  fi
  read -ra command <<< "$(setting SIGN_IN_LINK_COMMAND)"
  link_file="$RUN_DIRECTORY/sign-in-link" note_file="$RUN_DIRECTORY/sign-in-link-note"
  if ! ( umask 077; "${command[@]}" > "$link_file" 2> "$note_file" ); then
    sed 's/^/    | /' "$note_file"
    rm -f "$link_file"
    say "    SIGN_IN_LINK_COMMAND failed, so the operator has no link through the $through path"
    return 1
  fi
  sed 's/^/    | /' "$note_file"
  if [ "$through" = bridge ] && ! grep -qF "$BRIDGE_LINK_NOTE" "$note_file"; then
    rm -f "$link_file"
    say "    the link was not $BRIDGE_LINK_NOTE: its settings file was not switched, so this would test the old path"
    return 1
  fi
  if [ "$through" = standalone ] && grep -qF "$BRIDGE_LINK_NOTE" "$note_file"; then
    rm -f "$link_file"
    say "    the link was $BRIDGE_LINK_NOTE, not by the standalone sign-in-store: its settings file still points at the bridge"
    return 1
  fi
  if [ ! -s "$link_file" ]; then
    say "    SIGN_IN_LINK_COMMAND printed no link"
    return 1
  fi
  {
    printf '\n  ---- sign-in link, %s path, for the operator only ----\n' "$through"
    cat "$link_file"
    printf '  ----\n  Open it in the browser you use for dash, then open dash and check that it\n'
    printf '  shows you signed in. Type %s and press Enter when it does; anything else\n  stops here, before anything more changes.\n  > ' "$SIGN_IN_ANSWER"
  } >> "$terminal"
  rm -f "$link_file"
  say "    the link is on $terminal; waiting for the operator to type $SIGN_IN_ANSWER there"
  IFS= read -r answer < "$terminal" || answer=""
  if [ "$answer" != "$SIGN_IN_ANSWER" ]; then
    say "    the operator did not type $SIGN_IN_ANSWER, so the $through path is not shown to work"
    return 1
  fi
  mark_done "sign-in-through-$through"
}

# is_sign_in_switch <record of SIGN_IN_SWITCH>: whether that record is listed.
is_sign_in_switch() { records SIGN_IN_SWITCH | grep -qxF -- "$1"; }

# record_matching <key> <field…>: the first record of key whose leading fields
# are these.
record_matching() {
  local key="$1" record index matched
  shift
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    split_fields "$record"
    matched=1
    for ((index = 1; index <= $#; index++)); do
      [ "${FIELDS[index - 1]:-}" = "${!index}" ] || { matched=""; break; }
    done
    [ -n "$matched" ] && { printf '%s' "$record"; return 0; }
  done < <(records "$key")
  return 1
}

# sign_in_switch_target <SIGN_IN_SWITCH record>: the record it names.
sign_in_switch_target() {
  split_fields "$1"
  case "${FIELDS[0]}" in
    caller-file) [ "${#FIELDS[@]}" -eq 2 ] && record_matching CALLER_FILE_WRITE "${FIELDS[1]}" ;;
    drop-in) [ "${#FIELDS[@]}" -eq 4 ] && record_matching DROP_IN_WRITE "${FIELDS[1]}" "${FIELDS[2]}" "${FIELDS[3]}" ;;
    nginx-site) [ "${#FIELDS[@]}" -eq 2 ] && record_matching NGINX_SITE_INSTALL "${FIELDS[1]}" ;;
    *) return 1 ;;
  esac
}

# switch_sign_in_callers applies each SIGN_IN_SWITCH record, in order.
switch_sign_in_callers() {
  local record target kind
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    split_fields "$record"
    kind="${FIELDS[0]}"
    target="$(sign_in_switch_target "$record")" || fail "SIGN_IN_SWITCH '$record' names no record; run check"
    split_fields "$target"
    case "$kind" in
      caller-file) plan_or_do "sign-in first: write ${FIELDS[0]} (mode ${FIELDS[1]})" write_caller_file "${FIELDS[0]}" "${FIELDS[1]}" "${FIELDS[2]}" ;;
      drop-in) plan_or_do "sign-in first: write drop-in ${FIELDS[2]} for ${FIELDS[1]} (${FIELDS[0]}) and restart it" write_caller_drop_in "${FIELDS[0]}" "${FIELDS[1]}" "${FIELDS[2]}" "${FIELDS[3]}" ;;
      nginx-site) plan_or_do "sign-in first: in ${FIELDS[0]}, run ${FIELDS[1]}, which renders its nginx site from the files written above and reloads nginx" install_nginx_site "${FIELDS[0]}" "${FIELDS[1]}" ;;
    esac
  done < <(records SIGN_IN_SWITCH)
  [ -n "$CONFIRMED" ] && mark_done sign-in-callers-switched
  return 0
}

check_sign_in_way_in() {
  local -a command
  local record target bridge_setting=""
  local word
  read -ra command <<< "$(setting SIGN_IN_LINK_COMMAND)"
  if command -v "${command[0]}" >/dev/null 2>&1; then ok "SIGN_IN_LINK_COMMAND runs ${command[0]}"; else block "SIGN_IN_LINK_COMMAND names ${command[0]}, which is not a program here"; fi
  # A program it hands on to by absolute path (sudo … /path/program) must exist too.
  for word in "${command[@]:1}"; do
    [[ "$word" == /* ]] || continue
    if [ -x "$word" ]; then ok "SIGN_IN_LINK_COMMAND runs $word"; else block "SIGN_IN_LINK_COMMAND names $word, which is not an executable file"; fi
  done
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    if target="$(sign_in_switch_target "$record")"; then
      ok "sign-in switches first: $record"
      [[ "$record" == caller-file* ]] && [[ "$target" == *SIGN_IN_STORE_MAKE_LINK_BRIDGE_URL=* ]] && bridge_setting=1
    else
      block "SIGN_IN_SWITCH '$record' names no CALLER_FILE_WRITE, DROP_IN_WRITE or NGINX_SITE_INSTALL record"
    fi
  done < <(records SIGN_IN_SWITCH)
  if [ -n "$bridge_setting" ]; then
    ok "a sign-in caller file points the sign-in link command at the bridge"
  else
    block "no SIGN_IN_SWITCH caller file sets SIGN_IN_STORE_MAKE_LINK_BRIDGE_URL, so after the stop no link could be made through the bridge"
  fi
}

# ---------------------------------------------------------------------------
# check

check_tools() {
  local tool
  for tool in bash sqlite3 psql jq curl systemctl df stat awk sed grep; do
    if command -v "$tool" >/dev/null 2>&1; then ok "$tool is installed"; else block "$tool is not installed"; fi
  done
  if [ "$(setting BRIDGE_UNIT_SCOPE)" = system ] || { standalone_services_here && [ "$(setting STANDALONE_UNIT_SCOPE)" = system ]; } ||
    { [ -n "$(setting POSTGRES_UNIT)" ] && [ "${SETTING[POSTGRES_UNIT_SCOPE]:-system}" = system ]; } ||
    { [ "$(setting POSTGRES_GRANT_DUMP_RIGHTS)" = yes ] && [ -z "$(setting POSTGRES_SUPERUSER_URL_FILE)" ]; }; then
    if sudo -n true 2>/dev/null; then ok "sudo works without a password"; else block "sudo -n fails, and system units need it"; fi
  fi
  if [ -n "${LLM_BRIDGE_SESSION_ID:-}" ]; then
    warn "this shell runs inside bridge session $LLM_BRIDGE_SESSION_ID: stopping $(setting BRIDGE_UNIT) ends it; run the changing phases from a tmux over SSH"
  fi
}

check_binary() {
  local binary revision
  binary="$(setting LANDING_SERVER_BINARY)"
  if [ ! -x "$binary" ]; then
    block "no landing server binary at $binary: build the landed commit first"
    return
  fi
  ok "landing server binary at $binary"
  if command -v go >/dev/null 2>&1; then
    revision="$(go version -m "$binary" 2>/dev/null | awk -F= '$1 ~ /vcs\.revision$/ {print $2}')"
    if [ -z "$revision" ]; then
      warn "$binary carries no vcs.revision"
    elif [ -n "$(setting EXPECTED_COMMIT)" ] && [[ "$revision" != "$(setting EXPECTED_COMMIT)"* ]]; then
      block "$binary was built from $revision, not EXPECTED_COMMIT $(setting EXPECTED_COMMIT)"
    else
      ok "$binary was built from $revision"
    fi
  fi
}

check_postgres() {
  local url version role
  if [ ! -r "$(setting POSTGRES_URL_FILE)" ]; then
    block "cannot read POSTGRES_URL_FILE $(setting POSTGRES_URL_FILE)"
    return
  fi
  url="$(postgres_url)"
  if [[ "$url" =~ ://[^/@]*:[^/@]*@ ]]; then
    block "the Postgres URL carries a password; put the password in ~/.pgpass so the URL can reach psql's command line"
    return
  fi
  if ! version="$(postgres_query 'SHOW server_version_num' 2>/dev/null)"; then
    block "Postgres does not answer at the URL in $(setting POSTGRES_URL_FILE)"
    return
  fi
  if [ "$((version / 10000))" = "$(setting POSTGRES_MAJOR_VERSION)" ]; then ok "Postgres $version answers"; else block "Postgres is $version, not major $(setting POSTGRES_MAJOR_VERSION)"; fi
  role="$(postgres_query "SELECT rolsuper::text || ' ' || rolcreaterole::text FROM pg_roles WHERE rolname = current_user")"
  case "$role" in
    "false true") ok "the login is not a superuser and may create roles" ;;
    "true "*) warn "the login is a superuser; the server should sign in as a login that only creates roles" ;;
    *) block "the login may not create roles, which provisioning each module needs" ;;
  esac
  check_postgres_settings
  if [ "$(setting POSTGRES_GRANT_DUMP_RIGHTS)" = yes ]; then
    if [ "$(postgres_query "SELECT (rolcreatedb AND (rolbypassrls OR rolsuper) AND pg_has_role(current_user, 'pg_signal_autovacuum_worker', 'member') AND pg_has_role(current_user, 'pg_read_all_settings', 'member'))::text FROM pg_roles WHERE rolname = current_user")" = true ]; then
      ok "the login may create databases, read past row-level security, end autovacuum workers and find where Postgres keeps its data, which postgres-dump and postgres-restore-check need"
    else
      warn "the login lacks CREATEDB, BYPASSRLS, pg_signal_autovacuum_worker or pg_read_all_settings, which postgres-dump and postgres-restore-check need; configure-postgres grants them"
    fi
  fi
}

# check_postgres_settings compares each POSTGRES_SETTING with what Postgres
# runs with now. Before configure-postgres a difference is a warning, since
# that phase writes them; after it, the cluster lost a setting it was given,
# and that blocks.
check_postgres_settings() {
  local record want have
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    split_fields "$record"
    want="${FIELDS[1]}"
    [[ "${FIELDS[0]}" =~ ^[a-z_]+$ ]] || { block "POSTGRES_SETTING names ${FIELDS[0]}, which is not a setting name"; continue; }
    have="$(postgres_query "SELECT current_setting('${FIELDS[0]}')" 2>/dev/null)" || { warn "Postgres has no setting ${FIELDS[0]}"; continue; }
    if [ "$have" = "$want" ]; then ok "Postgres ${FIELDS[0]} = $have"
    elif is_done configure-postgres; then block "Postgres ${FIELDS[0]} is $have, though configure-postgres wrote $want at $(done_time configure-postgres)"
    else warn "Postgres ${FIELDS[0]} is $have; the settings file wants $want (configure-postgres writes it)"; fi
  done < <(records POSTGRES_SETTING)
}

check_store_sources() {
  local flag path size schema rows
  if [ -z "$STORE_SOURCES" ]; then return; fi
  while IFS=$'\t' read -r flag path; do
    if [ ! -f "$path" ]; then
      block "$STORE_NAME: no source file at $path"
      continue
    fi
    size="$(bytes_of "$path")"
    SOURCE_BYTES_TOTAL=$((SOURCE_BYTES_TOTAL + size))
    if sqlite3 -readonly "$path" 'SELECT count(*) FROM sqlite_master' >/dev/null 2>&1; then
      ok "$STORE_NAME: $path, $(gigabytes "$size") GB with its WAL ($flag)"
    else
      block "$STORE_NAME: sqlite3 cannot read $path"
    fi
  done < <(source_entries)
  if [ -n "$STORE_UNIT" ] && standalone_services_here; then
    if unit_exists "$(setting STANDALONE_UNIT_SCOPE)" "$STORE_UNIT"; then
      ok "$STORE_NAME: unit $STORE_UNIT is $(unit_state "$(setting STANDALONE_UNIT_SCOPE)" "$STORE_UNIT")"
    else
      warn "$STORE_NAME: no unit $STORE_UNIT"
    fi
  fi
  if is_postgres_reachable; then
    for schema in ${STORE_SCHEMAS//,/ }; do
      rows="$(postgres_query "SELECT count(*) FROM information_schema.tables WHERE table_schema = '$schema'" 2>/dev/null)"
      if [ "${rows:-0}" != 0 ] && ! is_done "import-$STORE_NAME"; then
        warn "$STORE_NAME: schema $schema already exists in Postgres; its import refuses a module that holds rows"
      fi
    done
  fi
  check_store_directories
}

POSTGRES_REACHABLE=""
is_postgres_reachable() {
  if [ -z "$POSTGRES_REACHABLE" ]; then
    if [ -r "$(setting POSTGRES_URL_FILE)" ] && postgres_query 'SELECT 1' >/dev/null 2>&1; then POSTGRES_REACHABLE=yes; else POSTGRES_REACHABLE=no; fi
  fi
  [ "$POSTGRES_REACHABLE" = yes ]
}

check_store_directories() {
  local -a words
  local index
  read -r -a words <<< "$STORE_ARGUMENTS"
  for ((index = 0; index < ${#words[@]}; index++)); do
    case "${words[$index]}" in
      -blobs|-thumbnails|-originals|-attachments)
        if [ -d "${words[$((index + 1))]:-}" ]; then ok "$STORE_NAME: ${words[$index]} folder ${words[$((index + 1))]}"; else block "$STORE_NAME: no ${words[$index]} folder at ${words[$((index + 1))]:-}"; fi ;;
    esac
  done
}

check_disk() {
  local backup_free postgres_free needed
  backup_free="$(free_bytes_at "$(setting BACKUP_DIRECTORY)")"
  needed=$((SOURCE_BYTES_TOTAL + SOURCE_BYTES_TOTAL / 10))
  if [ -z "$backup_free" ]; then
    block "cannot read the free space at $(setting BACKUP_DIRECTORY)"
  elif [ "$backup_free" -ge "$needed" ]; then
    ok "backup folder: $(gigabytes "$backup_free") GB free, the copies need $(gigabytes "$SOURCE_BYTES_TOTAL") GB plus a tenth"
  else
    block "backup folder: $(gigabytes "$backup_free") GB free, the copies need $(gigabytes "$needed") GB"
  fi
  postgres_free="$(free_bytes_at "$(setting POSTGRES_DATA_DIRECTORY)")"
  needed="$(awk -v g="$(setting POSTGRES_SPACE_NEEDED_GIGABYTES)" 'BEGIN { printf "%d", g * 1073741824 }')"
  if [ -z "$postgres_free" ]; then
    block "cannot read the free space at $(setting POSTGRES_DATA_DIRECTORY)"
  elif [ "$(device_of "$(setting BACKUP_DIRECTORY)")" = "$(device_of "$(setting POSTGRES_DATA_DIRECTORY)")" ]; then
    needed=$((needed + SOURCE_BYTES_TOTAL + SOURCE_BYTES_TOTAL / 10))
    if [ "$postgres_free" -ge "$needed" ]; then ok "copies and Postgres share a disk with $(gigabytes "$postgres_free") GB free, enough for both"; else block "copies and Postgres share a disk with $(gigabytes "$postgres_free") GB free; together they need $(gigabytes "$needed") GB"; fi
  elif [ "$postgres_free" -ge "$needed" ]; then
    ok "Postgres data: $(gigabytes "$postgres_free") GB free, $(setting POSTGRES_SPACE_NEEDED_GIGABYTES) GB needed"
  else
    block "Postgres data: $(gigabytes "$postgres_free") GB free, $(setting POSTGRES_SPACE_NEEDED_GIGABYTES) GB needed"
  fi
}

check_healthcheck() {
  local config unit
  config="$(setting HEALTHCHECK_CONFIG)"
  [ -n "$config" ] || { warn "HEALTHCHECK_CONFIG is not set, so no healthcheck entry is checked"; return; }
  [ -f "$config" ] || { block "no healthcheck config at $config"; return; }
  while IFS= read -r unit; do
    [ -n "$unit" ] || continue
    if grep -qE "^[[:space:]]*unit:[[:space:]]*${unit%.service}[[:space:]]*$" "$config"; then
      block "healthcheck still checks ${unit%.service}; take it out of $config and deploy healthcheck before stop-standalone"
    fi
  done < <(standalone_units_to_stop)
}

# standalone_units_to_stop prints every STORE unit and UNIT_TO_STOP unit.
standalone_units_to_stop() {
  local record
  each_store print_store_unit
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    split_fields "$record"
    printf '%s\n' "${FIELDS[0]}"
  done < <(records UNIT_TO_STOP)
}
print_store_unit() { [ -n "$STORE_UNIT" ] && printf '%s\n' "$STORE_UNIT"; return 0; }

check_drop_ins() {
  local file variable count=0
  while IFS=$'\t' read -r file variable; do
    [ -n "$file" ] || continue
    count=$((count + 1))
    if [ "$variable" = "(unreadable)" ]; then warn "cannot read the bridge drop-in $file"; continue; fi
    case "$file" in
      file-store.conf|reference-store.conf|session-actions.conf|chat-links.conf|local.conf)
        ok "drop-in $file sets $variable, which this build refuses; deploy.sh removes or rewrites $file" ;;
      *)
        if is_done configure; then block "drop-in $file sets $variable, which this build refuses"; else warn "drop-in $file sets $variable, which this build refuses; configure takes it out"; fi ;;
    esac
  done < <(refused_drop_in_variables)
  [ "$count" -gt 0 ] || ok "no bridge drop-in sets a variable this build refuses"
}

check_secrets() {
  local record target file variable
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    split_fields "$record"
    target="${FIELDS[0]}" file="${FIELDS[1]}" variable="${FIELDS[2]}"
    if [ ! -e "$file" ] && ! sudo -n test -e "$file" 2>/dev/null; then
      block "secret $target: no source file $file"
    elif value="$(value_from_file "$file" "$variable")" && [ -n "$value" ]; then
      ok "secret $target comes from $variable in $file"
    else
      block "secret $target: $file has no $variable"
    fi
  done < <(records SECRET)
  unset value
}

check_callers() {
  local pattern
  pattern="$(absorbed_port_pattern)"
  [ -n "$pattern" ] || return
  say "  Callers that still name an absorbed store's port (each needs switching or retiring):"
  if [ -n "$(setting NGINX_SITES_DIRECTORY)" ] && [ -d "$(setting NGINX_SITES_DIRECTORY)" ]; then
    grep -rnoE "proxy_pass[^;]*$pattern" "$(setting NGINX_SITES_DIRECTORY)" 2>/dev/null | sed 's/^/    nginx: /' | sed -E 's/[^0-9]$//' | sort -u
  fi
  if [ -n "$(setting CALLER_UNIT_DIRECTORY)" ] && [ -d "$(setting CALLER_UNIT_DIRECTORY)" ]; then
    local stopped
    stopped="$(standalone_units_to_stop)"
    grep -rlE "$pattern" "$(setting CALLER_UNIT_DIRECTORY)" 2>/dev/null | while IFS= read -r file; do
      # A unit that stops in the landing, and a copy kept beside a unit, call nobody.
      case "$file" in *.bak*|*.backup*|*.orig) continue ;; esac
      unit="${file#"$(setting CALLER_UNIT_DIRECTORY)"/}"
      unit="${unit%%/*}"
      unit="${unit%.d}"
      grep -qxF "$unit" <<< "$stopped" && continue
      printf '    unit file: %s\n' "$file"
    done | sort -u
  fi
  if [ -n "$(setting CALLER_PROGRAMS_DIRECTORY)" ] && [ -d "$(setting CALLER_PROGRAMS_DIRECTORY)" ]; then
    local program
    for program in "$(setting CALLER_PROGRAMS_DIRECTORY)"/*; do
      [ -f "$program" ] || continue
      if LC_ALL=C grep -aqE "$pattern" "$program" 2>/dev/null; then printf '    program: %s\n' "$program"; fi
    done
  fi
  if [ -n "$(setting CALLER_REPOSITORIES_DIRECTORY)" ] && [ -d "$(setting CALLER_REPOSITORIES_DIRECTORY)" ]; then
    local repository
    for repository in "$(setting CALLER_REPOSITORIES_DIRECTORY)"/*/; do
      repository="${repository%/}"
      case "$(basename "$repository")" in *-wt-*) continue ;; esac
      is_absorbed_repository "$(basename "$repository")" && continue
      if grep -rqE --exclude-dir=node_modules --exclude-dir=.git --exclude-dir=dist "$pattern" "$repository" 2>/dev/null; then
        printf '    repository: %s\n' "$repository"
      fi
    done
  fi
  if [ -n "$(setting SCHEDULER_JOBS_URL)" ]; then
    curl -sS --max-time 10 "$(setting SCHEDULER_JOBS_URL)" 2>/dev/null |
      jq -r --arg pattern "$pattern" '.[]? | select(((.command // "") + " " + (.prompt // "")) | test($pattern)) | "    scheduler job: scheduler_job_\(.id | tostring | ("000000" + .)[-6:]) \(.name)"' 2>/dev/null
  fi
}

# check_nginx_site_installers: each NGINX_SITE_INSTALL names a script that
# switch-callers can run.
check_nginx_site_installers() {
  local record installer
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    split_fields "$record"
    installer="${FIELDS[0]}/${FIELDS[1]%% *}"
    if [ -x "$installer" ]; then ok "nginx site installer $installer"; else block "nginx site installer $installer is missing or not executable"; fi
  done < <(records NGINX_SITE_INSTALL)
}

# is_absorbed_repository: a repository the branch absorbed (FROZEN_REPOSITORY)
# or one retired already (SKIP_REPOSITORY) is not a caller to switch.
is_absorbed_repository() { # <name>
  local record
  while IFS= read -r record; do
    [ "$record" = "$1" ] && return 0
  done < <(records FROZEN_REPOSITORY; records SKIP_REPOSITORY)
  return 1
}

check_freeze() {
  local started name repository_id deployed_at url
  started="$(setting FREEZE_STARTED_AT)"
  url="$(setting REPO_STORE_URL)"
  if [ -z "$started" ] || [ -z "$url" ]; then
    warn "FREEZE_STARTED_AT or REPO_STORE_URL is not set, so the deploy freeze is not checked"
    return
  fi
  while IFS= read -r name; do
    [ -n "$name" ] || continue
    repository_id="$(curl -sS --max-time 10 "$url/repos/by-name/$name" 2>/dev/null | jq -r '.id // empty' 2>/dev/null)"
    [ -n "$repository_id" ] || { warn "repo-store does not know $name"; continue; }
    deployed_at="$(curl -sS --max-time 10 "$url/deployments?repo_id=$repository_id&limit=1" 2>/dev/null | jq -r '(.[0] // .deployments[0] // {}) | .deployed_at // empty' 2>/dev/null)"
    if [ -n "$deployed_at" ] && [ "${deployed_at%%.*}" -gt "$started" ] 2>/dev/null; then
      block "$name was deployed after the freeze began"
    fi
  done < <(records FROZEN_REPOSITORY)
  ok "no frozen repository was deployed after the freeze began (or none could be read)"
}

check_known_blockers() {
  local record path rows
  # A NUL character: Postgres text refuses it, so the notes import writes
  # U+FFFD in its place and names each row it changed; the backup keeps the
  # original bytes.
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    read_store "$record"
    [ "$STORE_COMMAND" = import-noteboard ] || continue
    path="$(source_entries | head -n 1 | cut -f2)"
    [ -f "$path" ] || continue
    rows="$(sqlite3 -readonly "$path" "SELECT (SELECT count(*) FROM items WHERE instr(title, char(0)) > 0 OR instr(body, char(0)) > 0) + (SELECT count(*) FROM item_revisions WHERE instr(title, char(0)) > 0 OR instr(body, char(0)) > 0)" 2>/dev/null)"
    if [ "${rows:-0}" != 0 ]; then warn "$STORE_NAME: $rows rows hold a NUL character; import-noteboard writes U+FFFD in its place and names each row"; else ok "$STORE_NAME: no row holds a NUL character"; fi
  done < <(records STORE)
}

phase_check() {
  SOURCE_BYTES_TOTAL=0
  say "Landing check for $(setting LANDING_NAME), read-only"
  step "tools"; check_tools
  step "the landing binary"; check_binary
  step "Postgres"; check_postgres
  step "sources"; each_store check_store_sources
  step "disk"; check_disk
  step "healthcheck"; check_healthcheck
  step "bridge drop-ins"; check_drop_ins
  step "secrets"; check_secrets
  step "known blockers"; check_known_blockers
  step "scheduler job rewrites"; check_scheduler_job_rewrites
  step "narrow service principals"; check_narrow_service_principals
  step "host prompt rewrites"; check_prompt_section_rewrites
  step "the operator's way in"; check_sign_in_way_in
  step "deploy freeze"; check_freeze
  step "nginx site installers"; check_nginx_site_installers
  step "callers"; check_callers
  say ""
  say "$FINDINGS_BLOCKING blocking, $FINDINGS_WARNING warnings"
  [ "$FINDINGS_BLOCKING" -eq 0 ]
}

# ---------------------------------------------------------------------------
# backup

backup_store() {
  local flag path copy scope
  [ -n "$STORE_SOURCES" ] || return 0
  scope="$(setting STANDALONE_UNIT_SCOPE)"
  if [ -n "$STORE_UNIT" ] && standalone_services_here && [ "$(unit_state "$scope" "$STORE_UNIT")" = active ]; then
    if [ -n "$CONFIRMED" ]; then fail "$STORE_UNIT is running: a copy now would miss its later writes; run stop-standalone first"; fi
    say "  note: $STORE_UNIT is running now; stop-standalone must come first"
  fi
  while IFS=$'\t' read -r flag path; do
    copy="$(copy_path_of "$path")"
    if [ -f "$copy" ] && is_done "backup-$STORE_NAME-$(basename "$path")"; then
      say "  kept: $copy (made $(done_time "backup-$STORE_NAME-$(basename "$path")"))"
      continue
    fi
    plan_or_do "copy $path ($(gigabytes "$(bytes_of "$path")") GB) to $copy with sqlite3 .backup" backup_file "$path" "$copy"
  done < <(source_entries)
}

backup_file() { # <source> <copy>
  mkdir -p "$(dirname "$2")" || return 1
  rm -f "$2" "$2-wal" "$2-shm"
  sqlite3 -readonly "$1" ".backup '$2'" || return 1
  [ "$(sqlite3 -readonly "$2" 'PRAGMA quick_check' | head -n 1)" = ok ] || { say "quick_check of $2 failed"; return 1; }
  mark_done "backup-$STORE_NAME-$(basename "$1")" "$(stat -c %s "$2") bytes"
  say "    $(gigabytes "$(stat -c %s "$2")") GB, quick_check ok"
}

backup_configuration() {
  local target
  target="$(state_directory)/configuration-before"
  if [ -d "$target" ]; then say "  kept: configuration copies in $target"; return; fi
  plan_or_do "copy the bridge binary, its drop-in folder, the nginx sites and the caller unit folder into $target" copy_configuration "$target"
}

copy_configuration() { # <target>
  local scope
  scope="$(setting BRIDGE_UNIT_SCOPE)"
  mkdir -p "$1"
  # A bridge never started on this host (a rehearsal's first run) has no
  # drop-in folder yet; an empty copy says so to rollback.
  if [ -d "$(setting BRIDGE_DROP_IN_DIRECTORY)" ] || as_owner_of_scope "$scope" test -d "$(setting BRIDGE_DROP_IN_DIRECTORY)"; then
    as_owner_of_scope "$scope" cp -a "$(setting BRIDGE_DROP_IN_DIRECTORY)" "$1/bridge-drop-ins" || return 1
  else
    mkdir -p "$1/bridge-drop-ins" || return 1
  fi
  if [ -n "$(setting BRIDGE_BINARY)" ] && [ -f "$(setting BRIDGE_BINARY)" ]; then as_owner_of_scope "$scope" cp -a "$(setting BRIDGE_BINARY)" "$1/bridge-binary" || return 1; fi
  if [ -n "$(setting NGINX_SITES_DIRECTORY)" ] && [ -d "$(setting NGINX_SITES_DIRECTORY)" ]; then sudo -n cp -aL "$(setting NGINX_SITES_DIRECTORY)" "$1/nginx-sites" || return 1; fi
  if [ -n "$(setting CALLER_UNIT_DIRECTORY)" ] && [ -d "$(setting CALLER_UNIT_DIRECTORY)" ]; then cp -a "$(setting CALLER_UNIT_DIRECTORY)" "$1/caller-units" || return 1; fi
  if [ "$scope" = system ] || [ -d "$1/nginx-sites" ]; then sudo -n chown -R "$(id -u):$(id -g)" "$1" || return 1; fi
  chmod 700 "$1"
}

# job_programs_deploy_installs prints the name of each program and script
# deploy.sh installs into the programs folder (scripts/job-programs.txt and
# scripts/job-scripts.txt).
job_programs_deploy_installs() {
  local package
  while IFS= read -r package; do
    case "$package" in ''|'#'*) continue ;; esac
    basename "$package"
  done < <(cat "$SCRIPT_REPOSITORY/scripts/job-programs.txt" "$SCRIPT_REPOSITORY/scripts/job-scripts.txt")
}

# backup_programs keeps the programs deploy.sh will replace, so rollback can
# put them back: deploy.sh keeps its own copy too, but only until five more
# deploys have run.
backup_programs() {
  local target
  [ -n "$(setting CALLER_PROGRAMS_DIRECTORY)" ] || return 0
  target="$(state_directory)/programs-before"
  if [ -d "$target" ]; then say "  kept: programs in $target"; return; fi
  plan_or_do "copy the programs deploy.sh will replace in $(setting CALLER_PROGRAMS_DIRECTORY) into $target" copy_programs "$target"
}

copy_programs() { # <target>
  local name
  mkdir -p "$1" || return 1
  while IFS= read -r name; do
    if [ -f "$(setting CALLER_PROGRAMS_DIRECTORY)/$name" ]; then cp -p "$(setting CALLER_PROGRAMS_DIRECTORY)/$name" "$1/" || return 1; fi
  done < <(job_programs_deploy_installs)
}

phase_backup() {
  say "Backups for $(setting LANDING_NAME) into $(setting BACKUP_DIRECTORY)"
  backup_configuration
  backup_programs
  each_store backup_store "$GROUP"
  finish_plan
}

# ---------------------------------------------------------------------------
# stop-standalone

phase_stop_standalone() {
  local scope record unit
  scope="$(setting STANDALONE_UNIT_SCOPE)"
  if [ -n "$(setting HEALTHCHECK_CONFIG)" ]; then
    FINDINGS_BLOCKING=0
    check_healthcheck >/dev/null
    [ "$FINDINGS_BLOCKING" -eq 0 ] || { check_healthcheck; fail "healthcheck would start these units again; take them out first"; }
  fi
  say "Stopping the $GROUP group for $(setting LANDING_NAME)"
  if [ "$GROUP" = after ] && ! standalone_services_here; then
    say "  this host runs no standalone service (STANDALONE_SERVICES_ON_THIS_HOST=no): its sources are copies, so no store unit stops"
    [ -n "$CONFIRMED" ] && mark_done "stop-$GROUP"
    finish_plan
    return
  fi
  if [ "$GROUP" = before ]; then
    say "  The way in is checked first: sign-in-store stops in this group, so the operator signs in now,"
    say "  with a link made the way it is made today, and that session is imported with the rest."
    plan_or_do "make a sign-in link through today's path and wait for the operator to sign in with it and type $SIGN_IN_ANSWER" confirm_operator_signs_in standalone
    while IFS= read -r record; do
      [ -n "$record" ] || continue
      split_fields "$record"
      plan_or_do "pause ${FIELDS[0]} (${FIELDS[1]})" unit_command "${FIELDS[1]}" stop "${FIELDS[0]}"
    done < <(records PAUSE_UNIT)
    if standalone_services_here || unit_exists "$(setting BRIDGE_UNIT_SCOPE)" "$(setting BRIDGE_UNIT)"; then
      say "  The bridge stops next. Every bridge session ends, this one too if it runs inside one."
      plan_or_do "stop $(setting BRIDGE_UNIT) ($(setting BRIDGE_UNIT_SCOPE))" unit_command "$(setting BRIDGE_UNIT_SCOPE)" stop "$(setting BRIDGE_UNIT)"
    else
      say "  no unit $(setting BRIDGE_UNIT) on this host yet, so no bridge to stop"
    fi
    if ! standalone_services_here; then
      say "  this host runs no standalone service (STANDALONE_SERVICES_ON_THIS_HOST=no): its sources are copies, so no store unit stops"
      [ -n "$CONFIRMED" ] && mark_done "stop-$GROUP"
      finish_plan
      return
    fi
    while IFS= read -r record; do
      [ -n "$record" ] || continue
      split_fields "$record"
      unit="${FIELDS[0]}"
      plan_or_do "stop and disable $unit" unit_command "$scope" disable --now "$unit"
    done < <(records UNIT_TO_STOP)
  fi
  each_store stop_store_unit "$GROUP"
  [ -n "$CONFIRMED" ] && mark_done "stop-$GROUP"
  finish_plan
}

stop_store_unit() {
  [ -n "$STORE_UNIT" ] || return 0
  plan_or_do "stop and disable $STORE_UNIT ($STORE_NAME)" unit_command "$(setting STANDALONE_UNIT_SCOPE)" disable --now "$STORE_UNIT"
}

# ---------------------------------------------------------------------------
# import

# import_environment prints the environment an import runs with: the server's
# settings drop-in values (the folders blobs are carried into) and nothing
# else of this shell, since the server refuses an undeclared LLMBRIDGE_
# variable. The Postgres URL is added by run_import.
import_environment() {
  printf 'HOME=%s\nPATH=%s\n' "$HOME" "$PATH"
  records BRIDGE_SETTING
}

run_import() {
  local -a arguments=() extra=() environment=()
  local flag path copy output line
  while IFS=$'\t' read -r flag path; do
    copy="$(copy_path_of "$path")"
    [ -f "$copy" ] || return 1
    arguments+=("$flag" "$copy")
  done < <(source_entries)
  read -r -a extra <<< "${STORE_ARGUMENTS//\{owner\}/$(setting RECORD_OWNER_PRINCIPAL_ID)}"
  arguments+=("${extra[@]}")
  while IFS= read -r line; do [ -n "$line" ] && environment+=("$line"); done < <(import_environment)
  environment+=("LLMBRIDGE_POSTGRES_URL=$(postgres_url)")
  mkdir -p "$(state_directory)/imports"
  output="$(state_directory)/imports/$STORE_NAME.out"
  say "    $STORE_COMMAND ${arguments[*]}"
  local started=$SECONDS
  if ! env -i "${environment[@]}" "$(setting LANDING_SERVER_BINARY)" "$STORE_COMMAND" "${arguments[@]}" > "$output" 2>&1; then
    sed 's/^/    | /' "$output"
    return 1
  fi
  sed 's/^/    | /' "$output"
  say "    took $((SECONDS - started)) s"
  step "row counts for $STORE_NAME, copy against Postgres"
  if ! compare_counts; then
    say "    the counts differ; the import is recorded but this store needs a look before start"
    mark_done "import-$STORE_NAME" "took $((SECONDS - started)) s; counts DIFFER"
    return 0
  fi
  mark_done "import-$STORE_NAME" "took $((SECONDS - started)) s; counts equal"
}

recheck_import_counts() {
  step "row counts for $STORE_NAME, copy against Postgres, checked again"
  if compare_counts; then
    mark_done "import-$STORE_NAME" "$(cut -d' ' -f2- "$(state_directory)/done/import-$STORE_NAME" | sed 's/counts DIFFER/counts equal when checked again/')"
  else
    say "    the counts still differ"
  fi
}

import_store() {
  [ -n "$STORE_COMMAND" ] || return 0
  if is_done "import-$STORE_NAME"; then
    refuse_import_older_than_its_copy
    say "  done before: $STORE_NAME ($(cat "$(state_directory)/done/import-$STORE_NAME"))"
    if grep -q 'counts DIFFER' "$(state_directory)/done/import-$STORE_NAME"; then
      # Checked again, not imported again (the import refuses a module that
      # holds rows): after the settings name a table left behind on purpose,
      # or after a fault in the count itself. Only before start: after it,
      # the bridge's own writes make a count differ.
      if is_done start; then
        say "    its counts differed, and the bridge has run since $(done_time start), so they cannot be checked again exactly"
      else
        plan_or_do "check $STORE_NAME's counts again, copy against Postgres" recheck_import_counts
      fi
    fi
    return 0
  fi
  if [ -n "$CONFIRMED" ] && [ -n "$STORE_UNIT" ] && standalone_services_here && [ "$(unit_state "$(setting STANDALONE_UNIT_SCOPE)" "$STORE_UNIT")" = active ]; then
    fail "$STORE_UNIT still runs; stop it before importing $STORE_NAME"
  fi
  plan_or_do "import $STORE_NAME with $STORE_COMMAND into schema(s) $STORE_SCHEMAS" run_import
}

check_import_order() {
  local record seen=" " command
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    read_store "$record"
    command="$STORE_COMMAND"
    case "$command" in
      import-noteboard) [[ "$seen" == *" import-issues "* ]] || fail "import-issues must come before import-noteboard" ;;
      import-bridge-database) [[ "$seen" == *" import-session-log "* ]] || fail "import-session-log must come before import-bridge-database" ;;
      import-photos|import-possessions|import-online-activity) [[ "$seen" == *" import-files "* ]] || fail "import-files must come before $command, which adds rows to the files module" ;;
    esac
    if [[ "$STORE_ARGUMENTS" == *"{owner}"* ]] || [[ "$STORE_ARGUMENTS" == *"-owner"* ]]; then
      [[ "$seen" == *" import-principals "* ]] || fail "import-principals must come before $command, which checks its owner there"
    fi
    seen+="$command "
  done < <(records STORE)
}

# postgres_configuration_wanted answers whether configure-postgres has
# anything to do on this host.
postgres_configuration_wanted() {
  { [ -n "$(setting POSTGRES_CONFIGURATION_FILE)" ] && records POSTGRES_SETTING | grep -q .; } || [ "$(setting POSTGRES_GRANT_DUMP_RIGHTS)" = yes ]
}

phase_import() {
  check_import_order
  if [ -n "$CONFIRMED" ] && postgres_configuration_wanted && ! is_done configure-postgres; then
    fail "run configure-postgres first: the imports must run on the Postgres settings the bridge will run on, not the package defaults"
  fi
  say "Imports of the $GROUP group for $(setting LANDING_NAME), in order"
  each_store import_store "$GROUP"
  finish_plan
}

# ---------------------------------------------------------------------------
# configure

write_root_file() { # <path> <mode>; content on stdin
  local temporary
  [ -n "$RUN_DIRECTORY" ] || fail "no run folder for a file to install"
  temporary="$RUN_DIRECTORY/file.$RANDOM"
  cat > "$temporary"
  sudo -n install -m "$2" -o root -g root "$temporary" "$1"
  rm -f "$temporary"
}

write_user_or_root_file() { # <scope> <path> <mode>; content on stdin
  if [ "$1" = system ]; then write_root_file "$2" "$3"; else
    mkdir -p "$(dirname "$2")"
    ( umask 077; cat > "$2" ); chmod "$3" "$2"
  fi
}

# write_postgres_configuration writes POSTGRES_SETTING into the cluster's
# conf.d file, restarts the cluster (max_connections and shared_buffers take
# effect only then), and reads each back.
write_postgres_configuration() {
  local record
  [ -n "$(setting POSTGRES_UNIT)" ] || { say "POSTGRES_UNIT is not set, so the cluster cannot be restarted"; return 1; }
  {
    printf '# Written by land-consolidation.sh from the landing settings file (POSTGRES_SETTING).\n'
    while IFS= read -r record; do
      [ -n "$record" ] || continue
      split_fields "$record"
      printf "%s = '%s'\n" "${FIELDS[0]}" "${FIELDS[1]}"
    done < <(records POSTGRES_SETTING)
  } | write_user_or_root_file "${SETTING[POSTGRES_UNIT_SCOPE]:-system}" "$(setting POSTGRES_CONFIGURATION_FILE)" 644 || return 1
  unit_command "${SETTING[POSTGRES_UNIT_SCOPE]:-system}" restart "$(setting POSTGRES_UNIT)" || return 1
  local deadline=$((SECONDS + 60))
  until postgres_query 'SELECT 1' >/dev/null 2>&1; do
    [ "$SECONDS" -lt "$deadline" ] || { say "Postgres does not answer after its restart"; return 1; }
    sleep 2
  done
  FINDINGS_WARNING=0 FINDINGS_BLOCKING=0
  check_postgres_settings
  [ "$FINDINGS_WARNING" -eq 0 ] && [ "$FINDINGS_BLOCKING" -eq 0 ] || { say "Postgres did not take every setting"; return 1; }
}

# grant_dump_rights lets the login the bridge uses create databases (the
# restore check's scratch database) and read past row-level security (the
# connected-records stores force it, and pg_dump refuses such a table
# without it), end the autovacuum workers that hold a freshly restored
# scratch database (pg_signal_autovacuum_worker, Postgres 18), and find the disk
# Postgres is on, whose room the restore check looks at first
# (pg_read_all_settings), which only a superuser may grant: as the superuser
# POSTGRES_SUPERUSER_URL_FILE names (a cluster this user runs), or else as
# the cluster's postgres account.
grant_dump_rights() {
  local login superuser_url_file
  login="$(postgres_query 'SELECT current_user')" || return 1
  [[ "$login" =~ ^[a-z_][a-z0-9_]*$ ]] || { say "the login name $login is not a plain name"; return 1; }
  superuser_url_file="$(setting POSTGRES_SUPERUSER_URL_FILE)"
  if [ -n "$superuser_url_file" ]; then
    [ -r "$superuser_url_file" ] || { say "cannot read POSTGRES_SUPERUSER_URL_FILE $superuser_url_file"; return 1; }
    psql -X -q -v ON_ERROR_STOP=1 -d "$(head -n 1 "$superuser_url_file")" -c "ALTER ROLE $login CREATEDB BYPASSRLS" -c "GRANT pg_signal_autovacuum_worker, pg_read_all_settings TO $login"
  else
    sudo -n -u postgres psql -X -q -v ON_ERROR_STOP=1 -c "ALTER ROLE $login CREATEDB BYPASSRLS" -c "GRANT pg_signal_autovacuum_worker, pg_read_all_settings TO $login"
  fi
}

remove_refused_variables() { # <drop-in file name>
  local file refused
  file="$(setting BRIDGE_DROP_IN_DIRECTORY)/$1"
  refused="$(refused_drop_in_variables | awk -F'\t' -v f="$1" '$1 == f { print $2 }' | paste -sd'|')"
  [ -n "$refused" ] || return 0
  if [ "$(setting BRIDGE_UNIT_SCOPE)" = system ]; then
    sudo -n cat "$file" | grep -vE "^Environment=\"?($refused)=" | write_root_file "$file" "$(sudo -n stat -c %a "$file")"
  else
    local content
    content="$(grep -vE "^Environment=\"?($refused)=" "$file")"
    printf '%s\n' "$content" > "$file"
  fi
}

write_settings_drop_in() {
  {
    printf '# Written by land-consolidation.sh for %s. Settings the consolidated server\n' "$(setting LANDING_NAME)"
    printf '# reads; no secrets (those are in %s).\n[Service]\n' "$(setting BRIDGE_SECRETS_FILE)"
    records BRIDGE_SETTING | while IFS= read -r line; do [ -n "$line" ] && printf 'Environment="%s"\n' "$line"; done
    printf 'EnvironmentFile=%s\n' "$(setting BRIDGE_SECRETS_FILE)"
  } | write_user_or_root_file "$(setting BRIDGE_UNIT_SCOPE)" "$(setting BRIDGE_DROP_IN_DIRECTORY)/$(setting BRIDGE_SETTINGS_DROP_IN)" 644
}

write_secrets_file() {
  local record target file variable value
  [ -n "$RUN_DIRECTORY" ] || fail "no run folder for the secrets file"
  {
    printf '# Written by land-consolidation.sh. Host-local, mode 600; never commit or print it.\n'
    printf 'LLMBRIDGE_POSTGRES_URL=%s\n' "$(postgres_url)"
    while IFS= read -r record; do
      [ -n "$record" ] || continue
      split_fields "$record"
      target="${FIELDS[0]}" file="${FIELDS[1]}" variable="${FIELDS[2]}"
      value="$(value_from_file "$file" "$variable")" || return 1
      [ -n "$value" ] || return 1
      printf '%s=%s\n' "$target" "$value"
    done < <(records SECRET)
  } > "$RUN_DIRECTORY/secrets" || { say "a secret source could not be read"; return 1; }
  mkdir -p "$(dirname "$(setting BRIDGE_SECRETS_FILE)")"
  install -m 600 "$RUN_DIRECTORY/secrets" "$(setting BRIDGE_SECRETS_FILE)"
  rm -f "$RUN_DIRECTORY/secrets"
}

daemon_reload() { unit_command "$(setting BRIDGE_UNIT_SCOPE)" daemon-reload; }

# phase_configure_postgres runs between stop-standalone and import, so every
# import runs on the connections and memory the bridge will have.
phase_configure_postgres() {
  say "Postgres settings for $(setting LANDING_NAME)"
  if [ -n "$CONFIRMED" ]; then
    is_done stop-before || fail "run stop-standalone first: the cluster restarts, and nothing may hold a connection then"
    if compgen -G "$(state_directory)/done/import-*" >/dev/null; then
      say "  note: imports ran before this phase, on the settings Postgres had then"
    fi
  fi
  if [ -n "$(setting POSTGRES_CONFIGURATION_FILE)" ] && records POSTGRES_SETTING | grep -q .; then
    plan_or_do "write $(records POSTGRES_SETTING | grep -c .) Postgres settings into $(setting POSTGRES_CONFIGURATION_FILE) and restart $(setting POSTGRES_UNIT) (the bridge is stopped, so nothing holds a connection)" write_postgres_configuration
  else
    say "  no POSTGRES_SETTING and POSTGRES_CONFIGURATION_FILE, so Postgres keeps the settings it has"
  fi
  if [ "$(setting POSTGRES_GRANT_DUMP_RIGHTS)" = yes ]; then
    plan_or_do "let the Postgres login create databases and read past row-level security, for postgres-dump and postgres-restore-check" grant_dump_rights
  fi
  [ -n "$CONFIRMED" ] && mark_done configure-postgres
  finish_plan
}

phase_configure() {
  local file variable
  say "Bridge unit settings for $(setting LANDING_NAME)"
  [ -d "$(state_directory)/configuration-before" ] || [ -z "$CONFIRMED" ] || fail "run backup first: it keeps the drop-ins configure changes"
  while IFS=$'\t' read -r file variable; do
    [ -n "$file" ] || continue
    case "$file" in
      file-store.conf|reference-store.conf|session-actions.conf|chat-links.conf|local.conf)
        say "  left for deploy.sh: $file ($variable)" ;;
      *) plan_or_do "take $variable out of $file" remove_refused_variables "$file" ;;
    esac
  done < <(refused_drop_in_variables | sort -u)
  plan_or_do "write the secrets file $(setting BRIDGE_SECRETS_FILE), mode 600 (the Postgres URL and $(records SECRET | grep -c .) secrets, never printed)" write_secrets_file
  plan_or_do "write the drop-in $(setting BRIDGE_SETTINGS_DROP_IN) with $(records BRIDGE_SETTING | grep -c .) settings" write_settings_drop_in
  plan_or_do "reload the unit files" daemon_reload
  [ -n "$CONFIRMED" ] && mark_done configure
  finish_plan
}

# ---------------------------------------------------------------------------
# start

wait_for_health() { # <seconds>
  local deadline=$((SECONDS + $1))
  while [ "$SECONDS" -lt "$deadline" ]; do
    if [ "$(bridge_status /self)" = 200 ]; then return 0; fi
    sleep 3
  done
  return 1
}

run_start_command() {
  local log offset=0 deadline outcome="" token source
  log="$(setting BRIDGE_START_LOG)"
  [ -n "$log" ] && [ -f "$log" ] && offset="$(stat -c %s "$log")"
  source="$(setting AUTH_STORE_TOKEN_SOURCE)"
  if [ -n "$source" ]; then
    split_fields "$source"
    token="$(value_from_file "${FIELDS[0]}" "${FIELDS[1]}")" || { say "cannot read the auth-store token from ${FIELDS[0]}"; return 1; }
    export AUTH_STORE_TOKEN="$token"
  fi
  DEPLOY_SKIP_IDLE_WAIT="consolidation landing: the bridge is already stopped" "$(setting BRIDGE_START_COMMAND)" || return 1
  unset AUTH_STORE_TOKEN
  if [ -n "$log" ]; then
    say "    following $log"
    deadline=$((SECONDS + 7200))
    while [ "$SECONDS" -lt "$deadline" ]; do
      if tail -c +"$((offset + 1))" "$log" 2>/dev/null | grep -qE '^==> Done\.'; then outcome=finished; break; fi
      if tail -c +"$((offset + 1))" "$log" 2>/dev/null | grep -qE 'ROLLING BACK|^ERROR|^FATAL|REFUSING'; then outcome=failed; break; fi
      sleep 5
    done
    tail -c +"$((offset + 1))" "$log" | tail -n 25 | sed 's/^/    | /'
    [ "$outcome" = finished ] || return 1
  fi
  wait_for_health 120 || { say "the bridge does not answer /self as the operator"; return 1; }
}

write_background_drop_in() {
  {
    printf '# Written by land-consolidation.sh: background work, on once nothing standalone runs.\n[Service]\n'
    records BACKGROUND_SETTING | while IFS= read -r line; do [ -n "$line" ] && printf 'Environment="%s"\n' "$line"; done
  } | write_user_or_root_file "$(setting BRIDGE_UNIT_SCOPE)" "$(setting BRIDGE_DROP_IN_DIRECTORY)/$(setting BRIDGE_BACKGROUND_DROP_IN)" 644
}

restart_bridge() {
  unit_command "$(setting BRIDGE_UNIT_SCOPE)" daemon-reload || return 1
  unit_command "$(setting BRIDGE_UNIT_SCOPE)" restart "$(setting BRIDGE_UNIT)" || return 1
  wait_for_health 180
}

phase_start() {
  local record
  if [ -n "$BACKGROUND_WORK" ]; then
    say "Background work for $(setting LANDING_NAME)"
    is_done start || [ -z "$CONFIRMED" ] || fail "start the bridge first"
    is_done stop-after || [ -z "$CONFIRMED" ] || fail "stop the after group first, so nothing runs twice"
    plan_or_do "write $(setting BRIDGE_BACKGROUND_DROP_IN) with $(records BACKGROUND_SETTING | grep -c .) settings" write_background_drop_in
    say "  The restart ends every bridge session again."
    plan_or_do "restart $(setting BRIDGE_UNIT) and wait for it to answer" restart_bridge
    while IFS= read -r record; do
      [ -n "$record" ] || continue
      split_fields "$record"
      plan_or_do "start ${FIELDS[0]} again" unit_command "${FIELDS[1]}" start "${FIELDS[0]}"
    done < <(records PAUSE_UNIT)
    [ -n "$CONFIRMED" ] && mark_done start-background-work
    finish_plan
    return
  fi
  say "Start of the consolidated server for $(setting LANDING_NAME)"
  if [ -n "$CONFIRMED" ]; then
    is_done configure || fail "run configure first"
    each_store require_imported before
  fi
  plan_or_do "run $(setting BRIDGE_START_COMMAND) and wait until it is done and the bridge answers" run_start_command
  [ -n "$CONFIRMED" ] && mark_done start "$(setting BRIDGE_START_COMMAND)"
  say "  Until switch-callers, nobody can sign in with a link: it starts by switching sign-in to the bridge"
  say "  and waits for the operator to sign in through it before it changes anything else."
  finish_plan
}

require_imported() {
  [ -n "$STORE_COMMAND" ] || return 0
  is_done "import-$STORE_NAME" || fail "$STORE_NAME is not imported; the server must not start before every store of the before group is in"
  refuse_import_older_than_its_copy
}

# refuse_import_older_than_its_copy fails when the current store's import was
# made from an earlier copy than the one backup holds now: a rollback let the
# standalone store write again, and backup copied it again, so the module
# misses those writes.
refuse_import_older_than_its_copy() {
  local flag path marker
  while IFS=$'\t' read -r flag path; do
    marker="$(state_directory)/done/backup-$STORE_NAME-$(basename "$path")"
    if [ -f "$marker" ] && [ "$marker" -nt "$(state_directory)/done/import-$STORE_NAME" ]; then
      fail "$STORE_NAME was imported from an earlier copy than backup holds now; drop the imported schemas (rollback --drop-imported-schemas --yes) and import again"
    fi
  done < <(source_entries)
}

# A SCHEDULER_JOB_REWRITE record (<job id> :: <field>, field prompt or
# command) names two host-local files in SCHEDULER_JOB_REWRITE_DIRECTORY:
# scheduler_job_<000000>.<field>.before, the text the job holds today, and
# .after, what switch-callers writes. They are files, not settings lines,
# because a prompt runs to pages and may name host details the repository must
# not hold.
rewrite_file_of() { # <job id> <field> <before|after>
  printf '%s/scheduler_job_%06d.%s.%s' "$(setting SCHEDULER_JOB_REWRITE_DIRECTORY)" "$1" "$2" "$3"
}

# check_scheduler_job_rewrites finds each rewrite's files and, while the
# standalone scheduler answers, says whether the job still holds the text the
# rewrite was written against. A job edited since needs its .after written
# again; switch-callers refuses to overwrite it.
check_scheduler_job_rewrites() {
  local record id field before after job live
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    split_fields "$record"
    id="${FIELDS[0]}" field="${FIELDS[1]}"
    case "$field" in prompt|command) ;; *) block "scheduler_job_$(printf '%06d' "$id"): field is prompt or command, not '$field'"; continue ;; esac
    before="$(rewrite_file_of "$id" "$field" before)" after="$(rewrite_file_of "$id" "$field" after)"
    if [ ! -f "$before" ] || [ ! -f "$after" ]; then block "scheduler_job_$(printf '%06d' "$id"): no $before or $after"; continue; fi
    if [ -z "$(setting SCHEDULER_JOBS_URL)" ]; then ok "scheduler_job_$(printf '%06d' "$id") $field: both files are there"; continue; fi
    if ! job="$(curl -sS --fail --max-time 10 "$(setting SCHEDULER_JOBS_URL)/$id" 2>/dev/null)"; then
      warn "scheduler_job_$(printf '%06d' "$id"): the standalone scheduler does not answer, so its $field is unchecked"
      continue
    fi
    # The x keeps a trailing newline that command substitution would drop.
    live="$(jq -j --arg field "$field" '.[$field] // ""' <<< "$job"; printf x)"
    if [ "$live" = "$(cat "$before"; printf x)" ]; then
      ok "scheduler_job_$(printf '%06d' "$id") $field still matches the text its rewrite was written against"
    else
      block "scheduler_job_$(printf '%06d' "$id") $field changed since $before was taken; write its .after again from the live text"
    fi
  done < <(records SCHEDULER_JOB_REWRITE)
}

# ---------------------------------------------------------------------------
# switch-callers

slug() { printf '%s' "$1" | tr '[:upper:] ' '[:lower:]-' | tr -cd 'a-z0-9-'; }

# A NARROW_SERVICE_PRINCIPAL record (<display name> :: <grant>[,<grant>…],
# each grant relation/resource_type/resource_id) is a service principal that
# is not an administrator and holds only the grants listed. It gets no token
# file: it is for a scheduler job's sessions (SCHEDULER_JOB_SESSION_PRINCIPAL),
# whose agents hold their session's own token for it.
NARROW_GRANT_PATTERN='^[a-z_]+/[a-z_]+/[^/,[:space:]]+$'

check_narrow_service_principals() {
  local record grant names=" "
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    split_fields "$record"
    if [ "${#FIELDS[@]}" -ne 2 ]; then block "NARROW_SERVICE_PRINCIPAL has 2 fields, not ${#FIELDS[@]}: $record"; continue; fi
    names+="${FIELDS[0]} "
    while IFS= read -r grant; do
      [[ "$grant" =~ $NARROW_GRANT_PATTERN ]] || block "${FIELDS[0]}: '$grant' is not relation/resource_type/resource_id"
    done < <(tr ',' '\n' <<< "${FIELDS[1]}")
    ok "${FIELDS[0]}: not an administrator, holding only ${FIELDS[1]}"
  done < <(records NARROW_SERVICE_PRINCIPAL)
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    split_fields "$record"
    if [[ "$names" != *" ${FIELDS[1]} "* ]]; then
      block "scheduler_job_$(printf '%06d' "${FIELDS[0]}") is to run as '${FIELDS[1]}', which no NARROW_SERVICE_PRINCIPAL record names"
    else
      ok "scheduler_job_$(printf '%06d' "${FIELDS[0]}")'s sessions will run as ${FIELDS[1]}"
    fi
  done < <(records SCHEDULER_JOB_SESSION_PRINCIPAL)
}

make_narrow_service_principal() { # <display name> <grants>
  local name="$1" grants="$2" id_file principal_id grant relation resource_type resource_id held
  id_file="$(state_directory)/principals/$(slug "$name")"
  mkdir -p "$(dirname "$id_file")"
  local recorded=0
  principal_id="$(principal_recorded "$id_file")" || recorded=$?
  [ "$recorded" -le 1 ] || return 1
  if [ "$recorded" -ne 0 ]; then
    principal_id="$(bridge POST /principals/principals "$(jq -n --arg name "$name" '{kind: "service", display_name: $name}')" | jq -r '.id')" || return 1
    [[ "$principal_id" == principal_* ]] || return 1
    printf '%s\n' "$principal_id" > "$id_file"
  fi
  held="$(bridge GET "/grants/grants?principal_id=$principal_id")" || return 1
  while IFS= read -r grant; do
    [ -n "$grant" ] || continue
    IFS=/ read -r relation resource_type resource_id <<< "$grant"
    if jq -e --arg r "$relation" --arg t "$resource_type" --arg i "$resource_id" \
        '[(if type == "array" then . else .grants end)[] | select(.relation == $r and .resource_type == $t and .resource_id == $i and (.revoked_at // 0) == 0)] | length > 0' <<< "$held" >/dev/null; then
      continue
    fi
    bridge POST /grants/grants "$(jq -n --arg p "$principal_id" --arg r "$relation" --arg t "$resource_type" --arg i "$resource_id" \
      '{principal_id: $p, relation: $r, resource_type: $t, resource_id: $i, note: "consolidation landing: a narrow principal for one scheduler job"}')" >/dev/null || return 1
  done < <(tr ',' '\n' <<< "$grants")
  say "    $name is $principal_id, holding only $grants"
}

# set_scheduler_job_session_principal makes a job's sessions run as a narrow
# principal made above, by the job's session_principal_id.
set_scheduler_job_session_principal() { # <job id> <narrow principal display name>
  local id_file principal_id job
  id_file="$(state_directory)/principals/$(slug "$2")"
  [ -f "$id_file" ] || { say "    no principal '$2' was made (NARROW_SERVICE_PRINCIPAL)"; return 1; }
  principal_id="$(cat "$id_file")"
  job="$(bridge GET "/scheduler/api/jobs/$1")" || return 1
  if [ "$(jq -r '.session_principal_id // ""' <<< "$job")" = "$principal_id" ]; then
    say "    scheduler_job_$(printf '%06d' "$1") runs as $principal_id already (done before?)"
    return 0
  fi
  bridge PATCH "/scheduler/api/jobs/$1" "$(jq -n --arg p "$principal_id" '{session_principal_id: $p}')" >/dev/null
}

# A PROMPT_SECTION_REWRITE record (<section id> :: body) names two host-local
# files in PROMPT_SECTION_REWRITE_DIRECTORY: prompt_section_<id>.body.before,
# the section's body today, and .after, what switch-callers writes through
# PUT /prompt-sections/{id}. The host prompt names the standalone stores'
# addresses, so it changes in the same sitting as the stores move. Files, not
# settings lines, for the same reasons as the scheduler job rewrites.
prompt_rewrite_file_of() { # <section id> <before|after>
  printf '%s/prompt_section_%s.body.%s' "$(setting PROMPT_SECTION_REWRITE_DIRECTORY)" "$1" "$2"
}

# live_prompt_section <id>: the section as the bridge's prompt source answers
# it, or a failure when no collection holds it.
live_prompt_section() {
  bridge GET /prompt-collections | jq -e --argjson id "$1" '[.[].sections[] | select(.id == $id)] | first // empty'
}

# live_prompt_collection_of_section <id>: the collection view (collection,
# sections, outputs, open drifts) that holds the section.
live_prompt_collection_of_section() {
  bridge GET /prompt-collections | jq -e --argjson id "$1" '[.[] | select(any(.sections[]; .id == $id))] | first // empty'
}

# prompt_outputs_not_rendered <collection view or render result>: one line per
# enabled rendered file that does not hold the collection's current render.
prompt_outputs_not_rendered() {
  jq -r '(.view // .) | .outputs // [] | .[] | select(.enabled and (.matches_render | not))
    | "\(.path) (\(if .exists_on_disk then (if .drifted then "edited on disk since the last render" else "holds an older render" end) else "does not exist" end))"' <<< "$1"
}

# prompt_outputs_drifted <collection view>: one line per enabled rendered file
# edited on disk since the sections last accounted for it. The bridge saves a
# section and then refuses to render over such a file, so a rewrite would
# leave the section changed and its files not.
prompt_outputs_drifted() {
  jq -r '.outputs // [] | .[] | select(.enabled and .drifted) | .path' <<< "$1"
}

check_prompt_section_rewrites() {
  local record id before after section live
  records PROMPT_SECTION_REWRITE | grep -q . || return 0
  if [ -z "$(setting PROMPT_SECTION_REWRITE_DIRECTORY)" ]; then block "PROMPT_SECTION_REWRITE records need PROMPT_SECTION_REWRITE_DIRECTORY"; return; fi
  make_run_directory
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    split_fields "$record"
    id="${FIELDS[0]}"
    [[ "$id" =~ ^[0-9]+$ ]] || { block "prompt section '$id' is not a number"; continue; }
    [ "${FIELDS[1]:-}" = body ] || { block "prompt section $id: only its body is rewritten, not '${FIELDS[1]:-}'"; continue; }
    before="$(prompt_rewrite_file_of "$id" before)" after="$(prompt_rewrite_file_of "$id" after)"
    if [ ! -f "$before" ] || [ ! -f "$after" ]; then block "prompt section $id: no $before or $after"; continue; fi
    if ! section="$( (live_prompt_section "$id") 2>/dev/null)"; then
      warn "prompt section $id: the bridge's prompt source does not answer it, so its body is unchecked"
      continue
    fi
    live="$(jq -j '.body' <<< "$section"; printf x)"
    check_prompt_section_files "$id"
    if [ "$live" = "$(cat "$before"; printf x)" ]; then
      ok "prompt section $id ($(jq -r .title <<< "$section")) still matches the text its rewrite was written against"
    elif [ "$live" = "$(cat "$after"; printf x)" ]; then
      ok "prompt section $id ($(jq -r .title <<< "$section")) holds its new text already"
    else
      block "prompt section $id ($(jq -r .title <<< "$section")) changed since $before was taken; write its .after again from the live text"
    fi
  done < <(records PROMPT_SECTION_REWRITE)
}

# check_prompt_section_files <id>: the files the section's collection renders
# to. A file that does not exist on this host is where the rehearsal's
# rewrite failed: the database came from another machine, whose home the
# bridge here may not write. A file edited on disk since the last render
# makes the bridge refuse the render after saving the section.
check_prompt_section_files() {
  local collection line
  collection="$( (live_prompt_collection_of_section "$1") 2>/dev/null)" || return 0
  while IFS= read -r line; do
    [ -n "$line" ] && block "prompt section $1: its collection renders to $line, which was edited since the last render; apply or dismiss that drift (dash /files) before switch-callers"
  done < <(prompt_outputs_drifted "$collection")
  while IFS= read -r line; do
    [ -n "$line" ] || continue
    case "$line" in
      *"(does not exist)") warn "prompt section $1: its collection renders to ${line% (does not exist)}, which does not exist on this host; the bridge refuses the rewrite unless that file is inside its home" ;;
    esac
  done < <(prompt_outputs_not_rendered "$collection")
}

# rewrite_prompt_section writes a section's .after body through the bridge,
# keeping its level, title, tags, position and enabled flag, but only while it
# holds the .before body: a section someone edited since is refused. It
# succeeds only when the section holds the new body and every file its
# collection renders to holds the new render; anything short of that is
# named, with what the bridge answered.
rewrite_prompt_section() { # <section id>
  local section before after live collection answer line drifted
  before="$(prompt_rewrite_file_of "$1" before)" after="$(prompt_rewrite_file_of "$1" after)"
  section="$(live_prompt_section "$1")" || { say "    no collection holds prompt section $1"; return 1; }
  collection="$(live_prompt_collection_of_section "$1")" || { say "    no collection holds prompt section $1"; return 1; }
  live="$(jq -j '.body' <<< "$section"; printf x)"
  if [ "$live" = "$(cat "$after"; printf x)" ]; then
    if [ -n "$(prompt_outputs_not_rendered "$collection")" ]; then
      say "    prompt section $1 holds its new body in the database, but these files do not hold it:"
      prompt_outputs_not_rendered "$collection" | sed 's/^/      /'
      say "    render collection $(jq -r .collection.id <<< "$collection") (POST /prompt-collections/$(jq -r .collection.id <<< "$collection")/render, or dash /files) once the cause is fixed"
      return 1
    fi
    say "    prompt section $1 holds its new body already (done before?)"
    return 0
  fi
  if [ "$live" != "$(cat "$before"; printf x)" ]; then
    say "    prompt section $1's body is neither $before nor $after; someone edited it, so it is left alone"
    return 1
  fi
  drifted="$(prompt_outputs_drifted "$collection")"
  if [ -n "$drifted" ]; then
    say "    prompt section $1 is left alone: these files of its collection were edited since the last render, and the bridge would save the section and then refuse to render:"
    printf '%s\n' "$drifted" | sed 's/^/      /'
    say "    apply or dismiss those edits on dash /files first"
    return 1
  fi
  if ! answer="$(bridge PUT "/prompt-sections/$1" "$(jq --rawfile body "$after" \
    '{level, title, body: $body, tags, position, enabled, note: "consolidation landing: the stores moved into llm-bridge-server"}' <<< "$section")" 2>&1)"; then
    say "    the bridge refused prompt section $1:"
    printf '%s\n' "$answer" | sed 's/^/      | /'
    return 1
  fi
  if [ -n "$(jq -r '.refused_reason // ""' <<< "$answer")" ]; then
    say "    prompt section $1 holds its new body, but the bridge did not render its files: $(jq -r .refused_reason <<< "$answer")"
    return 1
  fi
  if [ -n "$(prompt_outputs_not_rendered "$answer")" ]; then
    say "    prompt section $1 holds its new body, but these files do not:"
    while IFS= read -r line; do say "      $line"; done < <(prompt_outputs_not_rendered "$answer")
    return 1
  fi
}

# rewrite_prompt_sections rewrites each PROMPT_SECTION_REWRITE in order and
# stops at the first that fails, saying which were rewritten, which failed,
# and which were not tried, and how to go on: switch-callers again, which
# skips every section that already holds its new body.
rewrite_prompt_sections() {
  local record id rewritten="" remaining="" failed=""
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    split_fields "$record"
    id="${FIELDS[0]}"
    if [ -n "$failed" ]; then remaining+=" $id"; continue; fi
    if [ -z "$CONFIRMED" ]; then
      say "  would: rewrite host prompt section $id's body ($(prompt_rewrite_summary "$id"))"
      continue
    fi
    step "rewrite host prompt section $id's body ($(prompt_rewrite_summary "$id"))"
    if rewrite_prompt_section "$id"; then rewritten+=" $id"; else failed="$id"; fi
  done < <(records PROMPT_SECTION_REWRITE)
  [ -n "$failed" ] || return 0
  say ""
  say "Host prompt rewrites stopped at section $failed."
  say "  rewritten (or already rewritten):${rewritten:- none}"
  say "  failed: $failed (see above)"
  say "  not tried:${remaining:- none}"
  say "  Fix what section $failed names, then run switch-callers --yes again: each step checks what an"
  say "  earlier run did, and a section that already holds its new body and renders it is skipped."
  fail "host prompt section $failed was not rewritten"
}

prompt_rewrite_summary() { # <section id>
  local differences
  differences="$(diff "$(prompt_rewrite_file_of "$1" before)" "$(prompt_rewrite_file_of "$1" after)" 2>/dev/null)"
  printf '%s lines out, %s in; diff -u %s %s' "$(grep -c '^<' <<< "$differences")" "$(grep -c '^>' <<< "$differences")" \
    "$(prompt_rewrite_file_of "$1" before)" "$(prompt_rewrite_file_of "$1" after)"
}

# principal_recorded <id file> prints the principal an earlier run recorded
# in id file, when this bridge still has it. A landing tried again after
# rollback --drop-imported-schemas starts from fresh principals, so a
# recorded id may name nobody; then the file goes and the principal is made
# again.
principal_recorded() {
  local id_file="$1" principal_id status
  [ -f "$id_file" ] || return 1
  principal_id="$(cat "$id_file")"
  status="$(bridge_status "/principals/principals/$principal_id")"
  case "$status" in
    200) printf '%s' "$principal_id" ;;
    404) say "    $principal_id, recorded in $id_file, is not in this bridge's principals (imported again since?); making it again" >&2
         rm -f "$id_file"; return 1 ;;
    *) say "    GET /principals/principals/$principal_id answers $status, so whether $id_file still names a principal is unknown" >&2; return 2 ;;
  esac
}

# token_file_acts_as <token file> <principal id>: whether the file's token
# signs in to this bridge as that principal. A token issued before the
# imports were dropped and made again names a token record that is gone.
token_file_acts_as() {
  local token answer
  token="$(value_from_file "$1" LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN)" || return 1
  [ -n "$token" ] || return 1
  answer="$(curl -sS --fail --max-time 20 -H @- "$(setting BRIDGE_URL)/self" <<< "Authorization: Bearer $token" 2>/dev/null)" || return 1
  [ "$(jq -r '.principal_id // ""' <<< "$answer")" = "$2" ]
}

make_service_principal() { # <display name> <token file> <start sessions as: yes|no> [acts for the records' owner: yes|no]
  local name="$1" token_file="$2" start_as="$3" records_owner="${4:-no}" id_file principal_id response
  id_file="$(state_directory)/principals/$(slug "$name")"
  mkdir -p "$(dirname "$id_file")"
  local recorded=0
  principal_id="$(principal_recorded "$id_file")" || recorded=$?
  [ "$recorded" -le 1 ] || return 1
  if [ "$recorded" -ne 0 ]; then
    principal_id="$(bridge POST /principals/principals "$(jq -n --arg name "$name" '{kind: "service", display_name: $name}')" | jq -r '.id')" || return 1
    [[ "$principal_id" == principal_* ]] || return 1
    printf '%s\n' "$principal_id" > "$id_file"
    bridge PATCH "/principals/principals/$principal_id" '{"is_administrator":true}' >/dev/null || return 1
    if [ "$start_as" = yes ]; then
      bridge POST /grants/grants "$(jq -n --arg p "$principal_id" --arg r "$(setting OPERATOR_PRINCIPAL_ID)" \
        '{principal_id: $p, relation: "can_start_sessions_as", resource_type: "principal", resource_id: $r, note: "consolidation landing: a worker starts sessions as the operator"}')" >/dev/null || return 1
    fi
  fi
  say "    $name is $principal_id"
  if [ -f "$token_file" ]; then
    if token_file_acts_as "$token_file" "$principal_id"; then say "    kept: its token file $token_file, which signs in as $principal_id"; return 0; fi
    say "    its token file $token_file does not sign in as $principal_id; issuing a new token into it"
  fi
  response="$(bridge POST /service-principal-tokens "$(jq -n --arg p "$principal_id" --arg d "consolidation landing: $name" '{principal_id: $p, description: $d}')")" || return 1
  mkdir -p "$(dirname "$token_file")"
  ( umask 077
    {
      printf 'LLM_BRIDGE_URL=%s\n' "$(setting BRIDGE_URL)"
      printf 'LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN=%s\n' "$(jq -r '.token' <<< "$response")"
      [ "$start_as" = yes ] && printf 'LLM_BRIDGE_START_SESSIONS_AS_PRINCIPAL_ID=%s\n' "$(setting OPERATOR_PRINCIPAL_ID)"
      # The connected-records programs write records owned by this principal
      # (recordsaccess), not by the service principal that calls.
      [ "$records_owner" = yes ] && printf 'LLM_BRIDGE_RECORDS_OWNER_PRINCIPAL_ID=%s\n' "$(setting RECORD_OWNER_PRINCIPAL_ID)"
    } > "$token_file" )
  chmod 600 "$token_file"
  say "    its token is in $token_file (mode 600)"
}

disable_scheduler_job() { # <id>
  bridge PATCH "/scheduler/api/jobs/$1" '{"enabled":false}' >/dev/null
}

replace_in_scheduler_job() { # <id> <from> <to>
  local job patch
  job="$(bridge GET "/scheduler/api/jobs/$1")" || return 1
  patch="$(jq --arg from "$2" --arg to "$3" '
    {command, prompt} | with_entries(select(.value != null and (.value | type) == "string" and (.value | contains($from))))
    | map_values(split($from) | join($to))' <<< "$job")" || return 1
  if [ "$patch" = "{}" ]; then say "    scheduler_job_$(printf '%06d' "$1") does not hold that text (done before?)"; return 0; fi
  bridge PATCH "/scheduler/api/jobs/$1" "$patch" >/dev/null
}

# create_scheduler_job makes a shell job unless one of that name exists.
create_scheduler_job() { # <name> <schedule> <command>
  local existing body
  existing="$(bridge GET /scheduler/api/jobs | jq --arg name "$1" '[.[] | select(.name == $name)] | length')" || return 1
  if [ "$existing" != 0 ]; then say "    a job named '$1' exists already (made before?)"; return 0; fi
  body="$(jq -n --arg name "$1" --arg schedule "$2" --arg command "$3" '{name: $name, schedule: $schedule, type: "shell", command: $command, timeout_seconds: 21600}')" || return 1
  bridge POST /scheduler/api/jobs "$body" >/dev/null
}

# rewrite_scheduler_job writes a job's .after text into its field, but only
# while the job holds the .before text: a job someone edited since is refused,
# not overwritten. One that holds the .after text already is left alone.
rewrite_scheduler_job() { # <id> <field>
  local job before after live
  before="$(rewrite_file_of "$1" "$2" before)" after="$(rewrite_file_of "$1" "$2" after)"
  job="$(bridge GET "/scheduler/api/jobs/$1")" || return 1
  live="$(jq -j --arg field "$2" '.[$field] // ""' <<< "$job"; printf x)"
  if [ "$live" = "$(cat "$after"; printf x)" ]; then say "    scheduler_job_$(printf '%06d' "$1") holds the new $2 already (done before?)"; return 0; fi
  if [ "$live" != "$(cat "$before"; printf x)" ]; then
    say "    scheduler_job_$(printf '%06d' "$1")'s $2 is neither $before nor $after; someone edited it, so it is left alone"
    return 1
  fi
  bridge PATCH "/scheduler/api/jobs/$1" "$(jq -n --arg field "$2" --rawfile text "$after" '{($field): $text}')" >/dev/null
}

# rewrite_summary <id> <field>: how many lines the rewrite takes out and puts
# in, for the plan.
rewrite_summary() {
  local differences
  differences="$(diff "$(rewrite_file_of "$1" "$2" before)" "$(rewrite_file_of "$1" "$2" after)" 2>/dev/null)"
  printf '%s lines out, %s in; diff -u %s %s' "$(grep -c '^<' <<< "$differences")" "$(grep -c '^>' <<< "$differences")" \
    "$(rewrite_file_of "$1" "$2" before)" "$(rewrite_file_of "$1" "$2" after)"
}

update_tool_row() { # <id> <jq filter using $token> <token file>
  local tool token updated
  tool="$(bridge GET "/tools/tools/$1")" || return 1
  token="$(value_from_file "$3" LLM_BRIDGE_SERVICE_PRINCIPAL_TOKEN)" || return 1
  updated="$(jq --arg token "$token" "$2" <<< "$tool")" || return 1
  bridge POST /tools/tools "$updated" >/dev/null
}

replace_in_nginx() { # <file> <from> <to>
  local content
  content="$(sudo -n cat "$1")" || return 1
  grep -qF -- "$2" <<< "$content" || { say "    $1 does not hold that text (done before?)"; return 0; }
  printf '%s\n' "${content//"$2"/"$3"}" | write_root_file "$1" 644
}

reload_nginx() { sudo -n nginx -t && sudo -n systemctl reload nginx; }

write_caller_drop_in() { # <scope> <unit> <file name> <content with \n>
  local directory
  if [ "$1" = user ]; then directory="$(setting CALLER_UNIT_DIRECTORY)/$2.d"; else directory="/etc/systemd/system/$2.d"; fi
  printf '%b\n' "$4" | write_user_or_root_file "$1" "$directory/$3" 644 || return 1
  unit_command "$1" daemon-reload && unit_command "$1" restart "$2"
}

# caller_file_copy_of <path>: where the file stood before switch-callers first
# wrote it, kept in the state folder; <copy>.absent marks one that did not exist.
caller_file_copy_of() { printf '%s/caller-files-before/%s' "$(state_directory)" "$(printf '%s' "$1" | tr '/' '%')"; }

# write_caller_file writes a settings file another program reads when it next
# starts or runs (healthcheck's unit, deploy-gate), and restarts nothing. The
# first write keeps the file as it stood, or notes that there was none, so
# rollback can put it back.
write_caller_file() { # <path> <mode> <content with \n>
  local copy
  copy="$(caller_file_copy_of "$1")"
  if [ ! -e "$copy" ] && [ ! -e "$copy.absent" ]; then
    ( umask 077; mkdir -p "$(dirname "$copy")" ) || return 1
    if [ -f "$1" ]; then cp -p "$1" "$copy" || return 1; else : > "$copy.absent" || return 1; fi
  fi
  mkdir -p "$(dirname "$1")" || return 1
  ( umask 077; printf '%b\n' "$3" > "$1" ) || return 1
  chmod "$2" "$1"
}

# restore_caller_files puts back each file switch-callers wrote: the copy it
# kept, or no file when there was none.
restore_caller_files() {
  local record copy
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    split_fields "$record"
    copy="$(caller_file_copy_of "${FIELDS[0]}")"
    if [ -f "$copy" ]; then cp -p "$copy" "${FIELDS[0]}" || return 1
    elif [ -e "$copy.absent" ]; then rm -f "${FIELDS[0]}" || return 1
    fi
  done < <(records CALLER_FILE_WRITE)
}

# install_nginx_site runs a repository's own site installer, which renders its
# nginx site from a template and the settings file CALLER_FILE_WRITE wrote,
# tests nginx and reloads it. The repository's deploy runs the same
# installer, so a later deploy renders the same site; an NGINX_REPLACE edit
# of a site a deploy reinstalls would be undone by the next deploy.
install_nginx_site() { # <repository directory> <command, relative to it, with its arguments>
  local -a command
  read -ra command <<< "$2"
  ( cd "$1" && "./${command[0]}" "${command[@]:1}" )
}

phase_switch_callers() {
  local record
  say "Callers for $(setting LANDING_NAME)"
  if [ -n "$CONFIRMED" ]; then is_done start || fail "start the bridge first: the principals and tokens are its records"; fi
  switch_sign_in_callers
  if [ -n "$CONFIRMED" ] && is_done sign-in-through-bridge && [ "$(state_directory)/done/sign-in-through-bridge" -nt "$(state_directory)/done/start" ]; then
    say "  the operator signed in through the bridge at $(done_time sign-in-through-bridge), after start"
  else
    plan_or_do "make a sign-in link through the new bridge and wait for the operator to sign in with it and type $SIGN_IN_ANSWER; nothing below runs until they do" confirm_operator_signs_in bridge
  fi
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    split_fields "$record"
    plan_or_do "service principal '${FIELDS[0]}', administrator$( [ "${FIELDS[2]}" = yes ] && printf ', may start sessions as %s' "$(setting OPERATOR_PRINCIPAL_ID)"), token into ${FIELDS[1]}" make_service_principal "${FIELDS[0]}" "${FIELDS[1]}" "${FIELDS[2]}" "${FIELDS[3]:-no}"
  done < <(records SERVICE_PRINCIPAL)
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    split_fields "$record"
    plan_or_do "service principal '${FIELDS[0]}', not an administrator, holding only ${FIELDS[1]}" make_narrow_service_principal "${FIELDS[0]}" "${FIELDS[1]}"
  done < <(records NARROW_SERVICE_PRINCIPAL)
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    split_fields "$record"
    plan_or_do "switch scheduler_job_$(printf '%06d' "${FIELDS[0]}") off: ${FIELDS[1]}" disable_scheduler_job "${FIELDS[0]}"
  done < <(records SCHEDULER_JOB_DISABLE)
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    split_fields "$record"
    plan_or_do "in scheduler_job_$(printf '%06d' "${FIELDS[0]}"), replace '${FIELDS[1]}' with '${FIELDS[2]}'" replace_in_scheduler_job "${FIELDS[0]}" "${FIELDS[1]}" "${FIELDS[2]}"
  done < <(records SCHEDULER_JOB_REPLACE)
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    split_fields "$record"
    plan_or_do "rewrite scheduler_job_$(printf '%06d' "${FIELDS[0]}")'s ${FIELDS[1]} ($(rewrite_summary "${FIELDS[0]}" "${FIELDS[1]}"))" rewrite_scheduler_job "${FIELDS[0]}" "${FIELDS[1]}"
  done < <(records SCHEDULER_JOB_REWRITE)
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    split_fields "$record"
    plan_or_do "run scheduler_job_$(printf '%06d' "${FIELDS[0]}")'s sessions as '${FIELDS[1]}', not the operator" set_scheduler_job_session_principal "${FIELDS[0]}" "${FIELDS[1]}"
  done < <(records SCHEDULER_JOB_SESSION_PRINCIPAL)
  rewrite_prompt_sections
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    split_fields "$record"
    plan_or_do "make the scheduler job '${FIELDS[0]}' (${FIELDS[1]}): ${FIELDS[2]}" create_scheduler_job "${FIELDS[0]}" "${FIELDS[1]}" "${FIELDS[2]}"
  done < <(records SCHEDULER_JOB_CREATE)
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    split_fields "$record"
    plan_or_do "update tool-store row ${FIELDS[0]} with ${FIELDS[1]} (token from ${FIELDS[2]})" update_tool_row "${FIELDS[0]}" "${FIELDS[1]}" "${FIELDS[2]}"
  done < <(records TOOL_ROW_UPDATE)
  local nginx_changed=""
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    split_fields "$record"
    plan_or_do "in ${FIELDS[0]}, replace '${FIELDS[1]}' with '${FIELDS[2]}'" replace_in_nginx "${FIELDS[0]}" "${FIELDS[1]}" "${FIELDS[2]}"
    nginx_changed=1
  done < <(records NGINX_REPLACE)
  [ -n "$nginx_changed" ] && plan_or_do "test and reload nginx" reload_nginx
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    split_fields "$record"
    is_sign_in_switch "drop-in :: ${FIELDS[0]} :: ${FIELDS[1]} :: ${FIELDS[2]}" && continue
    plan_or_do "write drop-in ${FIELDS[2]} for ${FIELDS[1]} (${FIELDS[0]}) and restart it" write_caller_drop_in "${FIELDS[0]}" "${FIELDS[1]}" "${FIELDS[2]}" "${FIELDS[3]}"
  done < <(records DROP_IN_WRITE)
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    split_fields "$record"
    is_sign_in_switch "caller-file :: ${FIELDS[0]}" && continue
    plan_or_do "write ${FIELDS[0]} (mode ${FIELDS[1]}), read by its program at its next start or run" write_caller_file "${FIELDS[0]}" "${FIELDS[1]}" "${FIELDS[2]}"
  done < <(records CALLER_FILE_WRITE)
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    split_fields "$record"
    is_sign_in_switch "nginx-site :: ${FIELDS[0]}" && continue
    plan_or_do "in ${FIELDS[0]}, run ${FIELDS[1]}: it renders the nginx site from the settings files written above, tests nginx and reloads it" install_nginx_site "${FIELDS[0]}" "${FIELDS[1]}"
  done < <(records NGINX_SITE_INSTALL)
  [ -n "$CONFIRMED" ] && mark_done switch-callers
  finish_plan
}

# ---------------------------------------------------------------------------
# verify

verify_store_counts() {
  [ -n "$STORE_COMMAND" ] || return 0
  if ! is_done "import-$STORE_NAME"; then warn "$STORE_NAME is not imported"; return; fi
  say "  $STORE_NAME"
  # The import's check, made before anything else wrote to the module, is
  # the verdict on whether every row arrived; what moved since is shown.
  if grep -q 'counts DIFFER' "$(state_directory)/done/import-$STORE_NAME"; then
    block "$STORE_NAME: its import's own check found counts that differ from the copy ($(cat "$(state_directory)/done/import-$STORE_NAME")); read its output in $(state_directory)/imports/$STORE_NAME.out"
  fi
  if compare_counts since-import; then ok "$STORE_NAME: every table of the copy is in Postgres (or left behind on purpose)"; else block "$STORE_NAME: a table of the copy is missing from Postgres or cannot be counted"; fi
}

verify_units_stopped() {
  local unit scope state
  scope="$(setting STANDALONE_UNIT_SCOPE)"
  while IFS= read -r unit; do
    [ -n "$unit" ] || continue
    state="$(unit_state "$scope" "$unit")"
    if [ "$state" = active ]; then block "$unit is running beside the bridge"; else ok "$unit is $state"; fi
  done < <(standalone_units_to_stop)
}

# verify_pool_bounds holds the most connections the bridge's pools may open
# (GET /database/pools) to max_connections, less the superuser reserve and
# POSTGRES_CONNECTIONS_FOR_OTHERS (psql, the dumps, anything else).
verify_pool_bounds() {
  local pools bound unbounded maximum reserved others
  pools="$(bridge GET /database/pools 2>/dev/null)" || { block "GET /database/pools does not answer"; return; }
  bound="$(jq -r '.maximum_open_connections' <<< "$pools")"
  unbounded="$(jq -r '.unbounded' <<< "$pools")"
  maximum="$(postgres_query 'SHOW max_connections')"
  reserved="$(postgres_query 'SHOW superuser_reserved_connections')"
  others="$(setting POSTGRES_CONNECTIONS_FOR_OTHERS)"
  others="${others:-20}"
  if [ "$unbounded" = true ]; then block "a pool of the bridge has no bound, so no max_connections is enough"; return; fi
  if [ "$((bound + others))" -le "$((maximum - reserved))" ]; then
    ok "the bridge's $(jq '.pools | length' <<< "$pools") pools may open $bound connections; with $others for others that fits max_connections $maximum less $reserved reserved"
  else
    block "the bridge's pools may open $bound connections, and with $others for others that is more than max_connections $maximum less $reserved reserved; raise max_connections or lower database.maximum_connections_per_pool"
  fi
}

phase_verify() {
  local route status
  say "Landing verification for $(setting LANDING_NAME), read-only"
  step "the bridge"
  status="$(curl -s -o /dev/null -w '%{http_code}' --max-time 10 "$(setting BRIDGE_URL)/health")"
  if [ "$status" = 200 ]; then ok "GET /health answers 200"; else block "GET /health answers $status"; fi
  status="$(curl -s -o /dev/null -w '%{http_code}' --max-time 10 "$(setting BRIDGE_URL)/sessions")"
  if [ "$status" = 401 ]; then ok "a bare GET /sessions is refused"; else block "a bare GET /sessions answers $status, not 401"; fi
  step "route groups, as the operator"
  while IFS= read -r route; do
    [ -n "$route" ] || continue
    status="$(bridge_status "$route")"
    if [ "$status" = 200 ]; then ok "GET $route"; else block "GET $route answers $status"; fi
  done < <(records VERIFY_ROUTE)
  step "Postgres"
  if is_postgres_reachable; then
    ok "$(postgres_query "SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()") connections to the database, of max_connections $(postgres_query 'SHOW max_connections')"
    ok "database size $(postgres_query 'SELECT pg_size_pretty(pg_database_size(current_database()))')"
    verify_pool_bounds
  else
    block "Postgres does not answer"
  fi
  step "row counts, copy against Postgres"
  each_store verify_store_counts
  step "standalone units"
  verify_units_stopped
  step "healthcheck"
  check_healthcheck
  step "bridge drop-ins"
  check_drop_ins
  step "callers"
  check_callers
  say ""
  say "$FINDINGS_BLOCKING blocking, $FINDINGS_WARNING warnings"
  [ "$FINDINGS_BLOCKING" -eq 0 ]
}

# ---------------------------------------------------------------------------
# rollback

restore_configuration() {
  local saved
  saved="$(state_directory)/configuration-before"
  [ -d "$saved" ] || { say "no saved configuration in $saved"; return 1; }
  local scope
  scope="$(setting BRIDGE_UNIT_SCOPE)"
  as_owner_of_scope "$scope" rm -rf "$(setting BRIDGE_DROP_IN_DIRECTORY)" || return 1
  as_owner_of_scope "$scope" cp -a "$saved/bridge-drop-ins" "$(setting BRIDGE_DROP_IN_DIRECTORY)" || return 1
  if [ "$scope" = system ]; then sudo -n chown -R root:root "$(setting BRIDGE_DROP_IN_DIRECTORY)" || return 1; fi
  if [ -f "$saved/bridge-binary" ]; then as_owner_of_scope "$scope" install -m 755 "$saved/bridge-binary" "$(setting BRIDGE_BINARY)" || return 1; fi
  if [ -d "$saved/nginx-sites" ]; then
    local site
    for site in "$saved/nginx-sites"/*; do
      sudo -n install -m 644 "$site" "$(readlink -f "$(setting NGINX_SITES_DIRECTORY)/$(basename "$site")")" || return 1
    done
    reload_nginx || return 1
  fi
  remove_written_caller_drop_ins "$saved" || return 1
  if [ -d "$saved/caller-units" ]; then
    cp -a "$saved/caller-units/." "$(setting CALLER_UNIT_DIRECTORY)/" || return 1
  fi
  if [ -n "$(setting BRIDGE_SECRETS_FILE)" ]; then rm -f "$(setting BRIDGE_SECRETS_FILE)"; fi
}

# remove_written_caller_drop_ins takes away each drop-in switch-callers wrote
# that did not exist before; one that did is put back from the saved copy.
remove_written_caller_drop_ins() { # <saved configuration folder>
  local record scope unit name
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    split_fields "$record"
    scope="${FIELDS[0]}" unit="${FIELDS[1]}" name="${FIELDS[2]}"
    if [ "$scope" = user ]; then
      [ -f "$1/caller-units/$unit.d/$name" ] || rm -f "$(setting CALLER_UNIT_DIRECTORY)/$unit.d/$name"
    else
      sudo -n rm -f "/etc/systemd/system/$unit.d/$name" || return 1
    fi
  done < <(records DROP_IN_WRITE)
}

# restore_programs puts back each program deploy.sh replaced, and removes each
# it installed where backup found none. Without backup's copies it does nothing.
restore_programs() {
  local before name
  before="$(state_directory)/programs-before"
  [ -d "$before" ] || return 0
  while IFS= read -r name; do
    if [ -f "$before/$name" ]; then
      install -m 755 "$before/$name" "$(setting CALLER_PROGRAMS_DIRECTORY)/$name" || return 1
    else
      rm -f "$(setting CALLER_PROGRAMS_DIRECTORY)/$name" || return 1
    fi
  done < <(job_programs_deploy_installs)
}

start_store_unit() {
  [ -n "$STORE_UNIT" ] || return 0
  standalone_services_here || return 0
  plan_or_do "enable and start $STORE_UNIT" unit_command "$(setting STANDALONE_UNIT_SCOPE)" enable --now "$STORE_UNIT"
}

drop_imported_schemas() {
  local record schema
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    read_store "$record"
    for schema in ${STORE_SCHEMAS//,/ }; do
      # Without the notices, which name every table the cascade drops.
      postgres_query "SET client_min_messages = warning; DROP SCHEMA IF EXISTS \"$schema\" CASCADE" || return 1
    done
    rm -f "$(state_directory)/done/import-$STORE_NAME"
  done < <(records STORE)
}

phase_rollback() {
  local record
  say "Rollback to the standalone services for $(setting LANDING_NAME)"
  if is_done start; then
    say "  COST: the consolidated server has run since $(done_time start). Every write it took since then"
    say "  (sessions, todos, notes, predictions, messages, scheduler runs) is in Postgres only; the"
    say "  standalone SQLite files do not have it. Save what matters by hand before going on."
  else
    say "  The consolidated server never started, so the standalone files miss nothing."
  fi
  plan_or_do "stop $(setting BRIDGE_UNIT)" unit_command "$(setting BRIDGE_UNIT_SCOPE)" stop "$(setting BRIDGE_UNIT)"
  plan_or_do "put back the bridge binary, its drop-ins, nginx and the caller units saved by backup, and remove the secrets file" restore_configuration
  plan_or_do "put back the programs deploy.sh replaced, as backup kept them" restore_programs
  plan_or_do "put back the settings files switch-callers wrote, or remove those that did not exist" restore_caller_files
  plan_or_do "reload the unit files" daemon_reload
  if [ "$(setting STANDALONE_UNIT_SCOPE)" != "$(setting BRIDGE_UNIT_SCOPE)" ]; then
    plan_or_do "reload the $(setting STANDALONE_UNIT_SCOPE) unit files" unit_command "$(setting STANDALONE_UNIT_SCOPE)" daemon-reload
  fi
  each_store start_store_unit
  standalone_services_here || say "  this host runs no standalone service (STANDALONE_SERVICES_ON_THIS_HOST=no), so no store unit starts again"
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    standalone_services_here || continue
    split_fields "$record"
    plan_or_do "enable and start ${FIELDS[0]}" unit_command "$(setting STANDALONE_UNIT_SCOPE)" enable --now "${FIELDS[0]}"
  done < <(records UNIT_TO_STOP)
  # A unit switch-callers gave a drop-in still runs with its settings until it
  # restarts; restart it now its drop-in is gone and the stores are back.
  if is_done switch-callers || is_done sign-in-callers-switched; then
    while IFS= read -r record; do
      [ -n "$record" ] || continue
      split_fields "$record"
      plan_or_do "restart ${FIELDS[1]} (${FIELDS[0]}), so it drops the settings switch-callers gave it" unit_command "${FIELDS[0]}" restart "${FIELDS[1]}"
    done < <(records DROP_IN_WRITE)
    # The saved sites are back already; render each repository's site again
    # from the settings file put back, so the two agree whatever was deployed
    # since the backup.
    while IFS= read -r record; do
      [ -n "$record" ] || continue
      split_fields "$record"
      plan_or_do "in ${FIELDS[0]}, run ${FIELDS[1]} again, so its nginx site follows the settings file put back" install_nginx_site "${FIELDS[0]}" "${FIELDS[1]}"
    done < <(records NGINX_SITE_INSTALL)
  fi
  if standalone_services_here || [ -f "$(state_directory)/configuration-before/bridge-binary" ]; then
    plan_or_do "start $(setting BRIDGE_UNIT) on the old binary" unit_command "$(setting BRIDGE_UNIT_SCOPE)" start "$(setting BRIDGE_UNIT)"
  else
    say "  no bridge ran on this host before the landing (backup kept no binary), so none starts again"
  fi
  while IFS= read -r record; do
    [ -n "$record" ] || continue
    split_fields "$record"
    plan_or_do "start ${FIELDS[0]} again" unit_command "${FIELDS[1]}" start "${FIELDS[0]}"
  done < <(records PAUSE_UNIT)
  if [ -n "$DROP_SCHEMAS" ]; then
    plan_or_do "drop every imported schema from Postgres, so the imports can run again (rehearsals)" drop_imported_schemas
  fi
  if [ -n "$CONFIRMED" ]; then
    rm -f "$(state_directory)/done/"{stop-before,stop-after,configure,start,start-background-work,switch-callers,sign-in-callers-switched,sign-in-through-bridge}
    # The standalone services run again from here, and write, so every copy
    # backup made is stale: a landing tried again must copy again. An import
    # kept (no --drop-imported-schemas) is older than that new copy, and the
    # import and start phases refuse it.
    rm -f "$(state_directory)/done/"backup-*
    mark_done rollback
    if [ -z "$DROP_SCHEMAS" ]; then
      say "The imported schemas stay. Before the landing is tried again: rollback --drop-imported-schemas --yes, since the copies are stale now."
    fi
    say "The healthcheck entries taken out for the landing must go back in healthcheck's config by hand."
  fi
  say "  Last, the way in: a session made through the bridge is not in the standalone files, so the operator"
  say "  signs in again through the standalone sign-in-store. If this step fails, the rollback is done all the"
  say "  same; run confirm-sign-in --through standalone --yes until the operator is in."
  plan_or_do "make a sign-in link through the standalone sign-in-store and wait for the operator to sign in with it and type $SIGN_IN_ANSWER" confirm_operator_signs_in standalone
  finish_plan
}

# ---------------------------------------------------------------------------
# confirm-sign-in

phase_confirm_sign_in() {
  say "The operator's way in for $(setting LANDING_NAME), through the $THROUGH path"
  plan_or_do "make a sign-in link through the $THROUGH path and wait for the operator to sign in with it and type $SIGN_IN_ANSWER" confirm_operator_signs_in "$THROUGH"
  finish_plan
}

# ---------------------------------------------------------------------------

usage() {
  sed -n '2,/^set -uo/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//'
  exit 2
}

PHASE="${1:-}"
SETTINGS_FILE="${2:-}"
if [ -z "$PHASE" ] || [ -z "$SETTINGS_FILE" ]; then usage; fi
shift 2
GROUP=before
BACKGROUND_WORK=""
DROP_SCHEMAS=""
THROUGH=""
while [ $# -gt 0 ]; do
  case "$1" in
    --yes) CONFIRMED=1 ;;
    --group) GROUP="${2:-}"; shift ;;
    --background-work) BACKGROUND_WORK=1 ;;
    --drop-imported-schemas) DROP_SCHEMAS=1 ;;
    --through) THROUGH="${2:-}"; shift ;;
    *) fail "unknown option $1" ;;
  esac
  shift
done
case "$GROUP" in before|after) ;; *) fail "--group is before or after" ;; esac
if [ "$PHASE" = confirm-sign-in ]; then
  case "$THROUGH" in standalone|bridge) ;; *) fail "confirm-sign-in takes --through standalone or --through bridge" ;; esac
fi

read_settings "$SETTINGS_FILE"
case "$PHASE" in
  check|verify) [ -z "$CONFIRMED" ] || fail "$PHASE changes nothing and takes no --yes" ;;
esac
[ "$PHASE" = check ] || [ "$PHASE" = verify ] || mkdir -p "$(state_directory)"
[ "$PHASE" = check ] || make_run_directory

case "$PHASE" in
  check) phase_check ;;
  backup) phase_backup ;;
  stop-standalone) phase_stop_standalone ;;
  import) phase_import ;;
  configure-postgres) phase_configure_postgres ;;
  configure) phase_configure ;;
  start) phase_start ;;
  switch-callers) phase_switch_callers ;;
  verify) phase_verify ;;
  rollback) phase_rollback ;;
  confirm-sign-in) phase_confirm_sign_in ;;
  *) usage ;;
esac
