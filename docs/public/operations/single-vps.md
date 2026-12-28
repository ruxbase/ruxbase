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

Commands of both forms are executed from this page by
[`scripts/test-single-vps.sh`](https://github.com/ruxbase/ruxbase/blob/main/scripts/test-single-vps.sh):
the systemd form on Ubuntu 24.04 and 26.04, the Compose form on Ubuntu 24.04. Use `bash`, as a user
with `sudo`, and stay in one shell: later commands use the variables that earlier ones set. Commands
joined with `&&` stop at the first failure; don't continue with the next block then.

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

<!-- vps-test: compose-install -->
```sh
sudo ./scripts/install-selfhosted.sh --dir /opt/ruxbase
```

It writes `/opt/ruxbase/.env` (mode 600) with new secrets, copies the example files,
builds the image `ruxbase:local` and starts PostgreSQL and Ruxbase on
`127.0.0.1:8090`. It never overwrites an existing file, and it refuses a directory that
holds another `compose.yaml`, such as the checkout itself. To do the same by hand, copy
`deploy/single-vps/` to a directory, create `.env` there with the three secrets above and
`RUXBASE_ORIGINS`, then:

```sh
docker build -t ruxbase:local /path/to/checkout
docker compose up -d --wait postgres ruxbase
```

`init-db.sql` runs only when the database volume is empty. Run all further commands in
that directory, with `sudo` if root owns it. The compose file requires the secrets and publishes the application on
loopback only.

Set the public address (your DNS name) in `.env`:

```sh
export RUXBASE_DOMAIN=api.example.com
```

<!-- vps-test: compose-origins -->
```sh
cd /opt/ruxbase &&
  sudo sed -i "s#^RUXBASE_ORIGINS=.*#RUXBASE_ORIGINS=https://$RUXBASE_DOMAIN#" .env &&
  sudo mkdir -p certs
```

Put `fullchain.pem` and `privkey.pem` in `certs/` (step 4), then start the proxy:

<!-- vps-test: compose-proxy -->
```sh
sudo docker compose --profile proxy up -d --wait
```

## 3b. Binary and systemd

1. Install PostgreSQL 17 or 18 with pgvector and the client tools, and nginx. Ports 80 and
   443 must be free: remove or stop a preinstalled web server. On Ubuntu:

   <!-- vps-test: packages -->
   ```sh
   export PG_MAJOR="${PG_MAJOR:-18}"
   sudo apt-get update &&
     sudo apt-get install -y postgresql-common ca-certificates &&
     sudo /usr/share/postgresql-common/pgdg/apt.postgresql.org.sh -y &&
     sudo apt-get install -y "postgresql-$PG_MAJOR" "postgresql-$PG_MAJOR-pgvector" \
       nginx openssl curl jq unzip rsync cron &&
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
   sudo install -m 0755 ruxbase /usr/local/bin/ruxbase &&
     sudo useradd --system --home-dir /var/lib/ruxbase --shell /usr/sbin/nologin ruxbase &&
     sudo install -d -m 0700 /etc/ruxbase
   ```

5. Write the environment file, readable by root only:

   <!-- vps-test: env-file -->
   ```sh
   sudo test ! -e /etc/ruxbase/ruxbase.env &&
   sudo install -m 0600 /dev/null /etc/ruxbase/ruxbase.env &&
   sudo tee /etc/ruxbase/ruxbase.env >/dev/null <<EOF
   DATABASE_URL=postgres://ruxbase_app:$RUXBASE_APP_PASSWORD@127.0.0.1:5432/ruxbase?sslmode=disable
   RUXBASE_ENCRYPTION_KEY=$RUXBASE_ENCRYPTION_KEY
   RUXBASE_ORIGINS=https://$RUXBASE_DOMAIN
   RUXBASE_PG_DUMP=/usr/lib/postgresql/$PG_MAJOR/bin/pg_dump
   RUXBASE_PG_RESTORE=/usr/lib/postgresql/$PG_MAJOR/bin/pg_restore
   EOF
   ```

   The block does nothing if the file exists, because a new encryption key would make the
   stored settings unreadable: edit the file instead.

   `sslmode=disable` is for PostgreSQL on the same host. For a remote database use
   `sslmode=verify-full`.

6. Install, enable and start the unit:

   <!-- vps-test: unit -->
   ```sh
   sudo install -m 0644 deploy/single-vps/ruxbase.service /etc/systemd/system/ &&
     sudo systemctl daemon-reload &&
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
sudo install -d -m 0700 /etc/ruxbase/tls &&
sudo openssl req -x509 -newkey rsa:2048 -nodes -days 7 -subj "/CN=$RUXBASE_DOMAIN" \
  -addext "subjectAltName=DNS:$RUXBASE_DOMAIN" \
  -keyout /etc/ruxbase/tls/privkey.pem -out /etc/ruxbase/tls/fullchain.pem
```

With the systemd form, point the proxy at loopback and at your certificate, and remove the
distribution's default site. Running the block again replaces your changes to
`/etc/nginx/conf.d/ruxbase.conf`:

<!-- vps-test: proxy -->
```sh
sed -e 's/server ruxbase:8090;/server 127.0.0.1:8090;/' \
  -e 's#/etc/nginx/certs/#/etc/ruxbase/tls/#' deploy/single-vps/nginx.conf |
  sudo tee /etc/nginx/conf.d/ruxbase.conf >/dev/null &&
  sudo rm -f /etc/nginx/sites-enabled/default &&
  sudo nginx -t &&
  sudo systemctl enable nginx &&
  sudo systemctl restart nginx
```

## 5. First superuser and server settings

The first start prints a one-time installer link in the log
(`sudo docker compose logs ruxbase` or `sudo journalctl -u ruxbase`). Open it with your public
`https://` address in place of the printed one, or create the account from the shell.
The systemd commands for this need systemd 254 or later.

```sh
IFS= read -rsp 'Superuser password: ' RUXBASE_ADMIN_PASSWORD && export RUXBASE_ADMIN_PASSWORD
```

The password goes on standard input to a short shell in the container or unit, which passes
it to `ruxbase`. So `sudo`, systemd and Docker don't record it, but it is in the process list
while that command runs. Never write a password as an argument of `sudo`, `systemd-run` or
`docker`: they log their arguments.

Compose:

<!-- vps-test: compose-superuser -->
```sh
printf '%s\n' "$RUXBASE_ADMIN_PASSWORD" |
  sudo docker compose exec -T ruxbase bash -c 'IFS= read -r password && exec ruxbase superuser create \
    --dir=/app/ruxbase_data --encryptionEnv=RUXBASE_ENCRYPTION_KEY -- admin@example.com "$password"'
```

systemd:

<!-- vps-test: superuser -->
```sh
printf '%s\n' "$RUXBASE_ADMIN_PASSWORD" |
  sudo systemd-run --pipe --wait --expand-environment=no \
    -p User=ruxbase -p EnvironmentFile=/etc/ruxbase/ruxbase.env \
    /bin/bash -c 'IFS= read -r password && exec /usr/local/bin/ruxbase superuser create \
      --dir=/var/lib/ruxbase --encryptionEnv=RUXBASE_ENCRYPTION_KEY -- admin@example.com "$password"'
```

Then set, in the dashboard settings or with the API:

- **Trusted proxy header** `X-Real-IP`. Without it every client has the proxy's address,
  so rate limits and logs are wrong. Only safe because port 8090 is on loopback.
- **Rate limits**: enable them. They are off on a new installation.
- **Application URL**: your `https://` address, used in e-mail links.
- **SMTP**, if users verify e-mail or reset passwords.

<!-- vps-test: settings -->
```sh
SUPERUSER_TOKEN="$(jq -n '{identity:"admin@example.com",password:env.RUXBASE_ADMIN_PASSWORD}' |
  curl -fsS -H "Content-Type: application/json" --data-binary @- \
    "https://$RUXBASE_DOMAIN/api/collections/_superusers/auth-with-password" | jq -er .token)" &&
printf 'Authorization: %s\n' "$SUPERUSER_TOKEN" |
curl -fsS -o /dev/null -X PATCH "https://$RUXBASE_DOMAIN/api/settings" \
  -H @- -H "Content-Type: application/json" \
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

A local destination must already exist; the script never creates it. Use a directory
**inside** the mount, not the mount point itself: with the storage mounted at `/mnt/offsite`,
create `/mnt/offsite/ruxbase` once. When the mount is missing, so is that directory, and the
script ends with code 5. `mountpoint /mnt/offsite` shows whether it is mounted. Give each host
its own destination directory: retention removes the oldest `cron_*.zip` files in it,
whichever host wrote them.

1. Create a superuser used only for backups, without multi-factor authentication. Choose
   its password, and the off-host destination:

   ```sh
   IFS= read -rsp 'Backup password: ' RUXBASE_BACKUP_PASSWORD && export RUXBASE_BACKUP_PASSWORD
   read -rp 'Off-host destination: ' RUXBASE_BACKUP_DEST && export RUXBASE_BACKUP_DEST
   ```

   Create the account as in step 5. Compose:

   <!-- vps-test: compose-backup-user -->
   ```sh
   printf '%s\n' "$RUXBASE_BACKUP_PASSWORD" |
     sudo docker compose exec -T ruxbase bash -c 'IFS= read -r password && exec ruxbase superuser create \
       --dir=/app/ruxbase_data --encryptionEnv=RUXBASE_ENCRYPTION_KEY -- backup@example.com "$password"'
   ```

   systemd:

   <!-- vps-test: backup-user -->
   ```sh
   printf '%s\n' "$RUXBASE_BACKUP_PASSWORD" |
     sudo systemd-run --pipe --wait --expand-environment=no \
       -p User=ruxbase -p EnvironmentFile=/etc/ruxbase/ruxbase.env \
       /bin/bash -c 'IFS= read -r password && exec /usr/local/bin/ruxbase superuser create \
         --dir=/var/lib/ruxbase --encryptionEnv=RUXBASE_ENCRYPTION_KEY -- backup@example.com "$password"'
   ```

2. Write the configuration, readable by root only:

   <!-- vps-test: backup-config -->
   ```sh
   sudo install -d -m 0700 /etc/ruxbase &&
   sudo install -m 0600 /dev/null /etc/ruxbase/backup.conf &&
   sudo tee /etc/ruxbase/backup.conf >/dev/null <<EOF
   RUXBASE_URL=http://127.0.0.1:8090
   RUXBASE_BACKUP_EMAIL=backup@example.com
   RUXBASE_BACKUP_PASSWORD=$(printf '%q' "$RUXBASE_BACKUP_PASSWORD")
   RUXBASE_BACKUP_DIR=/var/backups/ruxbase
   RUXBASE_BACKUP_DEST=$(printf '%q' "$RUXBASE_BACKUP_DEST")
   RUXBASE_BACKUP_KEEP=14
   EOF
   ```

3. Install the script, run it once by hand, then schedule it. Compose, in the installation
   directory:

   <!-- vps-test: compose-backup-run -->
   ```sh
   sudo install -m 0700 backup.sh /usr/local/sbin/ruxbase-backup &&
     sudo /usr/local/sbin/ruxbase-backup /etc/ruxbase/backup.conf
   ```

   systemd, in the checkout:

   <!-- vps-test: backup-run -->
   ```sh
   sudo install -m 0700 deploy/single-vps/backup.sh /usr/local/sbin/ruxbase-backup &&
     sudo /usr/local/sbin/ruxbase-backup /etc/ruxbase/backup.conf
   ```

   <!-- vps-test: cron -->
   ```sh
   sudo tee /etc/cron.d/ruxbase-backup >/dev/null <<'EOF' &&
   MAILTO=ops@example.com
   17 2 * * * root /usr/local/sbin/ruxbase-backup /etc/ruxbase/backup.conf >/var/log/ruxbase-backup.log 2>&1 || cat /var/log/ruxbase-backup.log
   EOF
   sudo systemctl enable --now cron
   ```

Exit codes: 0 success, 1 configuration, 2 sign in, 3 creation, 4 download or
verification, 5 off-host copy (the local copy is kept and nothing is removed). Cron mails
errors only if the host can send mail; also alert when the newest off-host file is older
than your interval.

After code 4 or 5 the backup stays on the server, inside its data directory, and after code 5
also in the staging directory. If the failure lasts, remove old ones (dashboard: Settings,
Backups) before they fill the disk.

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

The old data is kept aside under its own name. **No command before "Clean up" deletes
it.** After an interrupted preparation or restore, the old copy can be the only valid copy of
your data: read [if it stopped](#if-the-preparation-or-restore-stopped) before you remove
anything.

Choose the archive:

```sh
read -rp 'Backup archive: ' RUXBASE_BACKUP_FILE && export RUXBASE_BACKUP_FILE
```

### Compose restore

In the installation directory (on a new host: step 3a first, with the old `.env` secrets, but
start only `postgres`). To keep the old data while you restore on the same host, first stop
the old stack and give the restore a project name that was never used, which gives new empty
volumes. The last `COMPOSE_PROJECT_NAME` line in `.env` names the installation from then on;
`backup.conf` and the other commands need no change. Run this block once for each restore,
not again to repeat a failed one. **Write down the project name it prints:** it is the old
installation.

<!-- vps-test: compose-new-project -->
```sh
RUXBASE_OLD_PROJECT="$(sudo docker compose config --format json | jq -er .name)" &&
  export RUXBASE_OLD_PROJECT &&
  echo "Old project, kept: $RUXBASE_OLD_PROJECT" &&
  sudo docker compose --profile proxy stop &&
  printf '\nCOMPOSE_PROJECT_NAME=ruxbase-restore-%s\n' "$(date -u +%Y%m%d%H%M%S)" |
  sudo tee -a .env >/dev/null
```

Then restore and start:

<!-- vps-test: compose-restore -->
```sh
sudo docker compose --profile proxy stop &&
  sudo docker compose up -d --wait postgres &&
  sudo install -m 0400 -o 10001 -g 10001 "$RUXBASE_BACKUP_FILE" /root/restore.zip &&
  sudo docker compose run --rm --no-deps -v /root/restore.zip:/restore/backup.zip:ro ruxbase \
    restore /restore/backup.zip --yes \
    --dir=/app/ruxbase_data --encryptionEnv=RUXBASE_ENCRYPTION_KEY &&
  sudo docker compose --profile proxy up -d --wait &&
  sudo docker compose --profile proxy restart proxy &&
  sudo rm /root/restore.zip
```

### systemd restore

In the checkout (on a new host: steps 3b.1 to 3b.6 first, with the old encryption key). The
preparation checks first and changes nothing if an earlier copy is in the way. Then it
renames the database and the data directory with the current UTC time in their names,
`ruxbase_old_TIME` and `/var/lib/ruxbase.old-TIME`, and creates empty ones. **Write down the
names it prints.**

<!-- vps-test: restore-prepare -->
```sh
export RUXBASE_OLD="$(date -u +%Y%m%d%H%M%S)"
RUXBASE_STATE="$(sudo -u postgres psql -X -qAt -v ON_ERROR_STOP=1 -d ruxbase -c \
  "SELECT CASE WHEN to_regclass('public._collections') IS NULL THEN 'ruxbase holds no installation'
   WHEN EXISTS (SELECT FROM pg_database WHERE datname IN ('ruxbase_old', 'ruxbase_old_$RUXBASE_OLD'))
   THEN 'an old database is in the way' ELSE 'ok' END")" &&
  { [ "$RUXBASE_STATE" = ok ] || { echo "$RUXBASE_STATE" >&2; false; }; } &&
  sudo test -d /var/lib/ruxbase &&
  sudo test ! -e /var/lib/ruxbase.old &&
  sudo test ! -e "/var/lib/ruxbase.old-$RUXBASE_OLD" &&
  echo "Old copies: database ruxbase_old_$RUXBASE_OLD, directory /var/lib/ruxbase.old-$RUXBASE_OLD" &&
  sudo rm -f /etc/ruxbase/restored &&
  sudo systemctl disable --now ruxbase &&
  sudo -u postgres psql -v ON_ERROR_STOP=1 \
    -c "ALTER DATABASE ruxbase RENAME TO ruxbase_old_$RUXBASE_OLD" &&
  sudo mv -T /var/lib/ruxbase "/var/lib/ruxbase.old-$RUXBASE_OLD" &&
  sudo install -d -m 0750 -o ruxbase -g ruxbase /var/lib/ruxbase &&
  sudo -u postgres psql -v ON_ERROR_STOP=1 \
    -c 'CREATE DATABASE ruxbase OWNER ruxbase_app' \
    -c 'REVOKE CONNECT ON DATABASE ruxbase FROM PUBLIC' &&
  sudo -u postgres psql -v ON_ERROR_STOP=1 -d ruxbase \
    -c 'CREATE EXTENSION vector' -c 'CREATE EXTENSION pgcrypto' &&
  echo "Prepared: ruxbase is empty" ||
  { echo "STOPPED: don't restore, see 'If the preparation or restore stopped'" >&2; false; }
```

The preparation also disables the service, so that a reboot can't start the application on the
empty or half restored database. The restore and return blocks enable it again.

Only after it ended with `Prepared`, restore and start:

<!-- vps-test: restore -->
```sh
sudo rm -f /etc/ruxbase/restored &&
  sudo systemctl disable --now ruxbase &&
  sudo install -m 0400 -o ruxbase "$RUXBASE_BACKUP_FILE" /var/lib/restore.zip &&
  sudo systemd-run --pipe --wait -p User=ruxbase -p EnvironmentFile=/etc/ruxbase/ruxbase.env \
    /usr/local/bin/ruxbase restore /var/lib/restore.zip --yes \
    --dir=/var/lib/ruxbase --encryptionEnv=RUXBASE_ENCRYPTION_KEY &&
  sudo touch /etc/ruxbase/restored &&
  sudo systemctl enable --now ruxbase &&
  sudo rm /var/lib/restore.zip
```

`ruxbase restore` does not refuse a database that holds data: never run a restore block
without the step before it that gives an empty target.

### If the preparation or restore stopped

**If a restore fails or is interrupted, do not start the application.** Fix the cause
(disk space, permissions, key) and run the same restore block with the same archive again.
After a killed process or a host crash, first check that no `pg_restore` is still running; see
[interrupted restore](/ruxbase/operations/overview/#interrupted-restore).

To see the state, with commands that change nothing. Compose:

<!-- vps-test: compose-state -->
```sh
sudo sed -n 's/^COMPOSE_PROJECT_NAME=//p' .env | tail -n 1
sudo docker compose ls -a
sudo docker volume ls
```

No line from the first command means the project is `ruxbase-prod`. systemd:

<!-- vps-test: restore-state -->
```sh
sudo -u postgres psql -X -c "SELECT datname FROM pg_database WHERE datname LIKE 'ruxbase%' ORDER BY 1"
sudo find /var/lib -maxdepth 1 -name 'ruxbase*'
systemctl is-active ruxbase || true
```

| What you see | What it means | What to do |
| --- | --- | --- |
| Compose: the last project name is still the old one | No new project was made | Return to the old project (below) |
| Compose: the last project name is `ruxbase-restore-…` | The old volumes are unchanged; the new ones can be incomplete | Run the restore block again, or return |
| systemd: no `ruxbase_old_TIME` and no `ruxbase.old-TIME` | Nothing was renamed | `sudo systemctl enable --now ruxbase` |
| systemd: `ruxbase_old_TIME` or `ruxbase.old-TIME` exists, and the preparation did not end with `Prepared` | The old data is in the names with `TIME`; where one of the two is missing, that part is still `ruxbase` or `/var/lib/ruxbase` | Return to the old installation, then run the preparation again |
| systemd: both exist, the preparation ended with `Prepared`, the restore failed | The old data is complete under the names with `TIME` | Run the restore block again, or return |

**Return to the old installation, Compose.** Enter the old project name. The block refuses a
name that has no volumes:

```sh
read -rp 'Old project: ' RUXBASE_OLD_PROJECT && export RUXBASE_OLD_PROJECT
```

<!-- vps-test: compose-return -->
```sh
sudo docker volume inspect "${RUXBASE_OLD_PROJECT:?}_postgres_data" \
    "${RUXBASE_OLD_PROJECT}_ruxbase_data" >/dev/null &&
  sudo docker compose --profile proxy stop &&
  printf '\nCOMPOSE_PROJECT_NAME=%s\n' "$RUXBASE_OLD_PROJECT" | sudo tee -a .env >/dev/null &&
  sudo docker compose --profile proxy up -d --wait &&
  sudo docker compose --profile proxy restart proxy
```

**Return to the old installation, systemd.** Enter the time from the names of the old copies:

```sh
read -rp 'Time in the names of the old copies: ' RUXBASE_OLD && export RUXBASE_OLD
```

The block works from every state above and can be repeated. It deletes nothing: a new
database or directory that is in the way is renamed to `ruxbase_unused_TIME` or
`/var/lib/ruxbase.unused-TIME`.

<!-- vps-test: restore-return -->
```sh
{ sudo test -d "/var/lib/ruxbase.old-${RUXBASE_OLD:?}" ||
    [ "$(sudo -u postgres psql -X -qAt -c \
      "SELECT 1 FROM pg_database WHERE datname = 'ruxbase_old_$RUXBASE_OLD'")" = 1 ] ||
    { echo "No old copy with the time $RUXBASE_OLD: nothing was changed" >&2; false; }; } &&
  sudo rm -f /etc/ruxbase/restored &&
  sudo systemctl disable --now ruxbase &&
  sudo -u postgres psql -X -v ON_ERROR_STOP=1 <<SQL &&
SELECT 'ALTER DATABASE ruxbase RENAME TO ruxbase_unused_$RUXBASE_OLD'
WHERE EXISTS (SELECT FROM pg_database WHERE datname = 'ruxbase')
  AND EXISTS (SELECT FROM pg_database WHERE datname = 'ruxbase_old_$RUXBASE_OLD') \gexec
SELECT 'ALTER DATABASE ruxbase_old_$RUXBASE_OLD RENAME TO ruxbase'
WHERE EXISTS (SELECT FROM pg_database WHERE datname = 'ruxbase_old_$RUXBASE_OLD') \gexec
SQL
  { sudo test ! -d "/var/lib/ruxbase.old-$RUXBASE_OLD" ||
    { { sudo test ! -e /var/lib/ruxbase ||
          sudo mv -T /var/lib/ruxbase "/var/lib/ruxbase.unused-$RUXBASE_OLD"; } &&
        sudo mv -T "/var/lib/ruxbase.old-$RUXBASE_OLD" /var/lib/ruxbase; }; } &&
  sudo systemctl enable --now ruxbase
```

An earlier version of this page used the names `ruxbase_old` and `/var/lib/ruxbase.old`, and the
preparation refuses to run while one of them exists. **Do not remove them before you know
what they hold:** after an interrupted preparation, `/var/lib/ruxbase.old` can hold the only copy
of your files. Look at them with the commands above. To keep them and go on, rename them
(`ALTER DATABASE ruxbase_old RENAME TO ruxbase_old_earlier`, `sudo mv -T
/var/lib/ruxbase.old /var/lib/ruxbase.old-earlier`).

### Verify before cleanup

Until these checks pass, **the old copy may be your only valid data.** Check all of them:

1. The application runs on the new database and data directory, and nothing uses the old copy
   (the block below).
2. The record counts and the number of files are what you expect. The old copy can hold newer
   data than the backup.
3. Open some files in the application.
4. Sign in as a superuser and as an ordinary user.
5. Request a restricted collection without signing in
   (`curl -i https://YOUR_DOMAIN/api/collections/NAME/records`): it must be refused or
   return no records.

Compose, with `RUXBASE_OLD_PROJECT` set to the old project. The block prints the volumes that
the running application uses, then the counts of the current and of the old project:

<!-- vps-test: compose-verify -->
```sh
RUXBASE_PROJECT="$(sudo docker compose config --format json | jq -er .name)" &&
  [ "${RUXBASE_OLD_PROJECT:?}" != "$RUXBASE_PROJECT" ] &&
  sudo docker compose ps -q ruxbase |
    xargs sudo docker inspect -f '{{range .Mounts}}{{println .Name}}{{end}}' &&
  sudo docker volume inspect "${RUXBASE_OLD_PROJECT}_postgres_data" \
    "${RUXBASE_OLD_PROJECT}_ruxbase_data" >/dev/null &&
  sudo docker compose -p "$RUXBASE_OLD_PROJECT" up -d --wait postgres &&
  for project in "$RUXBASE_PROJECT" "$RUXBASE_OLD_PROJECT"; do
    echo "== $project"
    sudo docker compose -p "$project" exec -T postgres \
      psql -X -qAt -v ON_ERROR_STOP=1 -U postgres -d ruxbase <<'SQL'
SELECT format('SELECT %L, count(*) FROM %I', name, name)
FROM _collections WHERE type <> 'view' ORDER BY name \gexec
SQL
    volume="$(sudo docker volume inspect -f '{{.Mountpoint}}' "${project}_ruxbase_data")"
    echo "files: $(sudo find "$volume" -path '*/storage/*' -type f | wc -l)"
  done &&
  sudo docker compose -p "$RUXBASE_OLD_PROJECT" stop
```

systemd, with `RUXBASE_OLD` set to the time of the old copy:

<!-- vps-test: restore-verify -->
```sh
systemctl is-active ruxbase &&
  sudo -u postgres psql -X -c "SELECT datname, usename, count(*) AS sessions FROM pg_stat_activity
    WHERE datname LIKE 'ruxbase%' GROUP BY 1, 2 ORDER BY 1" &&
  [ "$(sudo -u postgres psql -X -qAt -c \
    "SELECT count(*) FROM pg_stat_activity WHERE datname = 'ruxbase_old_${RUXBASE_OLD:?}'")" = 0 ] &&
  [ -z "$(sudo find /proc/[0-9]*/fd -lname "/var/lib/ruxbase.old-$RUXBASE_OLD*" 2>/dev/null)" ] &&
  echo "The old copy is not in use" &&
  for database in ruxbase "ruxbase_old_$RUXBASE_OLD"; do
    echo "== $database"
    sudo -u postgres psql -X -qAt -v ON_ERROR_STOP=1 -d "$database" <<'SQL'
SELECT format('SELECT %L, count(*) FROM %I', name, name)
FROM _collections WHERE type <> 'view' ORDER BY name \gexec
SQL
  done &&
  for directory in /var/lib/ruxbase "/var/lib/ruxbase.old-$RUXBASE_OLD"; do
    echo "$directory: $(sudo find "$directory" -path '*/storage/*' -type f | wc -l) files"
  done
```

### Clean up

The old copies use disk space. Delete one only after the checks above. Both blocks first make a
fresh backup of the restored system and copy it off the host (step 7), and delete nothing if
that fails. Set the old project or time again if you use another shell.

Compose. `sudo docker volume ls` lists the volumes of all projects by project name (the first
installation is `ruxbase-prod`). The block refuses the project in use:

<!-- vps-test: compose-cleanup -->
```sh
RUXBASE_PROJECT="$(sudo docker compose config --format json | jq -er .name)" &&
  [ "${RUXBASE_OLD_PROJECT:?}" != "$RUXBASE_PROJECT" ] &&
  [ -n "$(sudo docker compose ps -q --status running ruxbase)" ] &&
  sudo /usr/local/sbin/ruxbase-backup /etc/ruxbase/backup.conf &&
  sudo docker compose -p "$RUXBASE_OLD_PROJECT" --profile proxy down --volumes
```

systemd. The block refuses unless the service is enabled and running and the last restore
succeeded (it leaves `/etc/ruxbase/restored`):

<!-- vps-test: restore-cleanup -->
```sh
systemctl is-active --quiet ruxbase &&
  systemctl is-enabled --quiet ruxbase &&
  sudo test -f /etc/ruxbase/restored &&
  sudo /usr/local/sbin/ruxbase-backup /etc/ruxbase/backup.conf &&
  sudo -u postgres dropdb "ruxbase_old_${RUXBASE_OLD:?}" &&
  sudo rm -rf "/var/lib/ruxbase.old-${RUXBASE_OLD:?}"
```

Copies named `unused` come from a return to the old installation and hold what was in the new
one. Remove them the same way, by their full names, when you know you don't need them.

## 9. Upgrade and rollback

Read the [changelog](https://github.com/ruxbase/ruxbase/blob/main/CHANGELOG.md) for
required actions. Migrations run on start and are not reversible.

SQL RPC functions are now resolved by schema and name. If you expose SQL functions, run
the read-only
[check of the exposed functions](/ruxbase/operations/overview/#check-exposures-before-and-after-upgrading)
before and after upgrading from a version without this change.

1. Run the backup script and confirm the off-host copy. Rehearse on a copy first.
2. Compose: keep the previous image. Name the new version and the path of its checkout,
   for example `export RUXBASE_VERSION=next RUXBASE_CHECKOUT="$HOME/ruxbase"`, then run in
   the installation directory. The proxy is restarted because it keeps the address of the
   replaced container. Use a new `RUXBASE_VERSION` each time: building an existing tag again
   replaces that image:

   <!-- vps-test: compose-upgrade -->
   ```sh
   sudo docker build -t "ruxbase:$RUXBASE_VERSION" "$RUXBASE_CHECKOUT" &&
     printf '\nRUXBASE_IMAGE=ruxbase:%s\n' "$RUXBASE_VERSION" | sudo tee -a .env >/dev/null &&
     sudo docker compose --profile proxy up -d --wait &&
     sudo docker compose --profile proxy restart proxy
   ```

   systemd, in the new checkout after building the binary. Run it once for each upgrade: a
   second run replaces `ruxbase.previous` with the new binary:

   ```sh
   sudo cp -p /usr/local/bin/ruxbase /usr/local/bin/ruxbase.previous &&
     sudo systemctl stop ruxbase &&
     sudo install -m 0755 ruxbase /usr/local/bin/ruxbase &&
     sudo systemctl start ruxbase
   ```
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
SUPERUSER_ID="$(printf 'Authorization: %s\n' "$SUPERUSER_TOKEN" |
  curl -fsS -G "https://$RUXBASE_DOMAIN/api/collections/_superusers/records" \
    --data-urlencode "filter=email='admin@example.com'" -H @- | jq -er '.items[0].id')" &&
sudo install -d -m 0700 /etc/ruxbase &&
sudo install -m 0600 /dev/null /etc/ruxbase/metrics.token &&
printf 'Authorization: %s\n' "$SUPERUSER_TOKEN" |
curl -fsS -X POST "https://$RUXBASE_DOMAIN/api/collections/_superusers/impersonate/$SUPERUSER_ID" \
  -H @- -H "Content-Type: application/json" \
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
| Restore fails or was interrupted | step 8, "If the preparation or restore stopped": keep the app stopped; delete nothing |
| Realtime disconnects or arrives in bursts | proxy buffering and timeouts, and the expiry of the auth token ([stream lifetime](https://github.com/ruxbase/ruxbase/blob/main/docs/REALTIME.md#stream-lifetime)); clients must reconnect and reload |
| All clients hit rate limits together | the trusted proxy header is not set |
| `db_pool_wait` alert | requests waited for a connection since the previous check; look for slow queries before raising `RUXBASE_DB_MAX_CONNS` |
