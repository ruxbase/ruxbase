# A11 secondary certification report: PR 130

- Candidate commit: f704fccb84995f58989b34cc1b12c6d1d7ae5ac6
- Candidate tree: ef9621204567e17c068c85bb0f66a725c7b0ee67
- Merge base: 5a5ea3b3110b00a694213c9772a7861a0ab56a11
- Agent: A11 (claude-opus-5-6), session a57285c2170ecb201, invoked for this candidate 2026-12-27T16:22:41Z. A11 did not write, design or fix any part of the candidate and did not read the other assessment.

## Scope

The whole pull request, 24 changed files. The same agent read all of it on commit 3e166a01 and the later changes on 2a8e2fda. The difference
to 2a8e2fda, 3 files, was read in full here. All steps of the guide were also read once more for a second run.

## Findings

### S-130-7 (medium, mandatory, resolved): A second Compose restore on the same host overwrote the data that the guide says is kept

Found on commit 2a8e2fda. Each restore now gets a project name with the date and time. The workflow restores twice and finds the newer record of the first restored project still in its database. The guide also says that ruxbase restore does not refuse a database with data.

### S-130-8 (low, not mandatory, resolved): The advice of the installer's error did not fit an existing installation

The message now tells an existing installation to use step 9 and says why.

### S-130-9 (low, not mandatory, resolved): systemd-run --expand-environment needs systemd 254 or newer

The guide says so.

### S-130-1 (medium, mandatory, resolved): The installer started the quickstart stack when it ran without --dir in the checkout

Fixed on commit 2a8e2fda. The probe was repeated on this commit: refused with code 1.

### S-130-2 (medium, mandatory, resolved): backup.sh reported an off-host copy when the destination was not mounted

Fixed on commit 2a8e2fda, where the probe was repeated. The script is unchanged since then, and the workflow tests it on this commit.

### S-130-3 (low, not mandatory, resolved): The changelog did not tell existing users which password to set

Fixed on commit 2a8e2fda.

### S-130-4 (low, not mandatory, resolved): The password was briefly a process argument of jq

Fixed on commit 2a8e2fda.

### S-130-5 (low, not mandatory, resolved): A password with a single quote broke the backup configuration

Fixed on commit 2a8e2fda.

### S-130-6 (low, not mandatory, resolved): Failed runs leave a copy on the server

Documented on commit 2a8e2fda.

### S-130-10 (low, not mandatory, open): A second installer run from a newer checkout is an upgrade without a warning

If compose.yaml did not change, the installer runs again, builds ruxbase:local from the new source and restarts the server. Migrations then run, and the tag no longer points to the previous image. An installation that already names another image with RUXBASE_IMAGE is not affected. The guide describes upgrades without the installer and asks for a backup first, so this needs a deviation from it. A sentence in step 9 or a check for an existing .env would help.

### S-130-11 (low, not mandatory, open): The systemd preparation can stop halfway if only one old copy was removed

If /var/lib/ruxbase.old was deleted but the database ruxbase_old was not, the block moves the data directory and then stops at the database. Nothing is lost, but /var/lib/ruxbase.old now holds the current files, and the guide's advice to remove both old copies would delete them. The guide asks to remove both before the next restore, which avoids it. A check of both names before the first change would be safer.

## Steps that are run a second time

- Database, account and installation blocks stop with an error, because the role, account or user exists. They change no data.
- The environment file is kept. The address, cron, metrics token and settings blocks write the same kind of content again.
- The proxy block replaces own changes, and the systemd upgrade block replaces the previous binary. The guide says so for both.
- The certificate block replaces the certificate. The guide marks it as for a rehearsal only.
- A Compose restore gets new volumes. A repeated systemd preparation stops at the existing directory, see S-130-11 for the exception.
- A restore block without its preparation replaces the data. The guide now warns about it.
- An upgrade with a used version name replaces that image. The guide now says so. See S-130-10 for the installer.

## Security review

The workflow keeps read-only permissions, uses no secret, pins its actions by commit and does not keep the checkout credentials. Passwords
are not arguments of sudo, systemd-run or docker, and the workflow finds none in the system logs. The example files publish only the proxy.
No authorization or exposure defect was found.

## Tests

- workflow single-vps-guide, run 52136927778 on this commit: systemd form on Ubuntu 24.04 and 26.04, Compose form on 24.04 with two restores; results and check lines read: passed.
- the block for the new project name, run twice with stubs: two different names, the last line counts, a missing line end in .env does no harm, and nothing is written if the old stack cannot be stopped: passed.
- the block for the environment file, run twice with a stub: the second run is refused and the first key stays: passed.
- installer without --dir in the checkout: refused: passed.
- go test ./tests/e2e, the two tests of the deploy command and the guide and the two installer tests (PostgreSQL 18): passed.
- scripts/test-single-vps.sh --check: passed.
- on commit 2a8e2fda, backup.sh unchanged since: destination whose mount is missing: code 5, nothing created; password and destination with special characters; password not in the arguments of jq: passed.
- on commit 3e166a01, server code unchanged since: backup.sh failure codes, retention, two runs in the same second: passed.
- on commit 3e166a01, server code unchanged since: server as ruxbase_app: migrations, sign-in, encrypted settings, files, realtime, metrics, strict RLS, restore into an empty database (PostgreSQL 18): passed.
- on commit 3e166a01, server code unchanged since: start with a 64 character key, another key and without --encryptionEnv: refused: passed.
- Docker Compose form, run locally: not run, no container engine was used on the review machine; covered by the workflow on this commit.
- scripts/test-single-vps.sh from start to end, run locally: not run, it changes the machine and needs Linux; covered by the workflow single-vps-guide on this commit.
- PostgreSQL 17 and full suites: not run, left to the required CI of this pull request, pending when this record was written.

## Limitations

- Results marked with an earlier commit are reused. Since commit 2a8e2fda only the guide, the installer's message and the test script changed.
- The second run of the other steps was checked by reading, except where a test is listed.
- Own probes ran on macOS with PostgreSQL 18, without pgvector, nginx and systemd.
- rsync to a remote host was not tested.
- The systemd upgrade block, the rollback and the removal of old copies are not run by the workflow and were only read.

## Verdict

PASS

No mandatory finding is open. S-130-10 and S-130-11 are low and can go to the backlog. This covers only the commit and tree named above,
together with the required CI on both PostgreSQL versions. The guide is a setup recipe and not a production approval. Merge, release and
deployment remain owner decisions.
