---
title: "Run Ruxbase on one VPS"
description: "Ordered setup for one instance with Docker Compose or systemd: database role, secrets, TLS, backups, restore, upgrades and troubleshooting."
---

**The project has no production approval yet.** This is a setup recipe, not a
certification. Ruxbase is a development preview. Rehearse every step, including the
restore, on a disposable server before you keep data you cannot lose. Verify that the
commands match the version you install.

Scope: one Ruxbase instance, one PostgreSQL 17 or 18, local file storage, one Linux host.
The tested platform is Linux amd64; arm64 builds are only cross-compiled and not tested.
S3 file storage is not verified. For several instances see
[clustering](/ruxbase/operations/clustering/).

The example files are in
[`deploy/single-vps/`](https://github.com/ruxbase/ruxbase/tree/main/deploy/single-vps):
`compose.yaml`, `init-db.sql`, `nginx.conf`, `ruxbase.service` and `backup.sh`.

Follow steps 1 to 3 for **one** of the two forms, then steps 4 to 10.

The commands of the systemd form are executed from this page by
[`scripts/test-single-vps.sh`](https://github.com/ruxbase/ruxbase/blob/main/scripts/test-single-vps.sh)
on Ubuntu 24.04 and 26.04. Run them from the repository checkout, as a user with `sudo`, in one shell:
later commands use the variables that earlier ones set.

## 1. Prepare the host

- A supported Linux with current security updates, and a DNS name for the server.
- Open only SSH, 80 and 443 in the firewall. Never expose PostgreSQL or port 8090.
- Disk space for the database, the uploaded files and at least one backup of both.

Two roles matter. `ruxbase_app` is what the server connects with: it owns the Ruxbase
database and applies migrations on start, but is not `SUPERUSER`, `BYPASSRLS`,
`CREATEDB` or `CREATEROLE`. The PostgreSQL superuser only runs `init-db.sql` once.

Because `ruxbase_app` owns the tables, PostgreSQL row level security does not restrict
it: the API rules are enforced by the server. See
[row-level security](/ruxbase/authorization/row-level-security/).

## 2. Secrets

| Variable | Use | Rule |
| --- | --- | --- |
| `POSTGRES_PASSWORD` | PostgreSQL superuser (Compose) | random |
| `RUXBASE_APP_PASSWORD` | `ruxbase_app` | random, URL-safe (hex) |
| `RUXBASE_ENCRYPTION_KEY` | encrypts the stored settings (SMTP, S3, OAuth2 secrets) | exactly 32 characters: `openssl rand -hex 16` |

The key takes effect only with `--encryptionEnv=RUXBASE_ENCRYPTION_KEY`, and **every**
command needs that flag (`serve`, `superuser`, `restore`). Without it the settings are
stored unencrypted. The key is **not** part of any backup: keep a copy off the host, apart
from the backups. Without it an encrypted database cannot be loaded.

On an existing installation that did not use the flag, settings are encrypted the next
time they are saved.

## 3a. Docker Compose

Needs Docker Engine with the Compose plugin. From a checkout of the version you want:

```sh
sudo ./scripts/install-selfhosted.sh --dir /opt/ruxbase
```

It writes `/opt/ruxbase/.env` (mode 600) with new secrets, copies the example files,
builds the image `ruxbase:local` and starts PostgreSQL and Ruxbase on
`127.0.0.1:8090`. It never overwrites an existing file. To do the same by hand, copy
`deploy/single-vps/` to a directory, create `.env` there with the three secrets above and
`RUXBASE_ORIGINS`, then:

```sh
docker build -t ruxbase:local /path/to/checkout
docker compose up -d --wait postgres ruxbase
```

`init-db.sql` runs only when the database volume is empty. Run all further commands in
that directory, with `sudo` if root owns it. The compose file requires the secrets and publishes the application on
loopback only.

Set the public address in `.env`, then add the certificate and the proxy (step 4):

```sh
RUXBASE_ORIGINS=https://api.example.com
```

```sh
mkdir -p certs   # put fullchain.pem and privkey.pem here
docker compose --profile proxy up -d --wait
```

## 3b. Binary and systemd

1. Install PostgreSQL 17 or 18 with pgvector and the client tools, and nginx. Ports 80 and
   443 must be free: remove or stop a preinstalled web server. On Ubuntu:

   <!-- vps-test: packages -->
   ```sh
   export PG_MAJOR="${PG_MAJOR:-18}"
   sudo apt-get update
   sudo apt-get install -y postgresql-common ca-certificates
   sudo /usr/share/postgresql-common/pgdg/apt.postgresql.org.sh -y
   sudo apt-get install -y "postgresql-$PG_MAJOR" "postgresql-$PG_MAJOR-pgvector" \
     nginx openssl curl jq unzip rsync cron
   sudo systemctl enable --now postgresql
   ```

   `pg_lsclusters` must show the new cluster on port 5432. If it lists none, create it with
   `sudo pg_createcluster "$PG_MAJOR" main --start`. PostgreSQL listens on loopback
   only by default; keep it that way.

2. Set the values of this installation. Use your DNS name:

   <!-- vps-test: values -->
   ```sh
   export RUXBASE_DOMAIN=api.example.com
   export RUXBASE_APP_PASSWORD="$(openssl rand -hex 24)"
   export RUXBASE_ENCRYPTION_KEY="$(openssl rand -hex 16)"
   ```

   Copy the encryption key to your password manager now.

3. Create the role, database and extensions:

   <!-- vps-test: database -->
   ```sh
   sudo --preserve-env=RUXBASE_APP_PASSWORD -u postgres \
     psql -v ON_ERROR_STOP=1 < deploy/single-vps/init-db.sql
   ```

4. Install the binary from a release archive, or build it:

   <!-- vps-test: build -->
   ```sh
   CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "-s -w" -o ruxbase ./examples/base
   ```

   <!-- vps-test: install -->
   ```sh
   sudo install -m 0755 ruxbase /usr/local/bin/ruxbase
   sudo useradd --system --home-dir /var/lib/ruxbase --shell /usr/sbin/nologin ruxbase
   sudo install -d -m 0700 /etc/ruxbase
   ```

5. Write the environment file, readable by root only:

   <!-- vps-test: env-file -->
   ```sh
   sudo install -m 0600 /dev/null /etc/ruxbase/ruxbase.env
   sudo tee /etc/ruxbase/ruxbase.env >/dev/null <<EOF
   DATABASE_URL=postgres://ruxbase_app:$RUXBASE_APP_PASSWORD@127.0.0.1:5432/ruxbase?sslmode=disable
   RUXBASE_ENCRYPTION_KEY=$RUXBASE_ENCRYPTION_KEY
   RUXBASE_ORIGINS=https://$RUXBASE_DOMAIN
   RUXBASE_PG_DUMP=/usr/lib/postgresql/$PG_MAJOR/bin/pg_dump
   RUXBASE_PG_RESTORE=/usr/lib/postgresql/$PG_MAJOR/bin/pg_restore
   EOF
   ```

   `sslmode=disable` is for PostgreSQL on the same host. For a remote database use
   `sslmode=verify-full`.

6. Install, enable and start the unit:

   <!-- vps-test: unit -->
   ```sh
   sudo install -m 0644 deploy/single-vps/ruxbase.service /etc/systemd/system/
   sudo systemctl daemon-reload
   sudo systemctl enable --now postgresql ruxbase
   ```

## 4. TLS and reverse proxy

`nginx.conf` terminates TLS, redirects HTTP, sets HSTS, turns buffering off for the
realtime (server-sent events) stream, keeps idle streams open and limits the body size to
100 MB.

- Compose: put `fullchain.pem` and `privkey.pem` in `certs/`.
- Systemd: put them in `/etc/ruxbase/tls/`.

Get certificates from a public CA, for example with certbot, and reload nginx after each
renewal. **For a rehearsal only**, create a self-signed certificate:

<!-- vps-test: certificate -->
```sh
sudo install -d -m 0700 /etc/ruxbase/tls
sudo openssl req -x509 -newkey rsa:2048 -nodes -days 7 -subj "/CN=$RUXBASE_DOMAIN" \
  -addext "subjectAltName=DNS:$RUXBASE_DOMAIN" \
  -keyout /etc/ruxbase/tls/privkey.pem -out /etc/ruxbase/tls/fullchain.pem
```

With the systemd form, point the proxy at loopback and at your certificate, and remove the
distribution's default site:

<!-- vps-test: proxy -->
```sh
sed -e 's/server ruxbase:8090;/server 127.0.0.1:8090;/' \
  -e 's#/etc/nginx/certs/#/etc/ruxbase/tls/#' deploy/single-vps/nginx.conf |
  sudo tee /etc/nginx/conf.d/ruxbase.conf >/dev/null
sudo rm -f /etc/nginx/sites-enabled/default
sudo nginx -t
sudo systemctl enable nginx
sudo systemctl restart nginx
```

## 5. First superuser and server settings

The first start prints a one-time installer link in the log
(`docker compose logs ruxbase` or `journalctl -u ruxbase`). Open it with your public
`https://` address in place of the printed one, or create the account from the shell.
Read the password first (the argument is visible in the process list while the command
runs):

```sh
read -rsp 'Superuser password: ' RUXBASE_ADMIN_PASSWORD && export RUXBASE_ADMIN_PASSWORD
```

Compose:

```sh
docker compose exec ruxbase ruxbase superuser create admin@example.com "$RUXBASE_ADMIN_PASSWORD" \
  --dir=/app/ruxbase_data --encryptionEnv=RUXBASE_ENCRYPTION_KEY
```

systemd:

<!-- vps-test: superuser -->
```sh
sudo systemd-run --pipe --wait -p User=ruxbase -p EnvironmentFile=/etc/ruxbase/ruxbase.env \
  /usr/local/bin/ruxbase superuser create admin@example.com "$RUXBASE_ADMIN_PASSWORD" \
  --dir=/var/lib/ruxbase --encryptionEnv=RUXBASE_ENCRYPTION_KEY
```

Then set, in the dashboard settings or with the API:

- **Trusted proxy header** `X-Real-IP`. Without it every client has the proxy's address,
  so rate limits and logs are wrong. Only safe because port 8090 is on loopback.
- **Rate limits**: enable them. They are off on a new installation.
- **Application URL**: your `https://` address, used in e-mail links.
- **SMTP**, if users verify e-mail or reset passwords.

<!-- vps-test: settings -->
```sh
SUPERUSER_TOKEN="$(jq -n --arg p "$RUXBASE_ADMIN_PASSWORD" '{identity:"admin@example.com",password:$p}' |
  curl -fsS -H "Content-Type: application/json" --data-binary @- \
    "https://$RUXBASE_DOMAIN/api/collections/_superusers/auth-with-password" | jq -er .token)"
curl -fsS -o /dev/null -X PATCH "https://$RUXBASE_DOMAIN/api/settings" \
  -H "Authorization: $SUPERUSER_TOKEN" -H "Content-Type: application/json" \
  -d "{\"meta\":{\"appURL\":\"https://$RUXBASE_DOMAIN\"},\"trustedProxy\":{\"headers\":[\"X-Real-IP\"]},\"rateLimits\":{\"enabled\":true}}"
```

`--origins` (`RUXBASE_ORIGINS`) limits which browser origins may call the API; the default
of `serve` is `*`. List the origins of your frontends, separated by commas. Consider
limiting `/_/` in the proxy to your own addresses.

## 6. Health and stop

`GET /api/health` shows that the process answers. `GET /api/health?ready` returns 503 when
the database does not answer; use it for monitoring. Both forms allow 60 seconds to stop
(`stop_grace_period`, `TimeoutStopSec`) so that running jobs can finish. Requests still
open after about a second of shutdown are cut; clients must retry them.

## 7. Backups with cron

Local backups are on the same disk as the data, so a backup counts only after it is copied
to another machine. `backup.sh` creates a backup through the backup API, downloads it,
checks the archive, copies it with `rsync` to a mounted off-host directory or
`user@host:dir`, then applies retention. It needs `curl`, `jq`, `unzip` and `rsync`.

1. Create a superuser used only for backups, without multi-factor authentication. Choose
   its password, and the off-host destination:

   ```sh
   read -rsp 'Backup password: ' RUXBASE_BACKUP_PASSWORD && export RUXBASE_BACKUP_PASSWORD
   read -rp 'Off-host destination: ' RUXBASE_BACKUP_DEST && export RUXBASE_BACKUP_DEST
   ```

   Create the account as in step 5, or on systemd:

   <!-- vps-test: backup-user -->
   ```sh
   sudo systemd-run --pipe --wait -p User=ruxbase -p EnvironmentFile=/etc/ruxbase/ruxbase.env \
     /usr/local/bin/ruxbase superuser create backup@example.com "$RUXBASE_BACKUP_PASSWORD" \
     --dir=/var/lib/ruxbase --encryptionEnv=RUXBASE_ENCRYPTION_KEY
   ```

2. Write the configuration, readable by root only:

   <!-- vps-test: backup-config -->
   ```sh
   sudo install -d -m 0700 /etc/ruxbase
   sudo install -m 0600 /dev/null /etc/ruxbase/backup.conf
   sudo tee /etc/ruxbase/backup.conf >/dev/null <<EOF
   RUXBASE_URL=http://127.0.0.1:8090
   RUXBASE_BACKUP_EMAIL=backup@example.com
   RUXBASE_BACKUP_PASSWORD='$RUXBASE_BACKUP_PASSWORD'
   RUXBASE_BACKUP_DIR=/var/backups/ruxbase
   RUXBASE_BACKUP_DEST='$RUXBASE_BACKUP_DEST'
   RUXBASE_BACKUP_KEEP=14
   EOF
   ```

3. Install the script, run it once by hand, then schedule it. With Compose, take the
   script from the installation directory:

   <!-- vps-test: backup-run -->
   ```sh
   sudo install -m 0700 deploy/single-vps/backup.sh /usr/local/sbin/ruxbase-backup
   sudo /usr/local/sbin/ruxbase-backup /etc/ruxbase/backup.conf
   ```

   <!-- vps-test: cron -->
   ```sh
   sudo tee /etc/cron.d/ruxbase-backup >/dev/null <<'EOF'
   MAILTO=ops@example.com
   17 2 * * * root /usr/local/sbin/ruxbase-backup /etc/ruxbase/backup.conf >/var/log/ruxbase-backup.log 2>&1 || cat /var/log/ruxbase-backup.log
   EOF
   sudo systemctl enable --now cron
   ```

Exit codes: 0 success, 1 configuration, 2 sign in, 3 creation, 4 download or
verification, 5 off-host copy (the local copy is kept and nothing is removed). Cron mails
errors only if the host can send mail; also alert when the newest off-host file is older
than your interval.

Retention keeps the newest `RUXBASE_BACKUP_KEEP` files in the local directory, and in the
destination when it is a local mount. For `user@host:dir`, prune on the backup host. The
script deletes the server's copy of its own backup.

Limits: you can lose the changes since the last backup (for less, run WAL archiving
yourself); files stored in S3 are **not** in the backup, so use bucket versioning or your
own copy; `pg_dump` must be at least as new as the server. A backup contains everything,
including credentials: protect it like one.

## 8. Restore

Restore from the command line with `ruxbase restore`, with the application stopped. The
dashboard restore does not restore the database. You need the archive **and** the same
`RUXBASE_ENCRYPTION_KEY`. Restore into an **empty database and data directory**, with free
disk space for the extracted archive, and with the same or a newer Ruxbase version than
the one that made the backup. Practise this every month.

**Compose** (on a new host: step 3a first, with the old `.env` secrets, but start only
`postgres`):

```sh
docker compose up -d --wait postgres
sudo install -m 0400 -o 10001 -g 10001 cron_20260101020000.zip /root/restore.zip
docker compose run --rm --no-deps -v /root/restore.zip:/restore/backup.zip:ro ruxbase \
  restore /restore/backup.zip --yes \
  --dir=/app/ruxbase_data --encryptionEnv=RUXBASE_ENCRYPTION_KEY
docker compose --profile proxy up -d --wait
sudo rm /root/restore.zip
```

To keep the old data while you restore on the same host, stop the old stack
(`docker compose --profile proxy stop`) and run the commands above with
`docker compose -p ruxbase-restore`: a new project name gives new empty volumes. Keep
using that name afterwards, for example with `COMPOSE_PROJECT_NAME` in `.env`.

**systemd** (on a new host: steps 3b.1 to 3b.6 first, with the old encryption key).
Choose the archive:

```sh
read -rp 'Backup archive: ' RUXBASE_BACKUP_FILE && export RUXBASE_BACKUP_FILE
```

Keep the old data aside and create an empty database and data directory:

<!-- vps-test: restore-prepare -->
```sh
sudo systemctl stop ruxbase
sudo mv /var/lib/ruxbase /var/lib/ruxbase.old
sudo install -d -m 0750 -o ruxbase -g ruxbase /var/lib/ruxbase
sudo -u postgres psql -v ON_ERROR_STOP=1 \
  -c 'ALTER DATABASE ruxbase RENAME TO ruxbase_old' \
  -c 'CREATE DATABASE ruxbase OWNER ruxbase_app' \
  -c 'REVOKE CONNECT ON DATABASE ruxbase FROM PUBLIC'
sudo -u postgres psql -v ON_ERROR_STOP=1 -d ruxbase \
  -c 'CREATE EXTENSION vector' -c 'CREATE EXTENSION pgcrypto'
```

Then restore and start:

<!-- vps-test: restore -->
```sh
sudo install -m 0400 -o ruxbase "$RUXBASE_BACKUP_FILE" /var/lib/restore.zip
sudo systemd-run --pipe --wait -p User=ruxbase -p EnvironmentFile=/etc/ruxbase/ruxbase.env \
  /usr/local/bin/ruxbase restore /var/lib/restore.zip --yes \
  --dir=/var/lib/ruxbase --encryptionEnv=RUXBASE_ENCRYPTION_KEY
sudo systemctl start ruxbase
sudo rm /var/lib/restore.zip
```

**If a restore fails or is interrupted, do not start the application.** Fix the cause
(disk space, permissions, key) and run the same command with the same archive again. After
a killed process or a host crash, first check that no `pg_restore` is still running; see
[interrupted restore](/ruxbase/operations/overview/#interrupted-restore). After a restore,
check record counts, a few files, signing in and that the collections you expect to be
restricted still are. Remove `ruxbase_old` and `/var/lib/ruxbase.old` only after that.

## 9. Upgrade and rollback

Read the [changelog](https://github.com/ruxbase/ruxbase/blob/main/CHANGELOG.md) for
required actions. Migrations run on start and are not reversible.

SQL RPC functions are now resolved by schema and name. If you expose SQL functions, run
the read-only
[check of the exposed functions](/ruxbase/operations/overview/#check-exposures-before-and-after-upgrading)
before and after upgrading from a version without this change.

1. Run the backup script and confirm the off-host copy. Rehearse on a copy first.
2. Compose: `docker build -t ruxbase:<version> .` in the new checkout, keep the previous
   image, set `RUXBASE_IMAGE=ruxbase:<version>` in `.env`, then
   `docker compose --profile proxy up -d --wait`.
   systemd: `sudo cp -p /usr/local/bin/ruxbase /usr/local/bin/ruxbase.previous`, stop,
   install the new binary, start.
3. Check `?ready`, sign in, and read a restricted collection.

**Rollback** is the previous version plus the backup from step 1, restored into an empty
database and data directory as in step 8. Data written after that backup is lost. Do not
start an older binary on an upgraded database unless the release notes allow it.

## 10. Monitoring

| Watch | How | Alert when |
| --- | --- | --- |
| Readiness | `GET /api/health?ready` from outside the host | not 200 |
| Disk and memory | host monitoring | less than 20% free; OOM kills |
| Errors and latency | proxy access log (`status`, `rt`) | 5xx or latency rise |
| Database pool and internals | `GET /api/ops/metrics?format=prometheus`, `GET /api/ops/alerts` (superuser token) | an alert, or an expected series disappears |
| Backups | age and size of the newest off-host file; cron output | older than the interval |
| Certificate | expiry date | less than 14 days |

Metrics need a superuser token. To scrape them, create a token with a limited lifetime
and renew it before it expires. It has full superuser rights: keep it readable by the
monitoring agent only.

<!-- vps-test: metrics-token -->
```sh
SUPERUSER_ID="$(curl -fsS -G "https://$RUXBASE_DOMAIN/api/collections/_superusers/records" \
  --data-urlencode "filter=email='admin@example.com'" \
  -H "Authorization: $SUPERUSER_TOKEN" | jq -er '.items[0].id')"
sudo install -m 0600 /dev/null /etc/ruxbase/metrics.token
curl -fsS -X POST "https://$RUXBASE_DOMAIN/api/collections/_superusers/impersonate/$SUPERUSER_ID" \
  -H "Authorization: $SUPERUSER_TOKEN" -H "Content-Type: application/json" \
  -d '{"duration": 2592000}' | jq -jer .token | sudo tee /etc/ruxbase/metrics.token >/dev/null
```

A Prometheus scrape job and two alert rules:

```yaml
scrape_configs:
  - job_name: ruxbase
    scheme: https
    metrics_path: /api/ops/metrics
    params: { format: [prometheus] }
    authorization: { credentials_file: /etc/ruxbase/metrics.token }
    static_configs:
      - targets: [api.example.com]
```

```yaml
groups:
  - name: ruxbase
    rules:
      - alert: RuxbaseMetricsMissing
        expr: up{job="ruxbase"} == 0 or absent(ruxbase_db_size_bytes)
        for: 5m
      - alert: RuxbaseDatabasePoolWaits
        expr: increase(ruxbase_db_pool_wait_count[5m]) > 0
        for: 10m
```

There is no readiness or HTTP error metric: probe `?ready` and watch the proxy log.

## Troubleshooting

| Symptom | Check |
| --- | --- |
| `?ready` returns 503 | PostgreSQL running, reachable and not out of disk; then the server log |
| Requests answer 503 | the database is unavailable or the connection pool is exhausted: check `?ready` and the server log. A write may still have been stored if the connection was lost at commit |
| Start fails with an AES key size or decryption error | the key is not 32 characters, or not the one that encrypted the settings |
| Start fails with a settings error without any key change | `--encryptionEnv` is missing on an encrypted database |
| Migration or permission error on start | extensions and RLS roles from `init-db.sql` exist; `ruxbase_app` owns the database |
| Backup fails | free space on the data volume and in the staging directory; `pg_dump` version |
| Restore fails or was interrupted | step 8: keep the app stopped and repeat with the same archive |
| Realtime disconnects or arrives in bursts | proxy buffering and timeouts; clients must reconnect and reload |
| All clients hit rate limits together | the trusted proxy header is not set |
| `db_pool_wait` alert | requests waited for a connection since the previous check; look for slow queries before raising `RUXBASE_DB_MAX_CONNS` |
