#!/usr/bin/env bash
# Follows docs/public/operations/single-vps.md on an empty Ubuntu machine and
# checks the result. The commands are read from the guide (the blocks marked
# "vps-test"), which in turn use the files of deploy/single-vps.
#
#   scripts/test-single-vps.sh --check   # any machine: the blocks exist and parse
#   RUXBASE_VPS_TEST=1 scripts/test-single-vps.sh           # systemd form
#   RUXBASE_VPS_TEST=1 scripts/test-single-vps.sh compose   # Docker Compose form
#
# The last two CHANGE THE MACHINE (packages, users, services, databases).
# Run them only on a disposable one, as a user with passwordless sudo, with Go
# (systemd) or Docker (compose).
#
# The blocks run in this shell and set the variables used below.
# shellcheck disable=SC2024,SC2154
set -euo pipefail

REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GUIDE="$REPO/docs/public/operations/single-vps.md"
BLOCKS="packages values database build install env-file unit certificate proxy \
superuser settings backup-user backup-config backup-run cron metrics-token \
restore-prepare restore restore-state restore-return restore-verify \
restore-cleanup compose-state compose-return compose-verify compose-cleanup compose-install compose-origins compose-proxy \
compose-superuser compose-backup-user compose-backup-run compose-new-project \
compose-restore compose-upgrade"

fail() {
  echo "test-single-vps: $*" >&2
  exit 1
}

# block prints the commands of one marked block of the guide.
block() {
  awk -v want="<!-- vps-test: $1 -->" '
    { line = $0; sub(/^[ \t]+/, "", line) }
    state == 0 && line == want { state = 1; next }
    state == 1 { if (line != "```sh") exit 2; indent = length($0) - length(line); state = 2; next }
    state == 2 { if (line == "```") { found = 1; exit } print substr($0, indent + 1) }
    END { if (!found) exit 3 }
  ' "$GUIDE"
}

check_blocks() {
  local name commands marked expected
  for name in $BLOCKS; do
    commands="$(block "$name")" || fail "block $name is missing or malformed in the guide"
    printf '%s\n' "$commands" | bash -n || fail "block $name does not parse"
  done
  marked="$(sed -n 's/^[[:space:]]*<!-- vps-test: \(.*\) -->$/\1/p' "$GUIDE" | sort)"
  # shellcheck disable=SC2086
  expected="$(printf '%s\n' $BLOCKS | sort)"
  [[ "$marked" == "$expected" ]] || fail "the marked blocks of the guide and of this script differ"
}

check_blocks
if [[ "${1:-}" == "--check" ]]; then
  echo "test-single-vps: the blocks of the guide are complete"
  exit 0
fi

[[ "${RUXBASE_VPS_TEST:-}" == "1" ]] || fail "set RUXBASE_VPS_TEST=1 on a disposable machine"
[[ "$(uname -s)" == "Linux" ]] || fail "Linux is required"
FORM="${1:-systemd}"
[[ "$FORM" == "systemd" || "$FORM" == "compose" ]] || fail "unknown form: $FORM"
[[ ! -e /etc/ruxbase && ! -e /opt/ruxbase ]] ||
  fail "/etc/ruxbase or /opt/ruxbase exists: this is not an empty machine"

cd "$REPO"
work="$(mktemp -d)"
sse_pid=""

cleanup() {
  local status=$?
  if [[ -n "$sse_pid" ]]; then
    kill "$sse_pid" 2>/dev/null || true
  fi
  if [[ $status -ne 0 ]]; then
    echo "--- ruxbase log" >&2
    if [[ "$FORM" == "compose" ]]; then
      (cd /opt/ruxbase && sudo docker compose --profile proxy logs --tail 40 2>&1) |
        grep -v pbinstall >&2 || true
    else
      sudo journalctl -u ruxbase -n 60 --no-pager 2>/dev/null | grep -v pbinstall >&2 || true
      echo "--- nginx log" >&2
      sudo tail -n 20 /var/log/nginx/error.log >&2 2>/dev/null || true
    fi
    echo "--- listening ports" >&2
    sudo ss -ltnp >&2 2>/dev/null || true
  fi
  rm -rf "$work"
}
trap cleanup EXIT

step() {
  echo "== $1"
  local commands
  commands="$(block "$1")"
  eval "$commands"
  # a failure inside a chain of && doesn't stop the shell by itself
  local status=$?
  [[ $status -eq 0 ]] || fail "step $1 failed with status $status"
}

# pasted runs a block as an interactive shell does: it goes on after a failure.
pasted() {
  (
    set +eu +o pipefail
    eval "$(block "$1")"
  )
}

# interrupted runs a block in which the first sudo command that holds the given
# words fails, as if the preparation stopped there.
interrupted() {
  local words="$1" name="$2"
  (
    sudo() {
      if [[ "$*" == *"$words"* ]]; then
        echo "interrupted before: $words" >&2
        return 1
      fi
      command sudo "$@"
    }
    pasted "$name"
  )
}

check() {
  echo "-- $1"
}

wait_ready() {
  for _ in $(seq 1 60); do
    if curl -fsS -o /dev/null --max-time 5 "http://127.0.0.1:8090/api/health?ready" 2>/dev/null; then
      return 0
    fi
    sleep 1
  done
  fail "the server is not ready"
}

sql() {
  if [[ "$FORM" == "compose" ]]; then
    sudo docker compose exec -T postgres \
      psql -X -qAt -v ON_ERROR_STOP=1 -U postgres -d ruxbase -c "$1" </dev/null
  else
    sudo -u postgres psql -X -qAt -v ON_ERROR_STOP=1 -d ruxbase -c "$1" </dev/null
  fi
}

# listeners prints what listens on a TCP port, with the program.
listeners() {
  sudo ss -ltnpH "sport = :$1"
}

# free_port stops what a runner image left on a port: its systemd unit, or else
# the process.
free_port() {
  local port="$1" found pid unit
  found="$(listeners "$port")"
  [[ -n "$found" ]] || return 0
  echo "$found"
  for pid in $(grep -o 'pid=[0-9]*' <<<"$found" | cut -d= -f2 | sort -u); do
    if [[ "$pid" == "1" ]]; then # socket activation
      unit="$(systemctl list-sockets --no-legend | awk -v port=":$port\$" '$1 ~ port {print $2}')"
    else
      unit="$(ps -o unit= -p "$pid" | tr -d ' ' || true)"
    fi
    if [[ "$unit" == *.service || "$unit" == *.socket ]]; then
      sudo systemctl disable --now "$unit" || true
    elif [[ "$pid" != "1" ]]; then
      sudo kill "$pid" || true
    fi
  done
}

# A hosted runner ships PostgreSQL and nginx; a new server has neither. Purge them
# there, so that the guide's installation creates them as on an empty machine.
if [[ "${GITHUB_ACTIONS:-}" == "true" && "$FORM" == "systemd" ]]; then
  preinstalled="$(dpkg-query -W -f='${db:Status-Abbrev} ${Package}\n' 'postgresql*' 'nginx*' 2>/dev/null |
    awk '$1 !~ /^un/ {print $2}' || true)"
  if [[ -n "$preinstalled" ]]; then
    # shellcheck disable=SC2086
    sudo env DEBIAN_FRONTEND=noninteractive apt-get -o DPkg::Lock::Timeout=120 purge -y $preinstalled
  fi
  sudo rm -rf /etc/postgresql /var/lib/postgresql /etc/nginx
fi
if [[ "${GITHUB_ACTIONS:-}" == "true" ]]; then
  for port in 80 443 5432 8090; do
    free_port "$port"
  done
  sleep 2
  for port in 80 443 5432 8090; do
    [[ -z "$(listeners "$port")" ]] || fail "port $port is still in use: $(listeners "$port")"
  done
else
  if command -v pg_lsclusters >/dev/null 2>&1 && [[ -n "$(pg_lsclusters -h)" ]]; then
    fail "a PostgreSQL cluster exists: this is not an empty machine"
  fi
  for port in 80 443; do
    [[ -z "$(listeners "$port")" ]] || fail "port $port is in use: $(listeners "$port")"
  done
fi

# what an operator types at the prompts of the guide. The passwords hold the
# characters that a shell or systemd could expand; the markers are searched in
# the logs at the end.
admin_marker="$(openssl rand -hex 8)"
backup_marker="$(openssl rand -hex 8)"
# shellcheck disable=SC2089 # the quotes are part of the passwords
{
  RUXBASE_ADMIN_PASSWORD="-a \$HOME \"b\" 'c' \\d $admin_marker"
  RUXBASE_BACKUP_PASSWORD="-e \$(id) \"f\" 'g' \\h $backup_marker"
}
RUXBASE_BACKUP_DEST=/srv/offsite
# shellcheck disable=SC2090
export RUXBASE_ADMIN_PASSWORD RUXBASE_BACKUP_PASSWORD RUXBASE_BACKUP_DEST
sudo install -d -m 0700 "$RUXBASE_BACKUP_DEST"
# replaces the placeholder name of the guide
export RUXBASE_DOMAIN=vps.test
echo "127.0.0.1 $RUXBASE_DOMAIN" | sudo tee -a /etc/hosts >/dev/null
BASE="https://$RUXBASE_DOMAIN"

trust_certificate() {
  sudo cat "$1" >"$work/ca.pem"
  export CURL_CA_BUNDLE="$work/ca.pem"
}

start_systemd() {
  step packages
  step values
  export RUXBASE_DOMAIN=vps.test # the block sets the placeholder
  step database
  step build
  step install
  step env-file
  step unit
  wait_ready
  check "the server printed the installer link"
  local link=""
  for _ in $(seq 1 20); do
    # the link is printed after the server starts to answer
    if sudo journalctl -u ruxbase --no-pager | grep -c pbinstall >/dev/null; then
      link=1
      break
    fi
    sleep 1
  done
  [[ -n "$link" ]] || fail "no installer link in the log"
  step certificate
  trust_certificate /etc/ruxbase/tls/fullchain.pem
  step proxy
}

start_compose() {
  step compose-install
  step compose-origins
  # the operator puts the certificate in certs/
  sudo openssl req -x509 -newkey rsa:2048 -nodes -days 7 -subj "/CN=$RUXBASE_DOMAIN" \
    -addext "subjectAltName=DNS:$RUXBASE_DOMAIN" \
    -keyout certs/privkey.pem -out certs/fullchain.pem
  trust_certificate certs/fullchain.pem
  step compose-proxy
  wait_ready
}

"start_$FORM"

check "HTTPS, HSTS and the HTTP redirect"
headers="$(curl -fsS --retry 10 --retry-all-errors --retry-delay 1 -D - -o /dev/null "$BASE/api/health?ready")"
grep -qi '^strict-transport-security:' <<<"$headers" || fail "no HSTS header"
[[ "$(curl -sS -o /dev/null -w '%{http_code}' "http://$RUXBASE_DOMAIN/api/health")" == "301" ]] ||
  fail "HTTP is not redirected"

if [[ "$FORM" == "compose" ]]; then
  step compose-superuser
else
  step superuser
fi
step settings

api() {
  curl -fsS -H @<(printf 'Authorization: %s\n' "$SUPERUSER_TOKEN") "$@"
}

login() {
  sleep 4 # the authentication rate limit is enabled
  SUPERUSER_TOKEN="$(jq -n '{identity:"admin@example.com",password:env.RUXBASE_ADMIN_PASSWORD}' |
    curl -fsS -H "Content-Type: application/json" --data-binary @- \
      "$BASE/api/collections/_superusers/auth-with-password" | jq -er .token)"
}

settings_are_encrypted() {
  local stored
  stored="$(sql "SELECT value::text FROM _params WHERE id = 'settings'")"
  [[ -n "$stored" && "$stored" != *smtp* && "$stored" != *vps-smtp-marker* ]]
}

check "settings are applied and stored encrypted"
api -X PATCH "$BASE/api/settings" -H "Content-Type: application/json" \
  -d '{"smtp":{"password":"vps-smtp-marker"}}' -o /dev/null
api "$BASE/api/settings" | jq -e '.rateLimits.enabled and .trustedProxy.headers == ["X-Real-IP"]' >/dev/null ||
  fail "the settings were not applied"
settings_are_encrypted || fail "the settings are not stored encrypted"

check "the application role has no elevated attributes"
attributes="$(sql "SELECT rolsuper, rolbypassrls, rolcreatedb, rolcreaterole, rolreplication FROM pg_roles WHERE rolname = 'ruxbase_app'")"
[[ "$attributes" == "f|f|f|f|f" ]] || fail "unexpected role attributes: $attributes"
[[ "$(sql "SELECT DISTINCT usename FROM pg_stat_activity WHERE datname = 'ruxbase' AND usename IS NOT NULL AND usename <> 'postgres'")" == "ruxbase_app" ]] ||
  fail "the server does not connect as ruxbase_app"

check "the application and database ports are not reachable from outside"
address="$(hostname -I | awk '{print $1}')"
[[ -n "$address" && "$address" != 127.* ]] || fail "no external address to test from"
for port in 8090 5432; do
  bound="$(sudo ss -ltnH "sport = :$port" | awk '{print $4}')"
  # Compose publishes no database port
  if [[ "$FORM" == "compose" && "$port" == 5432 ]]; then
    [[ -z "$bound" ]] || fail "the database port is published: $bound"
    continue
  fi
  [[ -n "$bound" ]] || fail "nothing listens on port $port"
  if grep -Ev '^(127\.|\[::1\])' <<<"$bound"; then
    fail "port $port listens outside loopback"
  fi
  if timeout 3 bash -c "</dev/tcp/$address/$port" 2>/dev/null; then
    fail "port $port is reachable on $address"
  fi
done
timeout 3 bash -c "</dev/tcp/$address/443" || fail "the proxy is not reachable on $address"

check "record create and upload"
api -X POST "$BASE/api/collections" -H "Content-Type: application/json" -o /dev/null \
  -d '{"name":"docs","type":"base","fields":[{"name":"title","type":"text"},{"name":"file","type":"file","maxSelect":1,"maxSize":10000000}]}'
head -c 2000000 /dev/urandom >"$work/upload.bin"
record="$(api -F title=first -F "file=@$work/upload.bin" "$BASE/api/collections/docs/records")"
file_path="/api/files/docs/$(jq -er .id <<<"$record")/$(jq -er .file <<<"$record")"
checksum="$(sha256sum "$work/upload.bin" | cut -d' ' -f1)"
file_checksum() {
  api "$BASE$file_path" | sha256sum | cut -d' ' -f1
}
[[ "$(file_checksum)" == "$checksum" ]] || fail "the downloaded file differs"

check "a realtime event arrives through the proxy"
curl -sS -N --max-time 60 "$BASE/api/realtime" >"$work/sse" &
sse_pid=$!
client_id=""
for _ in $(seq 1 20); do
  client_id="$(sed -n 's/.*"clientId":"\([^"]*\)".*/\1/p' "$work/sse" | head -n 1)"
  [[ -n "$client_id" ]] && break
  sleep 0.5
done
[[ -n "$client_id" ]] || fail "no realtime connection through the proxy"
api -X POST "$BASE/api/realtime" -H "Content-Type: application/json" -o /dev/null \
  -d "{\"clientId\":\"$client_id\",\"subscriptions\":[\"docs/*\"]}"
event_id="$(api -H "Content-Type: application/json" -d '{"title":"realtime"}' \
  "$BASE/api/collections/docs/records" | jq -er .id)"
received=""
for _ in $(seq 1 20); do
  if grep -q "$event_id" "$work/sse"; then
    received=1
    break
  fi
  sleep 0.5
done
[[ -n "$received" ]] || fail "the realtime event did not arrive"
kill "$sse_pid" 2>/dev/null || true
sse_pid=""

check "repeated sign-ins are limited"
codes=""
for _ in 1 2 3 4 5; do
  codes+="$(curl -sS -o /dev/null -w '%{http_code} ' -H "Content-Type: application/json" \
    -d '{"identity":"nobody@example.com","password":"not-the-password"}' \
    "$BASE/api/collections/_superusers/auth-with-password")"
done
[[ "$codes" == *429* ]] || fail "no rate limit: $codes"
sleep 4

records() {
  api "$BASE/api/collections/docs/records" | jq -er .totalItems
}
expected_records="$(records)"

backups() {
  sudo find "$RUXBASE_BACKUP_DEST" -type f -name 'cron_*.zip' | sort
}

if [[ "$FORM" == "compose" ]]; then
  step compose-backup-user
  step backup-config
  step compose-backup-run
else
  step backup-user
  step backup-config
  step backup-run
fi
[[ "$(backups | wc -l)" -eq 1 ]] || fail "no off-host copy of the backup"

check "a missing destination is not created"
sleep 4 # the authentication rate limit
sudo cp -p /etc/ruxbase/backup.conf /etc/ruxbase/backup-missing.conf
echo 'RUXBASE_BACKUP_DEST=/srv/not-mounted/ruxbase' |
  sudo tee -a /etc/ruxbase/backup-missing.conf >/dev/null
status=0
sudo /usr/local/sbin/ruxbase-backup /etc/ruxbase/backup-missing.conf || status=$?
[[ "$status" -eq 5 ]] || fail "expected exit code 5, got $status"
[[ ! -e /srv/not-mounted ]] || fail "the missing destination was created"

verify_restored() {
  wait_ready
  check "the restored installation has the same data"
  login
  [[ "$(records)" == "$expected_records" ]] || fail "the record count differs after the restore"
  [[ "$(file_checksum)" == "$checksum" ]] || fail "the file differs after the restore"
  [[ "$(curl -sS -o /dev/null -w '%{http_code}' "$BASE/api/collections/docs/records")" == "403" ]] ||
    fail "the restricted collection is open after the restore"
  settings_are_encrypted || fail "the settings are not encrypted after the restore"
  api -H "Content-Type: application/json" -d '{"title":"after restore"}' -o /dev/null "$BASE/api/collections/docs/records"
  expected_records="$(records)"
}

# The guide reads no password back from any log of the host.
no_password_in_logs() {
  check "no password is in the logs"
  local file
  printf '%s\n' "$admin_marker" "$backup_marker" >"$work/markers"
  sudo journalctl --no-pager -o verbose >"$work/logs"
  for file in /var/log/auth.log /var/log/syslog /var/log/ruxbase-backup.log; do
    if sudo test -f "$file"; then
      sudo cat "$file" >>"$work/logs"
    fi
  done
  grep -aq 'superuser create' "$work/logs" || fail "the logs don't hold the commands that were run"
  if grep -aqF -f "$work/markers" "$work/logs"; then
    fail "a password is in the logs"
  fi
}

# verify_old checks that the old installation is back with all its data. It
# writes nothing.
verify_old() {
  wait_ready
  login
  [[ "$(records)" == "$expected_records" ]] || fail "records are missing in the old installation"
  [[ "$(file_checksum)" == "$checksum" ]] || fail "the file of the old installation differs"
}

add_record() {
  api -H "Content-Type: application/json" -d '{"title":"newer"}' -o /dev/null "$BASE/api/collections/docs/records"
  expected_records="$(records)"
}

current_project() {
  sudo docker compose config --format json | jq -er .name
}

finish_compose() {
  RUXBASE_BACKUP_FILE="$(backups | tail -n 1)"
  export RUXBASE_BACKUP_FILE
  local backup_records="$expected_records" good_archive="$RUXBASE_BACKUP_FILE"
  local original first_project first_records status
  original="$(current_project)"

  check "a preparation that stops after the stop returns to the old project"
  status=0
  interrupted "tee -a .env" compose-new-project || status=$?
  [[ "$status" -ne 0 ]] || fail "the interrupted preparation succeeded"
  step compose-state
  export RUXBASE_OLD_PROJECT="$original"
  step compose-return
  verify_old

  check "a failed restore returns to the old project"
  step compose-new-project
  sudo head -c 1000 "$good_archive" >"$work/damaged.zip"
  RUXBASE_BACKUP_FILE="$work/damaged.zip"
  status=0
  pasted compose-restore || status=$?
  [[ "$status" -ne 0 ]] || fail "the restore of a damaged archive succeeded"
  RUXBASE_BACKUP_FILE="$good_archive"
  step compose-return
  verify_old

  check "a return to a project without volumes is refused"
  status=0
  RUXBASE_OLD_PROJECT=no-such-project pasted compose-return || status=$?
  [[ "$status" -ne 0 && "$(current_project)" == "$original" ]] || fail "the project was changed"

  sleep 1 # the project name holds the time in seconds
  step compose-new-project
  step compose-restore
  verify_restored # writes a record that is newer than the backup
  first_project="$(current_project)"
  add_record
  first_records="$expected_records"

  check "a second restore keeps the data of the first"
  sleep 1
  step compose-new-project
  [[ "$RUXBASE_OLD_PROJECT" == "$first_project" ]] || fail "the old project is not the first restore"
  step compose-restore
  expected_records="$backup_records"
  verify_restored
  [[ "$(current_project)" != "$first_project" ]] ||
    fail "the second restore used the project of the first"

  check "a repeated restore that fails after a success refuses the cleanup"
  RUXBASE_BACKUP_FILE="$work/damaged.zip"
  status=0
  pasted compose-restore || status=$?
  [[ "$status" -ne 0 ]] || fail "the restore of a damaged archive succeeded"
  status=0
  pasted compose-cleanup || status=$?
  [[ "$status" -ne 0 ]] || fail "the cleanup ran after a failed repeated restore"
  [[ "$(sudo docker volume ls -q -f name="${first_project}_" | wc -l)" -eq 2 ]] ||
    fail "the cleanup removed the old volumes"
  RUXBASE_BACKUP_FILE="$good_archive"
  step compose-restore
  expected_records="$backup_records"
  verify_restored
  local report
  report="$(step compose-verify)"
  echo "$report"
  grep -qx "docs|$first_records" <<<"$report" || fail "the first restored project lost its newer record"
  grep -qx "docs|$expected_records" <<<"$report" || fail "no record count of the current project"

  check "the cleanup refuses the project in use"
  status=0
  RUXBASE_OLD_PROJECT="$(current_project)" pasted compose-cleanup || status=$?
  [[ "$status" -ne 0 ]] || fail "the cleanup accepted the project in use"
  verify_old

  check "the cleanup removes only the old project"
  sleep 4 # the authentication rate limit
  step compose-cleanup
  [[ -z "$(sudo docker volume ls -q -f name="${first_project}_")" ]] ||
    fail "the volumes of the old project are still there"
  [[ "$(sudo docker volume ls -q -f name="$(current_project)_" | wc -l)" -eq 2 ]] ||
    fail "the volumes of the current project are gone"
  verify_old

  check "the upgrade replaces the image and the proxy still answers"
  export RUXBASE_VERSION=next RUXBASE_CHECKOUT="$REPO"
  step compose-upgrade
  wait_ready
  curl -fsS --retry 10 --retry-all-errors --retry-delay 1 -o /dev/null "$BASE/api/health?ready"
  local container
  container="$(sudo docker compose ps -q ruxbase)"
  [[ "$(sudo docker inspect -f '{{.Config.Image}}' "$container")" == "ruxbase:next" ]] ||
    fail "the application does not run the new image"
  login
  [[ "$(records)" == "$expected_records" ]] || fail "records are missing after the upgrade"
}

# old_copies prints the databases and directories that a preparation or a return
# created.
old_copies() {
  sql "SELECT datname FROM pg_database WHERE datname LIKE 'ruxbase\\_%' ORDER BY 1"
  sudo find /var/lib -maxdepth 1 -name 'ruxbase.*'
}

finish_systemd() {
  step cron
  check "cron runs the backup"
  # run the installed line now instead of at night
  sudo sed -i 's/^17 2 \* \* \* /* * * * * /' /etc/cron.d/ruxbase-backup
  for _ in $(seq 1 75); do
    [[ "$(backups | wc -l)" -ge 2 ]] && break
    sleep 2
  done
  if [[ "$(backups | wc -l)" -lt 2 ]]; then
    sudo cat /var/log/ruxbase-backup.log >&2 || true
    fail "cron did not create a backup"
  fi
  sleep 5
  sudo rm /etc/cron.d/ruxbase-backup

  step metrics-token
  check "the metrics token reads the documented series"
  metrics="$(printf 'Authorization: Bearer %s\n' "$(sudo cat /etc/ruxbase/metrics.token)" |
    curl -fsS -H @- "$BASE/api/ops/metrics?format=prometheus")"
  for series in ruxbase_db_size_bytes ruxbase_db_pool_wait_count; do
    grep -q "^$series" <<<"$metrics" || fail "no $series metric"
  done

  RUXBASE_BACKUP_FILE="$(backups | tail -n 1)"
  export RUXBASE_BACKUP_FILE

  local backup_records="$expected_records" good_archive="$RUXBASE_BACKUP_FILE"
  local status output words first_old first_records

  check "old copies in the way stop the preparation before it changes anything"
  sudo mkdir /var/lib/ruxbase.old
  status=0
  pasted restore-prepare || status=$?
  [[ "$status" -ne 0 ]] || fail "the preparation ignored /var/lib/ruxbase.old"
  sudo rmdir /var/lib/ruxbase.old
  sudo -u postgres createdb ruxbase_old
  status=0
  pasted restore-prepare || status=$?
  [[ "$status" -ne 0 ]] || fail "the preparation ignored the database ruxbase_old"
  sudo -u postgres dropdb ruxbase_old
  systemctl is-active --quiet ruxbase || fail "the refused preparation stopped the application"
  [[ "$(old_copies)" == "" ]] || fail "the refused preparation renamed something: $(old_copies)"

  check "a connected session makes the rename fail and nothing is renamed"
  sudo -u postgres psql -X -q -d ruxbase -c 'SELECT pg_sleep(120)' </dev/null >/dev/null 2>&1 &
  local session=$!
  for _ in $(seq 1 20); do
    [[ -n "$(sql "SELECT 1 FROM pg_stat_activity WHERE query = 'SELECT pg_sleep(120)'")" ]] && break
    sleep 0.5
  done
  status=0
  pasted restore-prepare || status=$?
  [[ "$status" -ne 0 ]] || fail "the preparation succeeded although the rename failed"
  [[ "$(old_copies)" == "" ]] || fail "something was renamed: $(old_copies)"
  sql "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE query = 'SELECT pg_sleep(120)'" >/dev/null
  wait "$session" || true
  step restore-state
  sudo systemctl enable --now ruxbase
  verify_old

  # every later step of the preparation
  for words in "mv -T /var/lib/ruxbase" "install -d -m 0750" "CREATE DATABASE" "CREATE EXTENSION"; do
    check "a preparation that stops before '$words' returns to the old installation"
    sleep 1 # the names hold the time in seconds
    status=0
    output="$(interrupted "$words" restore-prepare 2>&1)" || status=$?
    echo "$output"
    [[ "$status" -ne 0 ]] || fail "the interrupted preparation succeeded"
    RUXBASE_OLD="$(sed -n 's/^Old copies: database ruxbase_old_\([0-9]*\),.*/\1/p' <<<"$output")"
    [[ -n "$RUXBASE_OLD" ]] || fail "the names of the old copies were not printed"
    export RUXBASE_OLD
    status=0
    pasted restore-prepare || status=$?
    [[ "$status" -ne 0 ]] || fail "a second preparation ran on a half prepared installation"
    step restore-state
    step restore-return
    verify_old
    status=0
    pasted restore-return || status=$?
    [[ "$status" -ne 0 ]] || fail "a second return found an old copy"
    systemctl is-active --quiet ruxbase || fail "the refused return stopped the application"
  done

  check "a failed restore leaves the application stopped and the archive in place"
  sleep 1
  step restore-prepare
  sudo head -c 1000 "$good_archive" >"$work/damaged.zip"
  RUXBASE_BACKUP_FILE="$work/damaged.zip"
  status=0
  pasted restore || status=$?
  [[ "$status" -ne 0 ]] || fail "the restore of a damaged archive succeeded"
  if systemctl is-active --quiet ruxbase; then
    fail "the application was started after the failed restore"
  fi
  sudo test -f /var/lib/restore.zip || fail "the archive was removed after the failed restore"
  if systemctl is-enabled --quiet ruxbase; then
    fail "a reboot would start the application after the failed restore"
  fi
  # also a started application must not let the cleanup delete the old data
  local start
  for start in "start" "enable --now"; do
    # shellcheck disable=SC2086
    sudo systemctl $start ruxbase
    status=0
    pasted restore-cleanup || status=$?
    [[ "$status" -ne 0 ]] || fail "the cleanup ran after a failed restore ($start)"
    [[ "$(sql "SELECT 1 FROM pg_database WHERE datname = 'ruxbase_old_$RUXBASE_OLD'")" == "1" ]] ||
      fail "the cleanup removed the old database"
    sudo test -d "/var/lib/ruxbase.old-$RUXBASE_OLD" || fail "the cleanup removed the old directory"
  done
  RUXBASE_BACKUP_FILE="$good_archive"
  step restore-return
  verify_old

  sleep 1
  step restore-prepare
  step restore
  first_old="$RUXBASE_OLD"
  verify_restored # writes a record that is newer than the backup
  add_record
  first_records="$expected_records"

  check "a second restore keeps the copies of the first"
  sleep 1
  step restore-prepare
  step restore
  expected_records="$backup_records"
  verify_restored

  check "a repeated restore that fails after a success refuses the cleanup"
  RUXBASE_BACKUP_FILE="$work/damaged.zip"
  status=0
  pasted restore || status=$?
  [[ "$status" -ne 0 ]] || fail "the restore of a damaged archive succeeded"
  if systemctl is-enabled --quiet ruxbase; then
    fail "a reboot would start the application after the failed restore"
  fi
  for start in "" "enable --now"; do
    # shellcheck disable=SC2086
    [[ -z "$start" ]] || sudo systemctl $start ruxbase
    status=0
    pasted restore-cleanup || status=$?
    [[ "$status" -ne 0 ]] || fail "the cleanup ran after a failed repeated restore"
    [[ "$(sql "SELECT 1 FROM pg_database WHERE datname = 'ruxbase_old_$RUXBASE_OLD'")" == "1" ]] ||
      fail "the cleanup removed the old database"
    sudo test -d "/var/lib/ruxbase.old-$RUXBASE_OLD" || fail "the cleanup removed the old directory"
  done
  RUXBASE_BACKUP_FILE="$good_archive"
  step restore
  expected_records="$backup_records"
  verify_restored
  [[ "$RUXBASE_OLD" != "$first_old" ]] || fail "the second restore used the names of the first"
  local report
  report="$(step restore-verify)"
  echo "$report"
  grep -q "The old copy is not in use" <<<"$report" || fail "the old copy was not checked"
  grep -qx "docs|$first_records" <<<"$report" || fail "the old database lost its newer record"
  grep -qx "docs|$expected_records" <<<"$report" || fail "no record count of the current database"

  check "the cleanup removes only the named copies"
  sleep 4 # the authentication rate limit
  step restore-cleanup
  [[ -z "$(sql "SELECT 1 FROM pg_database WHERE datname = 'ruxbase_old_$RUXBASE_OLD'")" ]] ||
    fail "the old database is still there"
  sudo test ! -e "/var/lib/ruxbase.old-$RUXBASE_OLD" || fail "the old directory is still there"
  [[ "$(sql "SELECT 1 FROM pg_database WHERE datname = 'ruxbase_old_$first_old'")" == "1" ]] ||
    fail "another old database was removed"
  sudo test -d "/var/lib/ruxbase.old-$first_old" || fail "another old directory was removed"
  verify_old

  check "the environment file is not written a second time"
  local env_sum
  env_sum="$(sudo sha256sum /etc/ruxbase/ruxbase.env)"
  status=0
  RUXBASE_ENCRYPTION_KEY="$(openssl rand -hex 16)" pasted env-file || status=$?
  [[ "$status" -ne 0 && "$(sudo sha256sum /etc/ruxbase/ruxbase.env)" == "$env_sum" ]] ||
    fail "the environment file was replaced"

  check "the server restarts after being killed"
  sudo systemctl kill --kill-whom=main -s KILL ruxbase
  sleep 2
  wait_ready
  [[ "$(systemctl show -p NRestarts --value ruxbase)" -ge 1 ]] || fail "systemd did not restart the server"
  [[ "$(records)" == "$expected_records" ]] || fail "records are missing after the restart"

  check "a stop is clean and the services start on boot"
  sudo systemctl stop ruxbase
  [[ "$(systemctl show -p Result --value ruxbase)" == "success" ]] || fail "the stop was not clean"
  sudo systemctl start ruxbase
  wait_ready
  for unit in ruxbase nginx postgresql cron; do
    [[ "$(systemctl is-enabled "$unit")" == "enabled" ]] || fail "$unit is not enabled"
  done
  sudo systemd-analyze verify --recursive-errors=no /etc/systemd/system/ruxbase.service
}

"finish_$FORM"
no_password_in_logs
echo "test-single-vps: PASS ($FORM)"
