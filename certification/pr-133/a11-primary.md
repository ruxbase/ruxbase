# A11 primary certification of pull request 133, round 2

- Candidate commit: `dfddf4410229382ae3358799d18182624a945dd2`
- Candidate tree: `15b91b2f2f3a168b1e5d886dc2637137a7878e97`
- Base: `91795d820a58f89509fa91abef37dc28a3f2ff4f`

## Scope

Independent read-only review of the complete difference to the base (16 changed files). The
earlier commit 3732d68d was not accepted in round 1 because of A11P-1 and A11P-2. The two later
commits decide the email and the verified state together, update the state of the records before
the completion callbacks, count writes with an unknown commit result, put a stored token key back
in the instance, respect the values of a model's own export, and make one attempt for a save of
these columns inside a transaction of the caller. All own tests were repeated or extended.

What holds:

- An update of an auth record writes only the identity columns that the instance changed. A
  replaced token key isn't stored again, and each change of the email or password gets a new key.
- This holds for outdated instances, copies, armed saves, transactions, savepoints and rollbacks.
  Valid later changes of an instance are stored.
- Sign-in, refresh and the confirmation requests work as before.
- The row lock is taken only for a save that writes one of these columns. Other accounts don't
  wait. A save without such a change has no additional lock or transaction.
- The records guarded by a login keep their own rules.
- The compatibility page and the changelog describe the behaviour, and the checksum in
  reference.json matches the page.

## Findings

### A11P-1 (high, mandatory, resolved): The verified state could be stored for another address than the one it was set for

In the earlier commit 3732d68d the email and the verified state were left out of a write independently. They are now decided together on the locked row: a new address is written with the state of the instance, and another change of the state is written only if the row has the address of the instance. The own cases pass for plain, armed and IgnoreUnchangedFields saves, a second save and copies. One armed case that also failed on the base is corrected.

### A11P-2 (medium, mandatory, resolved): A completion callback could save a record before its own write was noted as stored

The state of the records is now updated before all OnComplete callbacks, and a write whose commit has an unknown result counts as written. The own test passes, and it fails on the base.

### A11P-3 (low, not mandatory, resolved): An instance could keep a generated token key that was never stored

If a generated key is left out of the write, the instance gets the key back that it knows to be stored. The own test passes.

### A11P-4 (low, not mandatory, resolved): A token key supplied by a model's own export was ignored

A value that a model's DBExport chooses is written as it is. The own test passes.

### A11P-5 (low, not mandatory, resolved): Missing tests

Tests for the pair of email and verified state, an own transaction followed by a later change, unknown commit results, earlier callbacks and the number of attempts were added. They fail when the matching part of the code is removed.

### A11P-6 (info, not mandatory, open): Outdated values stay visible in an instance after a plain save

A column that the save left out keeps its outdated value in the instance, also for the hooks and events that follow. The stored row is correct. An armed save loads the stored values. For the backlog.

### A11P-7 (low, not mandatory, open): Saves through the app of an auxiliary transaction that is rolled back

Such a save writes the main database at once, but the instance takes it as rolled back together with the auxiliary transaction. If another writer changes the account afterwards, a further save of the same instance can overwrite that change; a new token key is stored then. The base overwrites it in every case, also without a rollback. Record saves normally don't use the auxiliary transaction. For the backlog.

### A11P-8 (low, not mandatory, open): A copy that is saved after its original doesn't get the new token key

If a record with a password change and its copy are both saved, the copy's save keeps the stored key, so the original's session stays valid. Tokens issued from the copy instance are refused until it is loaded again. On the base the copy replaced the key of the original instead. The result is on the safe side and the record should be loaded again before a token is issued. For the documents or the backlog.

## Tests

- Own test: pair of email and verified state for plain, armed and IgnoreUnchangedFields saves, copies, second and overlapping saves, PostgreSQL 17 and 18, with -race: pass
- Own test: 130 random sequences per version with loads, copies, armed saves, changes of all identity columns, renewals of the token key, transactions, savepoints and rollbacks; every stored version is logged and checked, PostgreSQL 17 and 18, with -race: pass
- Own test: 25 rounds of 7 concurrent saves of copies, outdated, armed and independent instances, PostgreSQL 17 and 18, with -race: pass
- Own test: save by an earlier completion callback, PostgreSQL 17 and 18, with -race: pass
- Own test: refused and rolled back email change taken back, model with its own export, save after a rolled back savepoint, own transaction followed by a later change, PostgreSQL 17 and 18, with -race: pass
- Own test: number modifier shared with a copy together with a password change, and no wait for another account, PostgreSQL 17 and 18, with -race: pass
- Own test: save through an auxiliary transaction that is rolled back, PostgreSQL 17 and 18, also on the base (A11P-7): fail
- Own test: token issued from a copy that was saved after its original, PostgreSQL 17 and 18; passes on the base (A11P-8): fail
- New record tests of the change in core (TestRecordSave*, TestRecordCopy*, TestRecordCopies*), PostgreSQL 17 and 18, with -race: pass
- Existing core tests selected by name (guard, armed, token key, superuser, external auth, revocation, transaction, savepoint, retry), PostgreSQL 17 and 18, with -race: pass
- API tests selected by name (sign-in with password, OTP and OAuth2, refresh, confirmations, new identity requests), PostgreSQL 17 and 18: pass
- Six changed copies of the code (verified rule, shared set, unknown commit, key put back, committed base, order of the callbacks), PostgreSQL 17: the new tests fail for each: pass
- go vet ./core: pass
- Required CI on this commit, read from GitHub: complete suites for PostgreSQL 17 and 18, build, lint, sdk, ui, foundation, compose, quickstart, starter integration, release snapshot, secret scan, trace, Linux and Windows development builds: pass
- not run: CI development build on macOS. The job was cancelled after 15 minutes without a recorded step, so it says nothing about the candidate.
- not run: A lost connection during a commit. The unknown commit result is simulated by an error code in the author's test.
- not run: Load and performance measurement of the additional row lock. Not part of this review; a save without identity changes takes no lock (author's test).

## Limitations

- The macOS CI job did not run on this commit and has to be started again.
- The race detector was used for the selected core tests, not for the API tests.
- A11P-6 to A11P-8 describe behaviour that remains in this candidate.
- This record is no release, deployment or production approval.

## Verdict

PASS
