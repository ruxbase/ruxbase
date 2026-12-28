# A11 primary certification of pull request 132, round 3

- Candidate commit: `b6e73b2635a7155b4532c68b09683bc503d18f82`
- Candidate tree: `d3c24e8d31c91db309b18427b89e62e84c448f51`
- Base: `f819e3f04064e9a843ae5d1030c8138a0d73fd7c`

## Scope

Independent read-only review of the 20 changed files. Rounds 1 and 2 reviewed
c593dba0 and 5c1a3f52. This round reviewed the complete difference to 5c1a3f52 (the query that
reads the writing savepoint, two tests and the compatibility page) and repeated the own
reproductions on the new candidate. The replication source is unchanged since round 1, its
evidence is reused.

What holds:

- One increment of a record and its copies is stored once in all orders, with transactions,
  savepoints and rollbacks, and independent increments are kept. Unrelated records don't wait.
- The mandatory finding of round 1 is corrected. The update rule still refuses a save that
  applies a request modifier to a row that another writer changed.
- Operations are bound to the row, so a copy saved as a new record or as another row doesn't
  affect the request. DrySubmit leaves nothing behind.
- Existing tests are unchanged except one. It now decrypts the stored settings instead of
  searching the ciphertext for a word, which is a stricter check.
- The query that reads the writing savepoint can no longer collide with the names of a
  collection or its fields.

The open findings need unusual hook code. They are visible errors, match the base, or concern
a value that the hook itself replaced.

## Findings

### A11P-1 (high, mandatory, resolved): A copy's save was rejected by the update rule because of the request's own write, and a committed file was removed

The rule is now checked only by a save that applies a modifier of the request that isn't stored yet. The reproductions with the rules n < 6 and title = 'old' pass in all orders, with and without a file. A row that another writer changed before the first save is still refused. When a save skips the check, every request modifier that it still carries was stored by an earlier save.

### A11P-2 (medium, not mandatory, resolved): A deadlock inside a transaction was retried while its other row locks were kept

Shared saves run once in a transaction of the caller. The error now comes after about 1.6 s, as on the base (before: 22 s).

### A11P-3 (low, not mandatory, resolved): The save of a copy failed after custom SQL called age() early in the transaction

The savepoint id is computed from xmin and the current transaction id. The reproduction passes. By reading, the arithmetic also holds across a wraparound of the 32 bit ids.

### A11P-4 (low, not mandatory, resolved): A suppressed write of a copy was registered as stored

A write of 0 rows registers nothing. The reproduction passes.

### A11P-5 (low, not mandatory, open): A rolled back save of a copy removes the committed upload (existing behaviour)

If the request stored an uploaded file and a later save of a copy that still holds the upload is rolled back or fails, the cleanup deletes the stored file. The base does the same. For the backlog.

### A11P-6 (info, not mandatory, open): Row contention

Copies that save again in the same transaction after a rolled back savepoint can deadlock with other waiting writers of the row, on the base too. Without that pattern 80 concurrent rounds had no error.

### A11P-7 (low, not mandatory, open): A request can still be rejected after a copy that dropped one of its modifiers was saved first

Rule n < 6, request with n+ and tags+, and a hook that sets tags on a copy and saves the copy before the request. The copy stores n=6, the request still has to apply tags+, is checked against that row and answers 404. An upload of the request that the copy stored is then removed by the cleanup of A11P-5. The base answers 200. It needs two modifiers, a copy that replaces one of them, this order and a rule that the first write ends. The pending modifier is applied on top of a value that the hook chose and that no check has seen, so refusing it is the safe side. The error is visible and COMPATIBILITY.md now describes the case. The severity is low because of the narrow trigger; no correction is required before the merge.

### A11P-8 (low, not mandatory, resolved): An increment that a hook stored and then took back by hand isn't applied by the request

A hook saves a copy (n=6), sets n back to 5 and saves again. The request then keeps 5, the base stored 6. The increment was applied once and explicitly overwritten, and the code can't tell this from a value set by another writer. The behaviour is kept and COMPATIBILITY.md now describes it. A rolled back transaction, and DrySubmit, are handled.

### A11P-9 (low, not mandatory, open): A copy whose insert as a new record was rolled back can overwrite an independent increment

The copy is saved as a new record in a transaction that is rolled back, gets its old id again, the request saves, another writer increments, then the copy is saved: 6 instead of 7, because the instance counts as saved. The base gives the same result. Marking the instance as undone when its state is restored would avoid it.

### A11P-10 (low, not mandatory, open): A save that applies no modifier isn't checked against a later change of the row

If a copy stored the modifiers and another writer then changes the row so that the rule forbids it, the request's save still writes its other columns. In the sequential order the base does the same and also overwrites the other writer's value. Only for overlapping saves the base would have checked. Requests without modifiers have the same window on the base.

### A11P-11 (info, not mandatory, open): The restore of the detached state

After a rolled back insert the state is restored in the completion callback, which could run while another goroutine uses the instance. Existing callbacks change the instance at the same point. The missing coverage of round 2 is added: without detachArm the new test for a copy inserted again with the same id fails (7 instead of 6).

### A11P-12 (low, not mandatory, resolved): Names of fields could collide with the query that reads the writing savepoint

In 5c1a3f52 the save of a copy failed with an ambiguous column if the collection had a field named top. Only the innermost query reads the table now, with an alias and qualified columns. Own tests with collections and fields named like the parts of the new query, with savepoints and a scoped role, pass; the previous query fails them. Round 2 of this review had not found this.

## Tests

- Own test: record and copy saved in three orders with a counter limit in the update rule, with and without a file, PostgreSQL 17 and 18: pass
- Own test: copy saved after a request that ends the state required by the update rule, PostgreSQL 17 and 18: pass
- Own test: a request is refused if another writer ended the state before its save, PostgreSQL 17 and 18: pass
- Own test: two transactions with copies of two records in opposite order, one quick error and correct values, PostgreSQL 17 and 18: pass
- Own test: age() called before the first write of the transaction, PostgreSQL 17 and 18: pass
- Own test: writes of copies suppressed by a trigger, PostgreSQL 17 and 18: pass
- Own test: 150 random sequences of nested transactions, savepoints, rollbacks, copies and independent increments, PostgreSQL 17 and 18: pass
- Own test: 80 rounds of 9 concurrent saves of 3 records and their copies with 3 independent increments, exact total, PostgreSQL 17 and 18: pass
- Own test: select and file modifiers, and no wait for a locked other record, PostgreSQL 17 and 18: pass
- Own test: rolled back save of a copy after a stored upload, PostgreSQL 17 and 18, also on the base in round 1 (A11P-5): fail
- Own test: 40 rounds that also save again after a rolled back savepoint: deadlock errors, also on the base (A11P-6): fail
- Own test: a copy that dropped one of two request modifiers is saved before the request, PostgreSQL 17 and 18 (A11P-7): fail
- Own test: a copy is saved and its value is put back by hand, PostgreSQL 17 and 18 (A11P-8): fail
- Own test: late save of a copy after its rolled back insert, PostgreSQL 17 and 18, also on the base (A11P-9): fail
- Record tests of the clone, copy, dry submit, armed, hook, rollback and savepoint behaviour (29 in apis), PostgreSQL 17 and 18: pass
- Own test: collections and fields named like the parts of the savepoint query, with savepoints and a scoped role, PostgreSQL 17 and 18: pass
- Round 2, before the change of the query and not repeated: 20 record tests in core, PostgreSQL 17 and 18, and the tests of the record form on PostgreSQL 18: pass
- Changed copies of the code (no detachArm, previous query): the new tests fail; in round 2 the same for the rule check and suppressed writes: pass
- Round 1, unchanged code: replication decoder, snapshot comparison and wait for visible transactions, PostgreSQL 17 and 18: pass
- not run: Race detector. The test programs were built without it; left to CI.
- not run: TestReplicationLeaderFailover under load and a real synchronous standby. Unchanged since round 1; needs a change of the shared test servers.
- not run: TestCLI_DeployGuidanceIsEffective. Needs the Go tool on the test host; read only, and left to CI. The column is text, so the decryption reads the same value as the application.
- not run: Required CI for PostgreSQL 17 and 18. Still running when this record was written.

## Limitations

- The required CI for this commit had not finished. The tests for PostgreSQL 17 and 18 passed on the previous candidate 5c1a3f52.
- The race detector, a real synchronous standby and a failover under load were not run in this review.
- A11P-7 to A11P-10 describe behaviour that remains in this candidate.
- This record is no release, deployment or production approval.

## Verdict

PASS
