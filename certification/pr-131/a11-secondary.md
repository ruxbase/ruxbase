# A11 secondary certification report: PR 131

- Candidate commit: af78ac0962bac339d9587504c1c0e3277be2f355
- Candidate tree: 9a3a4e830dee7f342abcf484fd1cc389aaa4a468
- Merge base: 5145e47c4d2d2ce3bd5ec313310f1beb2b41ff2b
- Agent: A11 (claude-opus-5-6), session a57285c2170ecb201, invoked 2026-12-27T20:46:26Z. A11 did not write, design or fix any part of the candidate and did not read the other assessment.

## Scope

The whole pull request, 61 changed files, with the focus on authorization and transaction correctness: realtime token expiry and
revoked sessions, saves of the login record, ids of stored data at sign-up, the index migration, the restore steps of the single
VPS guide and the read-only orphan check.

## Review

- Realtime. A stream ends when the token of its last subscribe request expires or when its session is found to be revoked. The mark is set
  before the auth state is removed, so queued messages are not written as for a guest. The writer checks it before each message.
  The comparison and the removal of a session share one lock with the binding of a new one. No hook or query runs under that lock.
  A session bound with a token that was checked before a concurrent change is caught by the delivery check, which reads the database,
  including the tenant membership. A secret change acts after the commit and not after a rollback. Clients can reconnect with their cursor
  and a valid token, and then get what they missed.
- Login record. Unchanged identity columns are not written. A save that changes them locks the row and requires the known token key.
  The known key follows savepoints, rollbacks and copies of the record. Logins without a concurrent change still work, also with hooks.
- Sign-up. A chosen id under which data is still stored is refused with the same error as an existing id.
- Migration. It is additive, can be repeated, and is ordered after the last migration of v0.43.4.
- Existing tests. The changed expectations are stricter, or follow from closed streams and from outages answered with 503. No authorization
  check or test was found to be weakened.
- Restore guide. No step before the clean-up deletes the old data. The names contain the time, and a stopped preparation can be undone.
- Orphan check. It runs in a read-only transaction with lock and statement timeouts and creates nothing.

## Tests

- required CI on this commit, results read: test on PostgreSQL 17 and 18, build, lint, preflight, compose, containment, sdk, secret scan and release snapshot: passed.
- workflow single-vps-guide, run 52169071489 on this commit: Compose on Ubuntu 24.04, systemd on 24.04 and 26.04; job results and check lines read: passed.
- go test -race ./apis, 56 selected tests: token expiry, revoked sessions, write deadline, cluster, tenant join errors, login identity, OTP steps, owner ids, error texts, log redaction (PostgreSQL 18): passed.
- go test -race ./core, 35 selected tests: armed and guarded writes, clones, external auths, transactions, log fallback (PostgreSQL 18): passed.
- go test -race ./tests/e2e, 42 selected tests: orphan check, realtime authorization across nodes, broadcast, presence and other realtime tests (PostgreSQL 18): passed.
- go test -race ./migrations, both realtime index migration tests (PostgreSQL 18): passed.
- own probe, login record for all four login kinds: saves after a rolled back savepoint, a released savepoint in a rolled back transaction, and saves of clones and of the original state; the response token is valid and the earlier one is not: passed.
- own probe, clones of one login record saved at the same time in own transactions: at least one save is stored, the others fail as changed: passed.
- own probe, an open transaction holds the changed account while a login hook saves: after a commit the save fails and no valid token is issued, after a rollback the login succeeds: passed.
- own probe, 15 rounds of six concurrent logins of one account whose hooks change it: at most one valid token, no server error, no deadlock: passed.
- own probe, verification by OTP and OAuth2 with an earlier linked provider: link, password and earlier session are removed, also when hooks save the record: passed.
- own probe, subscribe with a cursor while the password, the collection secret, the account or the tenant membership changes: nothing is replayed to the ended session: passed.
- own probe, two nodes: an idle stream on the other node closes after a password change, a secret change and the deletion of the account or collection, and stays open after a rolled back secret change: passed.
- own probe, concurrent writers during a password change, 8 rounds with 6 streams: every stream closes and no record saved after the change is received: passed.
- own probe, migration: down, up with an open writer and two concurrent runners, up again with existing indexes; applied once, reads continue, writes wait: passed.
- own probe, orphan check: row versions, transaction counter and catalog are unchanged, a write in its transaction is refused, and a role limited by row level security gets an error instead of a partial result: passed.
- go vet of the changed Go packages, gofmt, and the source hashes in docs/contracts/reference.json: passed.
- restore blocks of the guide in Docker Compose, run locally: not run, no container engine was used on the review machine; covered by the workflow on this commit.
- restore blocks of the guide with systemd, run locally: not run, it changes the machine and needs Linux; covered by the workflow on this commit.

## Findings

### S-131-1 (low, not mandatory, open): The upgrade notes do not say that writes to the storage tables wait while the two indexes are built

Migration 1763300000 creates the indexes inside the migration transaction. Reads continue and writes to _storage_objects and _storage_uploads wait until it commits. The pull request text says so, the changelog does not. One sentence for installations with many stored objects would help.

### S-131-2 (low, not mandatory, open): The Compose clean-up has no record of a successful restore

The systemd clean-up requires a file that only a successful restore writes. The Compose clean-up requires that the application runs, that the named project is not the current one and that a new backup succeeds. An operator who starts the application by hand after a failed restore, against the guide, and skips the checks would not be stopped. A marker as in the systemd form would close the difference.

### S-131-3 (low, not mandatory, open): The restore blocks do not check that the preparation ended

The guide says that a restore block must never run without the step before it, because the restore command does not refuse a database with data. The block itself does not check it. The preparation prints STOPPED or Prepared, and the workflow tests the return from every stopped step.

## Limitations

- Own tests and probes ran on macOS with PostgreSQL 18.7 without pgvector and with fsync off. PostgreSQL 17 is covered by CI only.
- The guide's commands were read in full and not run locally.
- A revocation that is made with direct SQL, or whose notification is lost, is observed at the next delivery check, not at once. docs/REALTIME.md says so. Bytes already written cannot be recalled.
- The upgrade from v0.43.4 was tested by reverting and applying the new migration, since the earlier migrations are unchanged from that tag. The old binary was not run.
- The probe with concurrent saves of clones ran without the race detector, because clones share the value object of the password field. That code is unchanged by this pull request.
- The agent certification check of the pull request cannot pass before both records are committed.

## Verdict

PASS

No mandatory finding is open. The three open findings are low and can go to the backlog. This covers only the commit and tree named
above, together with the required CI on both PostgreSQL versions. Merge, release and deployment remain owner decisions.
