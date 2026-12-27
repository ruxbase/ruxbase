# A11 secondary certification report: PR 127

- Candidate commit: ce2b75eef3c68dfd5ad4e329312f7bf8da28de8f
- Candidate tree: b7ce20a02c7b30e8b0c055739c4e106a756f7d1d
- Merge base: 6dae9c14a4dad6e235b61d7a9ec7e92dc1d70d35
- Agent: A11 (claude-opus-5-6), session a57285c2170ecb201, invoked for this candidate 2026-12-27T15:09:04Z. A11 did not write, design or fix any part of the candidate and did not read the other assessment of this candidate.

## Scope

All 37 changed files were read. The same agent reviewed and passed commit 11688b4d before. This candidate differs from it in the OTP
login, one helper in core/record_guard.go, one new test file, two points in docs/COMPATIBILITY.md and two file hashes. That difference was
read and tested here. The rest is identical, so its results are reused and marked as such below. Tests ran in a copy of the candidate and
then of the merge base outside the repository, on disposable PostgreSQL 18 databases.

## Difference to commit 11688b4d

- The OTP login changes and saves the record of the event again, as the merge base does, instead of a copy. A hook that keeps the record before
  e.Next() and saves it later therefore has the values of the login. The event kept the same record in all own cases.
- If the save finds another email, nothing was written, and the verified state, the password, the token key and the automatic dates are put back. A later
  save of the same record still renews the update date.
- Every other error leaves the values as they are, as on the merge base, because such an error can also come after the write.
- 194 own cases ran on both versions. Without another change during the login, all results are equal, also for rejected and rolled back saves.
  All 63 different results have another change of the user before or during the save. They are explained by three things: the change is
  kept, the answer shows the values that were put back, or a hook saves the whole record later, which the documentation describes.
- Both new points in the documentation are correct.

## Review of the rest (from commit 11688b4d)

- The first save writes the changed columns in one statement. Modified and file columns are part of its condition, so a value computed from
  an outdated read is never stored. Otherwise the row is locked and the change is applied to the stored values.
- On that second path the update rule, the manage rule (if the request relied on it) and the tenant relation check run in the same
  transaction against the locked row, with the values that are about to be written. Hidden fields are removed from the modifiers before.
- The relation check of PR 129 covers this path. On the first path every written relation without a condition counts as new, on
  the second one the ids are compared with the locked row.
- A transaction with a scoped role keeps the statement of the merge base with all columns, so privileges and policies decide as before.
- Verification, OTP and OAuth2 require the email to be unchanged, and a password reset marks only the email it knows as verified.
- After a rollback the record and its copies restore themselves on their next access; the tests with goroutines are clean with the race detector.

## Findings

### S-127-1 (low, not mandatory, resolved): The documentation did not say that a modifier added by a hook alone uses the loaded value

Found on commit 11688b4d. docs/COMPATIBILITY.md now says that such a modifier is computed from the value that the request read and stored as a plain value. That is what the own test of that commit showed, and the same as on the merge base.

### S-127-2 (info, not mandatory, resolved): A value that is added and removed in the same request has a fixed result

Found on commit 11688b4d. docs/COMPATIBILITY.md now describes it: + is applied before -, while PocketBase uses a random order. The code sorts the keys this way.

## What held (from commit 11688b4d unless stated)

- Rule check: the owner changed, the member was removed (and the request adds it again), the record was closed, or a changed field exceeded
  the limit while the request was running. All 20 such updates were rejected, in every mode, and stored nothing. The 8 updates that were still
  allowed stored the right result.
- A hidden field that the request tried to modify kept its value and did not appear in the answer.
- Users: all 18 overlaps ended in the expected state of the account, also on this candidate.
- An email that was hidden during the request is not in the answer.
- Load: 1294 updates were accepted in four modes. Every counter equals the sum of the accepted changes, no limit was exceeded, no relation points
  to a deleted record and every named file exists. No request ended with a server error.
- Without concurrency 6400 random requests gave the same answers, rows, files and hook values as on the merge base, except S-127-2.
- The findings of PR 129 did not get worse: the same tests give the results recorded there.

## Security review

No authorization, tenant or session defect was found. Column names come from the stored schema, values are bound, and a rejected write
answers with the same errors as a request that arrives later. The queue of modifier updates is limited to 2 seconds per request, holds no
connection while waiting, and is not needed for correct values.

## Tests

- go vet ./core ./apis; gofmt; the changed hashes in docs/contracts/reference.json: passed.
- go test -race ./apis, the 4 new OTP tests and 8 other tests of OTP, OAuth2 and the auth confirmations (PostgreSQL 18): passed.
- go test -race ./core, 13 tests of armed records, copies and rollbacks (PostgreSQL 18): passed.
- own OTP test, 194 cases on the candidate and the merge base: with and without MFA, another change of the user before, during or after the save, hooks that change or save the record before and after e.Next(), saves that are rejected before or after the write or rolled back (PostgreSQL 18): passed.
- own test: a profile update, password change, OTP login, password reset or verification overlaps another change of the same user, 18 cases, repeated on this candidate (PostgreSQL 18): passed.
- on commit 11688b4d, code outside the OTP login unchanged: go vet ./core ./apis ./internal/dbproxy; gofmt; the 57 file hashes in docs/contracts/reference.json: passed.
- on commit 11688b4d, code outside the OTP login unchanged: go test -race ./core, the 22 tests of the changed test files (PostgreSQL 18): passed.
- on commit 11688b4d, code outside the OTP login unchanged: go test -race ./apis, the 60 tests of the changed test files (PostgreSQL 18): passed.
- on commit 11688b4d, code outside the OTP login unchanged: go test ./apis, 229 existing tests of record updates and upserts, auth flows, batch, tenants, RLS and realtime; five opt-in tests skip themselves (PostgreSQL 18): passed.
- on commit 11688b4d, code outside the OTP login unchanged: own randomized sequential comparison with the merge base over HTTP: 80 programs, 4000 requests, no difference except S-127-2 (PostgreSQL 18): passed.
- on commit 11688b4d, code outside the OTP login unchanged: own randomized sequential comparison with the merge base: relations with deletes and upserts in one batch, and user records with several access levels, 60 programs, 2400 requests, no difference (PostgreSQL 18): passed.
- on commit 11688b4d, code outside the OTP login unchanged: own test: the update rule is no longer met when the write is applied again, 7 cases in REST, batch, tenant and strict RLS mode (PostgreSQL 18): passed.
- on commit 11688b4d, code outside the OTP login unchanged: own test: the email visibility changes during an update (PostgreSQL 18): passed.
- on commit 11688b4d, code outside the OTP login unchanged: own load: 12 clients with modifiers, uploads, relations and deletes of related records, in REST, batch, tenant and strict RLS mode (PostgreSQL 18): passed.
- on commit 11688b4d, code outside the OTP login unchanged: own tests from the review of PR 129: hooks that change the record in the same transaction, rejected writes, scoped role, deletes with 1500 children, random load, repeated statements (PostgreSQL 18): passed.
- on commit 11688b4d, code outside the OTP login unchanged: own test: a request hook adds a modifier on a field that the request does not modify; the result is the one that the documentation now describes (PostgreSQL 18): passed.
- PostgreSQL 17 suites: not run, PostgreSQL 17 comes from the required GitHub CI on this pull request; it had not run on this commit when this record was written.
- full test suites: not run, left to the required CI on this commit.

## Limitations

- Only the OTP login, its helper, tests and documentation changed since commit 11688b4d. Results for the rest are reused from that commit and marked.
- Own tests ran on PostgreSQL 18 only. PostgreSQL 17 is covered by the required CI of this pull request, which had not run on this commit when this record was written.
- Full suites, e2e tests, SDK tests and benchmarks were not run.
- Several instances were simulated by SQL writes and by saves outside the request, not by separate processes.
- OAuth2 was checked by reading and with the tests of the pull request, not with own cases.
- The OTP cases use one process and fixed orders, with saves from hooks as the other writer.
- The realtime messages after a repeated write were checked by reading and by the existing tests, not with an own subscriber.
- The randomized comparisons are sequential. They show that nothing changes without concurrency and say nothing about races.
- Limits that docs/COMPATIBILITY.md lists under Concurrent writes were taken as accepted and are not reported again.

## Verdict

PASS

No finding is open. This covers only the commit and tree named above, together with the required CI on both PostgreSQL versions.
Merge, release and deployment remain owner decisions.
