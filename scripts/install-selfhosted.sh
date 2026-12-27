#!/usr/bin/env bash
# Single-host installer for Ruxbase with Docker Compose, run from a repository checkout.
# Generates private-by-default credentials without exposing secrets to stdout, builds
# the image and starts PostgreSQL and Ruxbase on 127.0.0.1. TLS, backups and the rest:
# docs/public/operations/single-vps.md.
set -euo pipefail

TARGET_DIR="."
DRY_RUN=0

while [[ $# -gt 0 ]]; do
  case "$1" in
    --dir)
      TARGET_DIR="$2"
      shift 2
      ;;
    --dry-run)
      DRY_RUN=1
      shift
      ;;
    -h|--help)
      echo "Usage: $0 [--dir <directory>] [--dry-run]"
      exit 0
      ;;
    *)
      echo "Unknown argument: $1" >&2
      exit 1
      ;;
  esac
done

generate_secret() {
  local bytes="${1:-24}"
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -hex "$bytes"
  else
    LC_ALL=C tr -dc 'a-f0-9' < /dev/urandom | head -c $((bytes * 2))
  fi
}

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DEPLOY_SOURCE="$REPO_ROOT/deploy/single-vps"

# Another compose file, such as the quickstart of the repository root, would be
# started instead of the production stack.
if [[ -e "$TARGET_DIR/compose.yaml" ]] && ! cmp -s "$TARGET_DIR/compose.yaml" "$DEPLOY_SOURCE/compose.yaml"; then
  echo "Error: $TARGET_DIR holds a different compose.yaml. Nothing was written." >&2
  echo "New installation: use an empty directory, $0 --dir /opt/ruxbase" >&2
  echo "Existing installation: don't run the installer, upgrade as in step 9 of" >&2
  echo "docs/public/operations/single-vps.md. New secrets would not match its database." >&2
  exit 1
fi

mkdir -p "$TARGET_DIR"
ENV_FILE="$TARGET_DIR/.env"

if [[ ! -f "$ENV_FILE" ]]; then
  PG_PASS="$(generate_secret 24)"
  APP_PASS="$(generate_secret 24)"
  ENC_KEY="$(generate_secret 16)" # 16 random bytes = the required 32 characters

  (
    umask 077
    cat > "$ENV_FILE" <<EOF
# Ruxbase Self-Hosted Environment (private-by-default, generated $(date -u +%Y-%m-%dT%H:%M:%SZ))
# Keep a copy of RUXBASE_ENCRYPTION_KEY outside this host: backups do not contain it.
POSTGRES_PASSWORD=$PG_PASS
RUXBASE_APP_PASSWORD=$APP_PASS
RUXBASE_ENCRYPTION_KEY=$ENC_KEY
RUXBASE_ORIGINS=http://127.0.0.1:8090
RUXBASE_DB_MAX_CONNS=20
EOF
  )
  chmod 600 "$ENV_FILE"
  echo "Initialized private environment file at $ENV_FILE (mode 600, credentials redacted)."
else
  echo "Existing environment file preserved at $ENV_FILE."
fi

for file in compose.yaml init-db.sql nginx.conf backup.sh ruxbase.service; do
  if [[ ! -f "$TARGET_DIR/$file" ]]; then
    cp "$DEPLOY_SOURCE/$file" "$TARGET_DIR/$file"
  fi
done
# The users inside the containers must be able to read these mounted files.
chmod 644 "$TARGET_DIR/init-db.sql" "$TARGET_DIR/nginx.conf"

if [[ "$DRY_RUN" -eq 1 ]]; then
  echo "Dry-run complete: workspace initialized at $TARGET_DIR (no containers started)."
  exit 0
fi

if ! command -v docker >/dev/null 2>&1; then
  echo "Error: docker is required for full installation." >&2
  exit 1
fi

echo "Building the Ruxbase image from $REPO_ROOT..."
docker build -t ruxbase:local "$REPO_ROOT"
echo "Starting PostgreSQL and Ruxbase..."
(cd "$TARGET_DIR" && docker compose up -d --wait postgres ruxbase)
echo "Ruxbase is running on http://127.0.0.1:8090 (loopback only)."
echo "Create the first superuser with the link in: docker compose logs ruxbase"
