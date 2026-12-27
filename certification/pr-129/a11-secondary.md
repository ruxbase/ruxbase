# A11 secondary certification report: PR 129

- Candidate commit: 6f9b546f66d6f45b514d758ac67a7a67aa26491a
- Candidate tree: d7313720c9be33b9928690b8ad936ef9242b18e7
- Merge base: 049b0f1b929332690dfa2ec43bf7e9d378194577
- Agent: A11 (claude-opus-5-6), session a57285c2170ecb201, invoked for this candidate 2026-12-27T10:19:24Z. A11 did not write, design or fix any part of the candidate and did not read the other assessment of this candidate.

## Scope

All 32 changed files were read. The same agent reviewed commit cac15523 before; the difference to it was read in full and the whole was
assessed again. For unchanged code (the batch and sync error answers, the file field, the unique column list) the earlier reading is
reused. All tests below ran on this candidate, in copies of the candidate and the merge base outside the repository, on disposable
PostgreSQL 17 and 18 databases. The emphasis was what an application notices without concurrency.

## Review of the difference

- Cascade delete: the referencing record is locked and checked right before its delete statement, which is the one of the merge base
  again. A record that is gone, or that the transaction itself changed, is handled as on the merge base. Only a change of another
  transaction repeats the step.
- Own changes are recognized by the transaction id of the row version, including savepoints. The check runs only for rows that changed
  since they were read, so old row versions do not reach it.
- Locking reads run with a lock_timeout of 100 ms, because SKIP LOCKED can still wait for a row that was updated before it was deleted. In a
  transaction the previous value is restored, and in the single statement the value ends with the statement. A timeout is reported as the
  usual relation error in a transaction and repeated for at most about 3 seconds outside of one.
- Scoped role: updates write all columns again, so privileges and policies decide as on the merge base.

## Findings

### S-129-1 (high, mandatory, resolved): A parent could not be deleted when a hook of the referencing record removed or detached that record in the same transaction

Found on commit cac15523. Changes made by the transaction itself no longer count as concurrent changes. All reported cases, in Go and over HTTP with JS hooks, now give the result of the merge base on PostgreSQL 17 and 18.

### S-129-7 (medium, mandatory, resolved): A save in a scoped transaction could report success although nothing was stored

Found on commit cac15523. Updates in a transaction with a scoped role use the statement of the merge base again and fail with the same permission error, for allowed and excluded rows, on PostgreSQL 17 and 18.

### S-129-3 (low, not mandatory, resolved): Error hooks instead of success hooks when the global app removes the referencing record

Found on commit cac15523. The success hook runs again. A record that the global app detaches is kept, as documented.

### S-129-2 (low, not mandatory, open): Custom triggers can run twice for one update

Statement-level triggers, and BEFORE UPDATE row triggers that skip the row, run twice when the guarded update affects no row. Now documented in docs/COMPATIBILITY.md. Stored records were equal in all runs.

### S-129-4 (low, not mandatory, open): A BEFORE trigger that updates the related record makes every single write run twice

Each create outside a transaction is rolled back once and repeated: 20 rolled back statements for 20 creates, none on the merge base. The result is correct. Now documented.

### S-129-8 (low, not mandatory, open): A concurrent edit is overwritten by an unset when a hook of the same delete also writes the record

If another transaction edits a referencing record after the cascade read it, and a hook of the delete then writes that record too, the unset writes all values as they were read and the edit is lost. mergeStoredRecord sees only that the last version is its own. The merge base loses the edit in the same case, and also without the hook, where the candidate keeps it. Reproduced with a fixed order on PostgreSQL 17.

### S-129-5 (info, not mandatory, open): Different error text for a transaction that ignored an SQL error

Such a transaction failed with 'commit unexpectedly resulted in rollback' and now, when it added relations, fails with the aborted transaction error (25P02). Both are failures.

### S-129-6 (info, not mandatory, open): Deletes with many referencing records take longer

1500 unset children: about 1.3 s on the merge base and 2.7 to 3.0 s on the candidate; 1500 cascade deleted children: about 2.4 s and 3.9 to 4.3 s. Indicative only, other tests shared the machine.

### S-129-9 (info, not mandatory, open): Order of error hooks in a failed cascade

Each referencing record is now handled in a savepoint. If a nested write or a later step fails, the error hooks of that step run before those of the outer steps. The hooks and their number are the same. Seen in 2 of 135 programs with changing hooks.

## What held

- Hooks that save, detach, re-parent or delete the referencing record, through e.App and SQL, before and after e.Next(), with cascade and
  unset, single and multiple relations: 135 random programs gave the same records, files and event history as the merge base. In one of
  them a transaction saved a relation, deleted the related record with SQL and is now rejected at commit. That is the purpose of the change;
  the merge base stored the orphan.
- HTTP: record API, batch, upsert, /api/realtime/sync and deletes with JS hooks gave the same answers as the merge base.
- Rejected writes: no success hook, no stored realtime event and no file is left, and the record keeps its new state.
- Random load: 2062 deletes succeeded and none failed, 18388 writes were stored, 155 were rejected, and no orphan was left. The merge base left
  orphans in the same load.
- Pools: deletes of 1500 children and 40 writers on one parent finished without an error or a hang with 1, 2 and 20 connections.

## Security review

No authorization or tenant defect was found. Reads and writes in a scoped role keep the privileges and policies of the merge base. The
session role is used only for the locking reads and the check of own changes, and is switched back afterwards. Ids are bound, names come
from the stored schema and are quoted, and a rejected write names only the relation field.

## Tests

- go build ./...; go vet of core, apis and plugins/jsvm; gofmt; hashes in docs/contracts/reference.json: passed.
- go test -race ./core -run 'Test(Relation|RecordLock|RecordTenant|UniqueColumns)' (PostgreSQL 17, 37 tests): passed.
- the same core tests without the race detector (PostgreSQL 18, 37 tests): passed.
- go test ./apis -run 'Test(BatchAddReference|RequestReferences|RejectedReference)' and ./plugins/jsvm -run TestRelationHooks (PostgreSQL 17 and 18): passed.
- own randomized sequential comparison with the merge base, hooks that change the referencing record in the same transaction: 100 programs on PostgreSQL 17, 35 on PostgreSQL 18; no difference other than S-129-9 and one rejected transaction that had deleted a related record with SQL: passed.
- own randomized sequential comparison with the merge base, observing hooks: 60 programs on PostgreSQL 17, 20 on PostgreSQL 18; no difference other than S-129-2: passed.
- own test: a hook of the referencing record removes, detaches or changes it during the delete, through e.App and the global app (PostgreSQL 17 and 18): passed.
- own HTTP comparison with JS hooks: record API, batch, upsert, /api/realtime/sync, delete (PostgreSQL 17 and 18): passed.
- own test of saves of tenant scoped records in RunInScopedTransaction (PostgreSQL 17 and 18): passed.
- own test of rejected writes (plain, transaction, nested, scoped role): hooks, realtime history, files, record state (PostgreSQL 17 and 18): passed.
- own load with 1, 2 and 20 connections: delete of 1500 children with and without 8 writers, 40 writers on one parent (PostgreSQL 17 and 18): passed.
- own random load of creates, updates and cascade deletes for 20 s (PostgreSQL 17): passed.
- own test of repeated statements with a BEFORE trigger (PostgreSQL 17 and 18): did not show the desired behavior (S-129-4).
- own test of a concurrent edit followed by a write of a delete hook (PostgreSQL 17): did not show the desired behavior (S-129-8).
- full test suites: not run, left to the required CI on this commit.

## Limitations

- Full suites, e2e tests, SDK tests and benchmarks were not run; CI covers them.
- The merge base results of the HTTP, load and rejected write probes are from the review of commit cac15523; the merge base is the same.
- The random load ran on PostgreSQL 17 only and all times are indicative.
- The realtime check used the stored event history, not a connected subscriber.
- A hook that deletes a second parent of the record with the global app blocks on the merge base and on the candidate alike, so it was not compared further.

## Verdict

PASS

Both mandatory findings of the earlier commit are resolved. The open findings are low or informational, and none loses data that the merge
base keeps. This covers only the commit and tree named above. Merge, release and deployment remain owner decisions.
