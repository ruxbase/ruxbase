# A11 secondary certification report: PR 133

- Candidate commit: dfddf4410229382ae3358799d18182624a945dd2
- Candidate tree: 15b91b2f2f3a168b1e5d886dc2637137a7878e97
- Merge base: 91795d820a58f89509fa91abef37dc28a3f2ff4f
- Agent: A11 (claude-opus-5-6), session af438173d9c9868f0, invoked 2026-12-28T09:17:14Z. A11 did not write, design or fix any part of the candidate and did not read the other assessment.

## Scope

Second round, security and data integrity of the saves of auth records. The record covers the whole pull request, 16 changed files.
The earlier commit 3732d68d was not accepted: this assessment found S-133-1 and S-133-2 there. Since then the token key refresh is
decided from the values that the instance knows, a credential save in a transaction of the caller makes one attempt, the verified state
is decided together with its address, the state of the instances is settled before the completion callbacks, the values that a model's own export
chooses are written as they are, and changes whose commit has an unknown result count as written.

## Review

- Stored values. An update leaves out the email, password, token key and verified state that the instance didn't change. A replaced key,
  password or email was not stored again in any sequence, and every change of the email or password came with a new key.
- Lock. Only a save that changes one of these columns locks the row, as the role of the session. The scoped role and the tenant settings are
  put back, also after a refused save. Saves without such a change take no additional lock.
- Verified state. A new address is stored with the state of the instance. Another change of the state is stored only for the address that the
  instance has.
- Token key of the instance. After a save, an instance that knew the stored key still has the stored key, and tokens that it issues after its
  own change are accepted.
- Transactions. The known values follow commits, savepoints and rollbacks. The new internal step runs before the completion callbacks and is
  handed to the outer transaction when a savepoint is released.
- Interfaces. No exported function was removed or changed. The behaviour change is described in CHANGELOG.md and docs/COMPATIBILITY.md.
- New tests. They cover the corrected cases. No existing assertion was weakened.

## Tests

- own probe, 300 random sequences of 60 steps on users and superusers accounts: copies, own changes, key refresh, verified state, armed and partial saves, transactions, savepoints and rollbacks, with a log of every stored version (PostgreSQL 17 and 18): passed.
- own probe, six goroutines with their own instances and copies of one account, six rounds, same log (PostgreSQL 17 and 18; also with the race detector): passed.
- own probe, auth, verification, password reset and email change tokens at their HTTP endpoints and file tokens by lookup, after a password, email or key change followed by five kinds of later saves, and after a rollback (PostgreSQL 17 and 18): passed.
- own probe, download of a protected file with a file token before and after a password, email or key change and later saves (PostgreSQL 17 and 18): passed.
- own probe, eleven save patterns of JavaScript hooks (PostgreSQL 17 and 18): passed.
- own probe, crossed account changes of two transactions and of two batch requests: one of them ends with an error after about 1.3 seconds, the other one is stored completely (PostgreSQL 17 and 18): passed.
- own probe, number of attempts of a credential save in and outside of a transaction, plain and armed (PostgreSQL 17 and 18): passed.
- own probe, commit applied by the server while its answer is lost, then later changes and saves of the instance and its copy (PostgreSQL 17 and 18): passed.
- own probe, account saves in a tenant transaction with a scoped role: role and visible tenant rows stay the same, also after a refused save; the tenant write guard still refuses rows of another tenant (PostgreSQL 17 and 18): passed.
- own probe, batch requests, refused duplicate email, outdated instances saved twice, one time passwords after a password change, row hidden from the scoped role (PostgreSQL 17 and 18): passed.
- go test ./core, the 27 tests of the three new files (PostgreSQL 17; with the race detector 13 of them on PostgreSQL 17 and 14 on PostgreSQL 18): passed.
- go test ./core, 109 selected tests of saves, copies, transactions, superusers, OTP and MFA (PostgreSQL 18): passed.
- go test ./apis, selected tests of logins, confirmations, token refresh and concurrent updates: 22 on PostgreSQL 17, 17 on PostgreSQL 18: passed.
- go vet of ./core and ./apis, gofmt, and the source hash of docs/COMPATIBILITY.md: passed.
- full suites on PostgreSQL 17 and 18: not run locally, they are left to the required CI jobs.

## Findings

### S-133-1 (medium, mandatory, resolved): An instance could hold a token key that was never stored

On the earlier commit an instance with an outdated email that was saved twice, or one whose refused email change was taken back, got a generated key that the save left out. The tokens that it issued were refused. The refresh is now decided from the values that the instance knows, and a generated key that isn't stored gives way to the known one. Both reproductions and the outdated password case pass.

### S-133-2 (medium, mandatory, resolved): A deadlock in a transaction of the caller was repeated with its locks held

On the earlier commit two transactions that changed the same two accounts in the opposite order needed about 20 seconds until one gave up, the merge base about 1.3 seconds. A credential save in a transaction of the caller now makes one attempt, and the same test takes 1.2 seconds. Outside of a transaction the save is still repeated.

### S-133-3 (low, not mandatory, open): A value set to what the instance already knew is not written

If someone else changed the email meanwhile, setting the loaded value again and saving returns no error and keeps the stored value. The instance shows its own value until it is loaded again. This follows from the rule of the change, and docs/COMPATIBILITY.md now tells callers to reload the record before setting a value back.

### S-133-4 (low, not mandatory, open): The row is locked shortly before the statement that changes the key

The first lock is weaker than the one that the update of the token key needs, so another transaction that references and then updates the same row can meet it in between. With an artificial delay both saves succeeded after a repeated attempt. In a transaction of the caller one of them would end with an error.

### S-133-5 (info, not mandatory, open): Several simultaneous confirmations with one password reset token all report success

Exactly one password is valid afterwards and the token is refused from then on. The merge base answers in the same way, the handler isn't part of this change. Backlog.

## Limitations

- Except for the runs named above, the tests ran without the race detector.
- OAuth2 and MFA logins were reviewed in the source and covered only by selected existing tests, not by own probes.
- Tables with forced row level security for their owner, and cascades with a forced lock order, were not set up.
- Auth collections can't be tenant scoped. The tenant probe combines accounts with rows of a tenant scoped base collection.
- The CI results of this commit were not reviewed for this record.

## Verdict

PASS

No mandatory finding is open for the exact candidate commit named above.
