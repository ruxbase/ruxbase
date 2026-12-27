#!/usr/bin/env bash
# Creates a backup through the API, downloads it and copies it off the host.
# Run it from cron. Needs curl, jq, unzip and rsync.
#
# Configuration file (first argument, mode 0600) with shell assignments:
#   RUXBASE_URL=http://127.0.0.1:8090
#   RUXBASE_BACKUP_EMAIL=backup@example.com   # a superuser used only for backups
#   RUXBASE_BACKUP_PASSWORD=...
#   RUXBASE_BACKUP_DIR=/var/backups/ruxbase   # local staging directory
#   RUXBASE_BACKUP_DEST=/mnt/offsite/ruxbase  # user@host:dir, or a directory that
#                                             # exists inside a mount; one per host
#   RUXBASE_BACKUP_KEEP=14                    # copies kept in the staging directory
#
# Exit codes: 0 ok, 1 configuration, 2 sign in, 3 create, 4 download or verify,
# 5 off-host copy. Retention runs only after a successful off-host copy.
set -euo pipefail
umask 077

fail() {
  local code="$1"
  shift
  echo "ruxbase-backup: $*" >&2
  exit "$code"
}

config="${1:-/etc/ruxbase/backup.conf}"
[[ -r "$config" ]] || fail 1 "cannot read the configuration file $config"
# shellcheck source=/dev/null
source "$config"

for name in RUXBASE_URL RUXBASE_BACKUP_EMAIL RUXBASE_BACKUP_PASSWORD RUXBASE_BACKUP_DIR RUXBASE_BACKUP_DEST; do
  [[ -n "${!name:-}" ]] || fail 1 "$name is not set"
done
keep="${RUXBASE_BACKUP_KEEP:-14}"
[[ "$keep" =~ ^[1-9][0-9]*$ ]] || fail 1 "RUXBASE_BACKUP_KEEP must be a positive number"
for tool in curl jq unzip rsync; do
  command -v "$tool" >/dev/null 2>&1 || fail 1 "$tool is required"
done

mkdir -p "$RUXBASE_BACKUP_DIR"
work="$(mktemp -d "$RUXBASE_BACKUP_DIR/.work.XXXXXX")"
trap 'rm -rf "$work"' EXIT

# Secrets go through files and stdin, not through process arguments.
token="$(RUXBASE_BACKUP_EMAIL="$RUXBASE_BACKUP_EMAIL" RUXBASE_BACKUP_PASSWORD="$RUXBASE_BACKUP_PASSWORD" \
  jq -n '{identity:env.RUXBASE_BACKUP_EMAIL,password:env.RUXBASE_BACKUP_PASSWORD}' |
  curl -fsS --max-time 30 -H 'Content-Type: application/json' --data-binary @- \
    "$RUXBASE_URL/api/collections/_superusers/auth-with-password" |
  jq -er .token)" || fail 2 "sign in failed"
printf 'Authorization: %s\n' "$token" >"$work/auth"

name="cron_$(date -u +%Y%m%d%H%M%S).zip"
jq -n --arg n "$name" '{name:$n}' |
  curl -fsS --max-time 3600 -H @"$work/auth" -H 'Content-Type: application/json' --data-binary @- \
    "$RUXBASE_URL/api/backups" >/dev/null || fail 3 "backup creation failed"

file_token="$(curl -fsS --max-time 30 -X POST -H @"$work/auth" "$RUXBASE_URL/api/files/token" |
  jq -er .token)" || fail 4 "cannot get a download token"
printf 'url = "%s/api/backups/%s?token=%s"\n' "$RUXBASE_URL" "$name" "$file_token" |
  curl -fsS --max-time 3600 -o "$work/$name" -K - || fail 4 "download of $name failed"
unzip -tqq "$work/$name" >/dev/null || fail 4 "$name is not a readable archive"
mv "$work/$name" "$RUXBASE_BACKUP_DIR/$name"

# A destination without a host must exist: rsync would create it on the local disk
# when the off-host storage is not mounted.
if [[ ! "$RUXBASE_BACKUP_DEST" =~ ^[^/]*: && ! -d "$RUXBASE_BACKUP_DEST" ]]; then
  fail 5 "the destination $RUXBASE_BACKUP_DEST does not exist: is the storage mounted? (the local copy is kept)"
fi
rsync -t "$RUXBASE_BACKUP_DIR/$name" "$RUXBASE_BACKUP_DEST/" ||
  fail 5 "off-host copy of $name failed (the local copy is kept)"

# Retention. The server copy of this run is removed: it only uses space on the
# data volume.
curl -fsS --max-time 30 -X DELETE -H @"$work/auth" "$RUXBASE_URL/api/backups/$name" >/dev/null ||
  echo "ruxbase-backup: could not delete the server copy of $name" >&2
# The names sort by time.
prune() {
  find "$1" -maxdepth 1 -type f -name 'cron_*.zip' | sort -r | tail -n "+$((keep + 1))" |
    while IFS= read -r old; do rm -f -- "$old"; done
}
prune "$RUXBASE_BACKUP_DIR"
if [[ -d "$RUXBASE_BACKUP_DEST" ]]; then
  prune "$RUXBASE_BACKUP_DEST"
fi

echo "ruxbase-backup: $name copied to off-host storage"
