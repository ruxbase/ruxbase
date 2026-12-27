# A11 primary certification report: PR 129

- Candidate commit: 1bc099b4868df609f8102d23d5f896c50707b48d
- Candidate tree: 97ca067556389fc8618a57f8e4a3d9b372b54134
- Merge base: 049b0f1b929332690dfa2ec43bf7e9d378194577
- Agent: A11 (claude-opus-5-6), session accb6212d350122b0, invoked for this candidate 2026-12-27T10:55:53Z. A11 did not write, design or fix any part of the candidate. The same session reviewed the earlier candidates cac15523 and 6f9b546f.

## Scope

This candidate differs from 6f9b546f only in core/record_relation_hook_results_test.go and core/testdata/relation_hook_results.txt
(checked with git diff). No product code changed. The review of 6f9b546f, whose assessment was positive, is therefore reused: its reading of
all 32 files, its probes and its test runs. Only the results under "Difference to 6f9b546f" were produced on this commit. Tests ran in
copies of the candidate and of the merge base outside the repository, on disposable PostgreSQL 17 and 18 databases.

## Difference to 6f9b546f

The test compared the order of hook events, and the cascade reads the referencing records without ORDER BY, on the merge base too.
The new version sorts the events of the action "delete other parent" and turns autovacuum off for the test tables.

- Cause confirmed: with free row slots in front of the records of every case, the old test fails in the same 12 of 504 cases on the previous
  candidate and on the merge base. All 12 belong to "delete other parent", after the event. The order is not a property of this change.
- Result file: the same 504 cases, 36 changed lines, all of that action. Each has the same outcome, the same stored records and the same
  events with the same number of repetitions; only their order differs.
- Other cases: with the same free row slots, the new test passes on the candidate (PostgreSQL 17 and 18) and on the merge base. No
  other case depended on the stored order.
- Still detects regressions: the new test fails in 144 cases with the cascade code of cac15523, in 40 cases if a child detached by a hook
  is always skipped, and in 192 cases if every cascade delete runs its hooks twice. The last one includes 40 cases of the sorted action.
- What is lost: for 48 of 504 cases a pure change of the event order is no longer reported.

## Findings

### Earlier findings: resolved

- A11-129-R3-1 (high), the reference check waited for a delete that had updated the record before. The locking reads now have a limit of
  100 ms. Failed deletes on the candidate, PostgreSQL 17 and 18: ordered cases 0 of 8 (before 8 of 8), under load 0 of 10 (before
  10 of 10). The write from a delete hook with the global app ends after 3.2 to 3.3 s instead of never.
- A11-129-R3-2 (high), a delete failed if a hook or trigger detached or removed the child in the same transaction. All three cases
  complete like on the merge base and the hook runs once. The table of 504 hook and trigger results in the new test was also run on the
  merge base and matches there.
- A11-129-R3-3 (low), a changed unique value of the parent also rejects new references. It is documented now.

### A11-129-R4-1 (low, not mandatory, open): the own-change test can be misled by an earlier age() call

writtenByTxSQL derives a 64 bit transaction id with age(xmin). PostgreSQL fixes the reference point of age() at its first use in a
transaction. If custom SQL calls age() on a transaction id before the first write of the transaction, other transactions start in
between, and a hook of the delete then changes the child, the computed id is too high and the delete ends with "transaction ID is in
the future" (reproduced on 17 and 18, the merge base completes the delete). Ruxbase has no such call and nothing is stored
wrongly. All of these conditions are needed, so this is rated low.

### A11-129-R4-2 (low, not mandatory, open): a concurrent change is not kept if a hook writes the same child afterwards

If another transaction moves the child to another parent and a hook of the delete then writes the child in its own transaction, the
child counts as changed by the delete itself: it is deleted or its old values are saved. The merge base does the same. Without the
write of the hook the concurrent change is kept, which the merge base doesn't do. No orphan remains in either case.

### A11-129-R4-3 (info, not mandatory, open): some rejections are broader than the documentation says

- In a transaction, a related record that was updated and then deleted leads to a rejection after about 100 ms and not after up to
  1 second, also if the delete is rolled back later. The error then names all checked relations, not only the affected one.
- By reading: an update in a transaction with a scoped role checks all its relations, also the unchanged ones, and can therefore be rejected
  while a related record is being deleted.
- A lock_timeout set by the operator applies twice per attempt to a write that adds a relation. A blocked write failed after 15.2 s
  instead of 11.3 s with a value of 300 ms.

## New parts

- Lock timeout: it is set after the write in both forms. After an accepted and a rejected write the pooled connection has its original value.
  Deferred triggers see the value of the transaction (0, or 7 s if the caller has set it), not 100 ms.
- Several collections: a write that holds the first related record and waits for the second gives up after about 110 ms, and a delete
  of the first one succeeds.
- Own changes: recognized after released savepoints, after a rolled back and repeated one, and after 80 savepoints. A change that was
  rolled back completely doesn't count.
- Very old rows: by reading, the id is computed only for rows that changed after they were read, so their xmin is recent. The wrap of
  transaction ids and prepared transactions were not tested; a change of a prepared transaction isn't visible.
- Changes of other transactions: a child that is moved while its hooks run, or while the delete waits for its lock, is kept with all its
  new values. A child that another transaction removes is skipped without an error.
- Role: the additional reads run with the session role and return only a flag or the stored record to the cascade. The role is restored
  afterwards. The update in a scoped transaction uses the same column list as the merge base.

## Tests

On this commit:

- TestRelationCascadeHookResults, twice on PostgreSQL 17 and twice on 18, and once on the merge base (17): passed.
- The same with free row slots in front of the records, candidate on 17 and 18, merge base on 17: passed.
- The same with three deliberately wrong versions of the cascade, PostgreSQL 17: it fails as it should.

Reused from 6f9b546f, with identical product code:

- Relation, lock and tenant update tests of core with the race detector, PostgreSQL 17: passed.
- Batch, sync and request tests of apis and the hook test of plugins/jsvm, PostgreSQL 17: passed.
- The same tests of core, apis and plugins/jsvm, PostgreSQL 18: passed.
- Hook result table of the candidate on the merge base, PostgreSQL 17: passed.
- A11 probes of the previous review, PostgreSQL 17 and 18: passed, except the documented rejection after a changed unique value.
- Load probe with 4 write patterns, 8 deletes each, PostgreSQL 17 and 18: no failed delete.
- New A11 probes for the lock timeout, savepoints, concurrent changes and two collections, PostgreSQL 17 and 18: passed, except the
  age() case of A11-129-R4-1. The merge base ran as control on PostgreSQL 17.
- Full suites, end to end tests, linters and benchmarks: not run, left to the required CI.

## Limitations

- The probes work at the core level. Requests are covered by the tests of the PR.
- The merge base ran on PostgreSQL 17 only.
- Transaction id wrap, prepared transactions and a deadlock_timeout below 100 ms were assessed by reading only.
- Other work ran on the same machine; times are indicative.

## Verdict

PASS

No mandatory finding is open. The required CI and the other reviews remain separate conditions for the merge.
