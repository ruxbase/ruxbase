# A11 primary certification of PR 131

- Candidate commit: af78ac0962bac339d9587504c1c0e3277be2f355
- Candidate tree: 9a3a4e830dee7f342abcf484fd1cc389aaa4a468
- Merge base with main: 5145e47c4d2d2ce3bd5ec313310f1beb2b41ff2b
- Reviewer: A11, read-only, did not take part in the implementation

## Scope

All 61 changed files: lifetime and write deadline of realtime streams, the guard of the identity columns during a login, the owner id check with its index migration, error texts and log redaction, the restore steps of the single VPS guide with their test, the read-only check for relation values, and the documents. The production code, the SQL script, the guide, its test and the documents were read in full. The new tests were read for what they assert, and changed expectations of existing tests were compared with the documented behaviour changes.

## Findings

No mandatory finding.

### Open, not mandatory

- A11P-1 (low, not mandatory, open): a delivery check for a record of a tenant that fails for a stream without a bound tenant now reads the account a second time to decide whether the session itself ended. For many such streams and many tenant records this doubles the number of these small queries. The result is correct. By reading only, not measured.
- A11P-2 (info, not mandatory, open): COMPATIBILITY.md says that a login save that changes the verified state fails after the token key was replaced. The code checks this only when the state is set to verified, not when it is removed, which is the safe direction. The sentence can be made exact.
- A11P-3 (info, not mandatory, open): the systemd cleanup requires a marker of the last successful restore. The Compose cleanup requires a running application and a successful backup, but has no such marker. The guide says not to start the application after a failed restore.

### Checked without a finding

- Realtime: the expiry belongs to the record that the token produced and is stored before the auth state is readable. An expired or revoked state is checked before each write, also after the send hooks. The comparison and removal of a session is atomic with the binding of another one, and no hook or query runs under that lock. A different token key is confirmed with the stored record before a stream is closed. A change of the collection secret acts after the commit, and a rollback changes nothing. An unavailable database closes the stream so that the events are replayed.
- Tenants: only the loss of the bound tenant closes a stream; streams of other tenants and without a tenant stay open.
- Write deadline: it applies only while a message is written, and is cleared for idle HTTP/2 streams.
- Login guard: unchanged identity columns are left out for plain and conditional saves, for copies, and in transactions with commit and rollback. A save that writes them holds the row and compares the token key.
- Owner id check: it runs for sign-up, batch and OAuth2 creation, which share one handler, all four tables have an index that starts with the owner, and an outage answers 503. The migration can be applied and rolled back.
- Errors: only messages written for the caller and the message of a plain RAISE EXCEPTION reach callers other than superusers. The remaining endpoints that return the original text are limited to superusers or to fixed validation messages.
- Restore guide: names with a time, no deletion before the cleanup, return from each interrupted state, and refusals before anything is changed.
- The relation check runs in one read-only transaction, creates nothing and stops if a policy would hide rows.
- CHANGELOG, REALTIME, OPERATIONS and COMPATIBILITY describe the behaviour of the code, including the limits that remain, except for A11P-2.

## Tests

| Test | Result |
| --- | --- |
| Tests of the apis package for realtime, logins, OTP, OAuth2, auth refresh, sign-up, RPC, table gateway, AI and logs, with the race detector on PostgreSQL 18 | passed, no data race |
| Related tests of the core package, the migration package, and the end to end tests for relation values, realtime and the installer, PostgreSQL 18 | passed |
| Own test: subscribe with an expired token answers 401, and a request without a token can't replace the auth state | passed |
| Own test: 40 logins with hook saves in parallel with a password change | passed, the new values stay and the login token is invalid |
| Own test: 24 address forms with a credential, 5 without | passed, hidden or unchanged as expected |
| Own test: relation check as the table owner without superuser rights, and with forced row level security | passed, the counts are right, and the check stops with an error in the second case |
| Nine single changes that disable one correction each | each detected by the tests of the candidate |
| Workflow run 52169071489 on this commit: systemd on Ubuntu 24.04 and 26.04, Compose on 24.04; steps in the logs read | passed |
| Required CI on this commit: test (17), test (18), lint, build and the other jobs | passed |

## Limitations

- PostgreSQL 17 and the complete suites were covered by the CI of the pull request, not locally.
- The first version of one own test created its expired token incorrectly and failed. It was corrected and passed; the tests of the candidate all passed in that same run.
- No load test was made. A11P-1 and the time to build the new indexes on large tables were not measured.
- The agent-certification check fails until the records are committed.
- This is an assessment of the change, not an approval for production use.

## Verdict

PASS

No mandatory finding is open.
