# A11 primary certification of PR 127, round 5

- Candidate commit: ce2b75eef3c68dfd5ad4e329312f7bf8da28de8f
- Candidate tree: b7ce20a02c7b30e8b0c055739c4e106a756f7d1d
- Merge base with main: 6dae9c14a4dad6e235b61d7a9ec7e92dc1d70d35
- Reviewer: A11, read-only, did not take part in the implementation

## Scope

The first save of an API record update, of the auth confirmations, of OTP and OAuth2 for an existing user and of RevokeUserSession writes only the changed columns. Modifiers and file lists are written on condition that the loaded value is still stored. Otherwise the row is locked, the change is applied again and the update rule, manage rule and tenant relations are checked again.

All 37 changed files were inspected. The previous candidate 11688b4dce620505e56f5a5c141e146e8245e5cf was reviewed in full in round 4. This round covers the difference to it: one auth handler, a small helper in core/record_guard.go, a new test file, two documentation points and the reference checksums. Evidence for the unchanged code is reused and marked below.

## Findings

- A11P-10 (medium, mandatory, resolved): regression in one auth flow for server hooks. The handler keeps one record instance again. The reproducer of round 4 passes, and the change has regression tests for it.
- A11P-11 (info, not mandatory, open): one expectation of an own probe is not met on either tree. This is existing behavior with the same result on the merge base.

No new defect was found. A failed save in the corrected step behaves as on the merge base, both for an error before and for an error after the write. The previous values are put back only for the error that is returned before anything is written. No other handler replaces an existing record of the event. The two new documentation points match the behavior.

## Tests

| Test | Tree | PostgreSQL | Result |
| --- | --- | --- | --- |
| New tests of the corrected step, race detector | candidate | 18 | passed |
| The same tests | merge base | 18 | hook and failed save tests passed; the test of the intended new behavior fails there, as expected |
| Existing tests of OTP, OAuth2, verification, password reset and email change, race detector | candidate | 18 | passed |
| Own probes of round 4 with the reproducer of A11P-10, race detector | candidate | 18 | passed, except the expectation of A11P-11 |
| Own probe of the two documentation points, with and without a concurrent change | candidate | 18 | passed |
| go vet and gofmt on core and apis; reference checksums of the changed files | candidate | - | passed |
| Reused from round 4: 22 core and 60 apis tests of the changed test files, race detector | 11688b4d | 18 | passed |

## Limitations

- PostgreSQL 17 was not used here. It is left to the CI of the pull request, which had not run on this commit at the time of the review.
- The reused tests ran on the previous candidate. The code that they cover is unchanged except for the corrected handler, whose tests ran again.
- Full suites, S3 storage, JS hooks, SDK, several nodes and performance were not exercised.
- Known and documented limits were not rated: last write wins on the same plain field, rules across fields, the dashboard form, a second save by a hook, and a file removal by a hook after a rollback.

## Verdict

PASS

The mandatory finding of the previous candidate is closed with regression tests.
