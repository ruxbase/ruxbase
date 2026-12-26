# A11 primary certification - PR 128

- Candidate commit: 74fb6436814bb13fb5e70764482516f7532b0c6f
- Candidate tree: 41bc7a227eeac33259715cbeffc0b8c57c4fc581
- Merge base: 2f730200b768abc5a736e61a29f7aba81ac6051f
- Agent: A11, claude-opus-5-6, session D8CF9CE8-7669-4912-A26C-651D4F9A6527, record time 2026-12-26T20:37:05Z
- Independence: I did not write, design or fix any part of the candidate. I read the repository with read-only git commands and ran code from an archive of the commit in a separate directory.

## Scope

All 21 changed files were read in full diff, with the surrounding code of the release loop, delivery authorization, cluster listener, restore, backup exclusion and command execution. No changed path matches the critical patterns of the gate, so scope.critical is false. The restore and realtime parts were still reviewed as data-integrity and access-control code.

## Review

Realtime release (apis/realtime_frontier.go)
- The loop keeps its position on an error and retries with a delay of at most 1 second that wake-ups cannot shorten. The delay ends on termination.
- ensure() starts at most one loop under startMu. startWhenReady() ends after a successful start or on termination, and stop() waits for both. Goroutine counts confirmed one loop and no leftovers.
- Access checks stay fail-closed. The session, token key and tenant membership are read again from the database for every delivery, both when a message is prepared and before it is queued. A failed read closes the stream instead of allowing or skipping the event. Rows delivered after an outage take this same path, so a session revoked during the outage does not receive them.
- Pruned history still ends in the resynchronization message and a closed stream.

Replication source (apis/realtime_cluster.go, core/cluster/cluster.go)
- Clients are disconnected on each re-established LISTEN connection, after the LISTEN is active, and when a broadcast fails after its retries. The first connection after a start does not trigger it. Discard does not block and is idempotent.

Restore (cmd/restore.go, core/backup_pg.go, core/restore_lock*.go, ruxbase.go, tools/archive/extract.go)
- The operating system releases the lock when the process dies, and the file is never deleted, so there is no unlink race. Go opens it close-on-exec, so pg_restore does not inherit it.
- Only real directories named .ruxbase_restore_* are removed, only with the lock held. They contain data extracted from the backup archive, never the only copy of a file. Directories named .ruxbase_replaced_*, which can hold the only copy of previous files, are kept.
- The temporary directory is private (0700) and is removed before the lock is released. The lock file is excluded from backups.
- pg_restore gets an interrupt first, so it cancels its server statement, and is killed after 10 seconds. The file swap is not interrupted halfway.
- Other commands keep their previous signal behavior.

## Tests

- Build, vet and format checks are clean. Windows, Linux and FreeBSD builds succeed. The four refreshed hashes in docs/contracts/reference.json match the files.
- The new tests pass on PostgreSQL 17 (with the race detector) and 18.
- The root, apis, core, cmd, tools/archive and tools/subscriptions packages pass on PostgreSQL 17 and 18.
- Race runs of core/cluster, tools/archive and 46 realtime tests pass. A first realtime race run was cut off by my own 160 second limit; the complete run took 268 seconds and reported no race.
- Outage drill, server binary, database stopped for more than 32 seconds. Hooks source: the stream stayed open and the four records written afterwards arrived once, in order; writes took under 30 ms after recovery. Replication source: the stream was closed after the reconnect. Writes during the outage got status 503.
- Restore drill with pg_restore blocked by a table lock. SIGINT and SIGTERM: exit status 1 with the message in about 0.01 seconds, no pg_restore process or server session left, no temporary directory, database and files unchanged. A concurrent restore was refused. After SIGKILL the orphaned pg_restore committed the database, as the documentation warns; running the restore again completed, replaced the files and removed the leftover.
- Two of my own probes did not show the desired behavior. They are findings A11-128-1 and A11-128-2.

## Findings

- A11-128-1 (low, not mandatory, open): A restore of a stored backup ignores SIGINT and SIGTERM while the backup is downloaded. cmd/restore.go resolveBackupArchive does not use the context, and Execute now waits for the command. With a stalled download three SIGINT and one SIGTERM had no effect for 12 s; the base commit exits at once. The restore stops when the download ends and never touches the database. A stalled storage needs SIGKILL.
- A11-128-2 (low, not mandatory, open): Replication source: events dropped by a full data queue do not disconnect the clients. core/cluster/cluster.go listen only logs a dropped data message. In my test 177 messages including a realtime event were dropped and the client stayed connected. The code is unchanged by this PR, but the changelog sentence that clients are disconnected when events may have been missed is broader than the behavior. docs/REALTIME.md lists only the two handled cases.
- A11-128-3 (info, not mandatory, open): Start-time cleanup is skipped for data directories with glob characters. core/restore_lock.go removeStaleRestoreDirs uses filepath.Glob on the full path, so a path such as a[b matches nothing. The next restore still removes the leftovers.

No critical, high or medium finding. None of the open findings can change the database, expose data or remove files.

## Limitations

- The Windows lock was compiled and vetted, not run.
- File locks on network filesystems and restores from two hosts sharing a data directory were not tested; stopping all instances first stays required.
- The outage and restore drills used PostgreSQL 17 only; the automated tests ran on 17 and 18.
- No e2e, SDK, load, or very large backup tests were run.
- A full disk during a restore was not tested, as docs/OPERATIONS.md also states.

## Verdict

PASS

The candidate does what it states, access checks stay closed on errors, and the three open findings are minor follow-ups. This covers only the commit and tree named above. Merge, release and deployment remain owner decisions.
