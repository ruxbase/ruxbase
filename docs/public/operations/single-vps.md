---
title: "Run Ruxbase on one VPS"
description: "Ordered setup for one instance with Docker Compose or systemd: database role, secrets, TLS, backups, restore, upgrades and troubleshooting."
---

**This is a setup recipe, not a production certification.** Ruxbase is a development
preview. Rehearse every step, including the restore, on a disposable server before you
keep data you cannot lose. Verify that the commands match the version you install.

Scope: one Ruxbase instance, one PostgreSQL 17 or 18, local file storage, one Linux host.
For several instances see [clustering](/ruxbase/operations/clustering/).

The example files are in
[`deploy/single-vps/`](https://github.com/ruxbase/ruxbase/tree/main/deploy/single-vps):
`compose.yaml`, `init-db.sql`, `nginx.conf`, `ruxbase.service` and `backup.sh`.

Follow steps 1 to 3 for **one** of the two forms, then steps 4 to 10.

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

1. Install PostgreSQL 17 or 18, its pgvector package and the matching client tools
   (`pg_dump`, `pg_restore`), and nginx.
2. Create the role, database and extensions (the password comes from the environment):

   ```sh
   export RUXBASE_APP_PASSWORD="$(openssl rand -hex 24)"
   sudo --preserve-env=RUXBASE_APP_PASSWORD -u postgres \
     psql -v ON_ERROR_STOP=1 < deploy/single-vps/init-db.sql
   ```

3. Install the binary from a release archive, or build it with
   `go build -trimpath -o ruxbase ./examples/base`, and create the service user:

   ```sh
   sudo install -m 0755 ruxbase /usr/local/bin/ruxbase
   sudo useradd --system --home-dir /var/lib/ruxbase --shell /usr/sbin/nologin ruxbase
   sudo install -d -m 0700 /etc/ruxbase
   ```

4. Create `/etc/ruxbase/ruxbase.env`, owner root, mode 0600:

   ```sh
   DATABASE_URL=postgres://ruxbase_app:<password>@127.0.0.1:5432/ruxbase?sslmode=disable
   RUXBASE_ENCRYPTION_KEY=<32 characters>
   RUXBASE_ORIGINS=https://api.example.com
   # Set if the client tools are not in PATH:
   # RUXBASE_PG_DUMP=/usr/lib/postgresql/18/bin/pg_dump
   # RUXBASE_PG_RESTORE=/usr/lib/postgresql/18/bin/pg_restore
   ```

   `sslmode=disable` is for PostgreSQL on the same host. For a remote database use
   `sslmode=verify-full`.

5. Install and start the unit:

   ```sh
   sudo install -m 0644 deploy/single-vps/ruxbase.service /etc/systemd/system/
   sudo systemctl daemon-reload
   sudo systemctl enable --now ruxbase
   ```

## 4. TLS and reverse proxy

`nginx.conf` terminates TLS, redirects HTTP, sets HSTS, turns buffering off for the
realtime (server-sent events) stream, keeps idle streams open, limits the body size to
100 MB and logs paths without query strings (they can carry file and backup tokens).

- Compose: put `fullchain.pem` and `privkey.pem` in `certs/`.
- Systemd: copy `nginx.conf` to `/etc/nginx/conf.d/ruxbase.conf`, change
  `server ruxbase:8090` to `server 127.0.0.1:8090` and the two certificate paths.
  `http2 on` needs nginx 1.25.1 or newer; on older versions remove it.

Get certificates from a public CA, for example with certbot, and reload nginx after each
renewal. A self-signed certificate is only for rehearsal.

## 5. First superuser and server settings

The first start prints a one-time installer link in the log
(`docker compose logs ruxbase` or `journalctl -u ruxbase`). Open it with your public
`https://` address in place of the printed one, or create the account from the shell
(the password then appears in the process list and shell history):

```sh
# Compose
docker compose exec ruxbase ruxbase superuser create admin@example.com '<password>' \
  --dir=/app/ruxbase_data --encryptionEnv=RUXBASE_ENCRYPTION_KEY

# systemd
sudo systemd-run --pipe --wait -p User=ruxbase -p EnvironmentFile=/etc/ruxbase/ruxbase.env \
  /usr/local/bin/ruxbase superuser create admin@example.com '<password>' \
  --dir=/var/lib/ruxbase --encryptionEnv=RUXBASE_ENCRYPTION_KEY
```

Then set, in the dashboard settings or with `PATCH /api/settings`:

- **Trusted proxy header** `X-Real-IP`. Without it every client has the proxy's address,
  so rate limits and logs are wrong. Only safe because port 8090 is on loopback.
- **Rate limits**: enable them. They are off on a new installation.
- **Application URL**: your `https://` address, used in e-mail links.
- **SMTP**, if users verify e-mail or reset passwords.

```sh
curl -X PATCH https://api.example.com/api/settings \
  -H "Authorization: $SUPERUSER_TOKEN" -H "Content-Type: application/json" \
  -d '{"meta":{"appURL":"https://api.example.com"},"trustedProxy":{"headers":["X-Real-IP"]},"rateLimits":{"enabled":true}}'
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

1. Create a superuser used only for backups (step 5), without multi-factor authentication.
2. Create `/etc/ruxbase/backup.conf`, owner root, mode 0600:

   ```sh
   RUXBASE_URL=http://127.0.0.1:8090
   RUXBASE_BACKUP_EMAIL=backup@example.com
   RUXBASE_BACKUP_PASSWORD='<password>'
   RUXBASE_BACKUP_DIR=/var/backups/ruxbase
   RUXBASE_BACKUP_DEST=backup@backup-host:/srv/ruxbase
   RUXBASE_BACKUP_KEEP=14
   ```

3. Install the script, run it once by hand, then schedule it:

   ```sh
   sudo install -m 0700 backup.sh /usr/local/sbin/ruxbase-backup
   sudo /usr/local/sbin/ruxbase-backup /etc/ruxbase/backup.conf
   ```

   ```sh
   # /etc/cron.d/ruxbase-backup
   MAILTO=ops@example.com
   17 2 * * * root /usr/local/sbin/ruxbase-backup /etc/ruxbase/backup.conf >/var/log/ruxbase-backup.log || cat /var/log/ruxbase-backup.log
   ```

Exit codes: 0 success, 1 configuration, 2 sign in, 3 creation, 4 download or
verification, 5 off-host copy (the local copy is kept and nothing is removed). Cron mails
errors only if the host can send mail; also alert when the newest off-host file is older
than your interval.

Retention keeps the newest `RUXBASE_BACKUP_KEEP` files in the local directory, and in the
destination when it is a local mount. For `user@host:dir`, prune on the backup host. The
script deletes the server's copy of its own backup.

Limits: you can lose the changes since the last backup (for less, run WAL archiving
yourself); files stored in S3 are **not** in the backup; `pg_dump` must be at least as new
as the server. A backup contains everything, including credentials: protect it like one.

## 8. Restore

Restore from the command line with `ruxbase restore`, with the application stopped. The
dashboard restore does not restore the database. You need the archive **and** the same
`RUXBASE_ENCRYPTION_KEY`. Restore into an empty database and data directory, with the same
or a newer Ruxbase version than the one that made the backup. Practise this every month.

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

**systemd** (on a new host: steps 3b.1 to 3b.5 first). To reuse a host, keep the old data
aside, then create an empty database:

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

```sh
sudo install -m 0400 -o ruxbase cron_20260101020000.zip /var/lib/restore.zip
sudo systemd-run --pipe --wait -p User=ruxbase -p EnvironmentFile=/etc/ruxbase/ruxbase.env \
  /usr/local/bin/ruxbase restore /var/lib/restore.zip --yes \
  --dir=/var/lib/ruxbase --encryptionEnv=RUXBASE_ENCRYPTION_KEY
sudo systemctl start ruxbase
sudo rm /var/lib/restore.zip
```

**If a restore fails, do not start the application.** The database step is a single
transaction, but the files are replaced afterwards, so a failure there leaves them
incomplete. Fix the cause (disk space, permissions, key) and run the same command with
the same archive again. After a restore, check record counts, a few files, signing in and
that the collections you expect to be restricted still are. See also
[restore notes](/ruxbase/operations/overview/).

## 9. Upgrade and rollback

Read the [changelog](https://github.com/ruxbase/ruxbase/blob/main/CHANGELOG.md) for
required actions. Migrations run on start and are not reversible.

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

## Troubleshooting

| Symptom | Check |
| --- | --- |
| `?ready` returns 503 | PostgreSQL running, reachable and not out of disk; then the server log |
| Sign-in or writes fail with 401 or 400 during an incident | check `?ready` first: a database outage does not always show as a 5xx |
| Start fails with an AES key size or decryption error | the key is not 32 characters, or not the one that encrypted the settings |
| Start fails with a settings error without any key change | `--encryptionEnv` is missing on an encrypted database |
| Migration or permission error on start | extensions and RLS roles from `init-db.sql` exist; `ruxbase_app` owns the database |
| Backup fails | free space on the data volume and in the staging directory; `pg_dump` version. A failed backup can leave a temporary file in `.pb_temp_to_delete` in the data directory; a restart clears it |
| Restore fails | step 8: keep the app stopped and repeat with the same archive |
| Realtime disconnects or arrives in bursts | proxy buffering and timeouts; clients must reconnect and reload |
| All clients hit rate limits together | the trusted proxy header is not set |
| `db_pool_wait` alert remains after a spike | the counters are totals since start; watch whether they still grow |
