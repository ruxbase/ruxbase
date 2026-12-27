# A11 primary certification of PR 130, round 3

- Candidate commit: f704fccb84995f58989b34cc1b12c6d1d7ae5ac6
- Candidate tree: ef9621204567e17c068c85bb0f66a725c7b0ee67
- Merge base with main: 5a5ea3b3110b00a694213c9772a7861a0ab56a11
- Reviewer: A11, read-only, did not take part in the implementation

## Scope

The whole candidate, 24 changed files: a guide for one Ruxbase instance on one VPS, example files, a backup script, a test that follows the guide, corrections of the installer, the deploy command, docker-compose.yml and the operations documents. The difference to the round 2 candidate (3 files) was read in full; for the unchanged part the readings of rounds 1 and 2 count.

## Findings

### Open, not mandatory

- A11P-9 (low, not mandatory, open): the systemd preparation block can stop halfway. If the data directory was moved and the rename of the database then fails, for example because only the database `ruxbase_old` was left or a session is connected, the application is stopped, the live files are in `/var/lib/ruxbase.old`, and a second run stops at the move. Nothing is lost by the block itself, but the guide then says to remove both old copies before the next restore, and in this state that directory holds the live files. A sentence on moving it back, or renaming the database before the directory, closes this.
- A11P-10 (info, not mandatory, open): running the installer again from a newer checkout with an unchanged compose.yaml rebuilds the tag `ruxbase:local` and starts it. For an installation that still uses this tag, this is an upgrade without the backup and the previous image of step 9. The new message appears only if compose.yaml differs.

### Resolved in this candidate

- A11P-8 (high): each Compose restore gets a project name with the time in seconds, so its volumes are new. The guide says to run this block once for each restore, that `ruxbase restore` accepts a database that holds data, and how to remove the volumes of an old project. The test restores twice, compares the names, and reads a record from the first project that was written after the backup. With the former fixed name it would fail.

### Resolved earlier and still correct

- A11P-1 (high): passwords go on standard input and are not in the arguments that the host logs. The test searches the logs and first requires that the logged commands are found.
- A11P-2 (high): the restore and preparation blocks stop at the first failure. The test runs the failing cases of the systemd form without stopping on errors.
- A11P-3 (medium), A11P-4, A11P-5, A11P-6 and A11P-7 (low): resolved as described in round 2.

### Steps that are executed a second time

All blocks were read for this case. The database block stops at the first statement because the role exists. The environment file is kept, so the encryption key is not replaced. The account blocks fail if the account exists. The installer keeps an existing .env. The backup configuration, the schedule and the metrics token are written again with the current values. The proxy block and the systemd upgrade have a warning, and the certificate block is marked as for a rehearsal only. The two remaining points are A11P-9 and A11P-10.

## Tests

| Test | Result |
| --- | --- |
| Workflow run 52136927778 on this commit: systemd on Ubuntu 24.04 and 26.04, Compose on 24.04 with two restores; steps in the logs read | passed |
| scripts/test-single-vps.sh --check | passed |
| Failing restore, rename, stop and build commands with a stub for sudo | passed, the blocks stop; the round 1 blocks don't |
| Password marker in the arguments of sudo | passed, absent; present with the round 1 blocks |
| Environment file block when the file exists | passed, nothing is written |
| Compose block for a new project, executed twice | passed, two different names |
| Installer with another compose.yaml | passed, refused without writing |

## Limitations

- No Linux host and no Docker were available locally; the logs of the workflow were read instead.
- The failing restore of the Compose form is not part of the workflow test; the block was checked with a stub.
- The PostgreSQL 17 and 18 suites, lint, the macOS job and the release snapshot of this commit were still running when this record was written. They must pass before the merge.
- This is an assessment of the change, not an approval for production use.

## Verdict

PASS

No mandatory finding is open.
