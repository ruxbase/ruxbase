# A11 primary certification of pull request 134, round 7

- Candidate commit: `8b842c1bedef5b034545f47c1963a30667f472a3`
- Candidate tree: `0c37e0e85327b786c98593d2928921d82e319801`
- Base: `3dfae21a14a6d8425a65ec49235f5c8a4495be32`
- Prior certified candidate (round 6): `bc6ba51fd9e0d1a98823559f3eee198ae6757b77`
- Agent: `A11` (primary — data integrity, correctness, transactions, unknown-result handling, file lifecycle)
- Model: `Gemini Helium (High)`
- Session ID: `a11-134-primary-agy-abb6fa92`
- Invoked at: `2026-12-28T20:05:59Z`

## Scope

Independent read-only round 7 delta re-review of pull request 134 against merge base `3dfae21a14a6d8425a65ec49235f5c8a4495be32` across all 45 changed files, focusing on commit `8b842c1bedef5b034545f47c1963a30667f472a3` (`bc6ba51f..8b842c1b`, touching `core/record_write_shared.go` and `core/record_write_unknown_copy_test.go`), which fixes secondary finding S-134-12. Prior round 6 certification covered `3dfae21a..bc6ba51f`; unchanged findings and non-delta files carry forward from that audit.

Specific checks performed in this round:

- Inspected `git show 8b842c1bedef5b034545f47c1963a30667f472a3`:
  - `lockSharedRow` in `core/record_write_shared.go` now returns `(row, read, err)`, exposing the exact set of selected column names alongside the scanned partial `*Record`.
  - `replaySharedOps` now passes a `stored` closure to `record.copyStores(txApp, stored)` that returns `(nil, false)` whenever `!read[column]`, instead of passing `rowValues(row)` (which returned the Go zero value of unselected columns as if read from PostgreSQL).
- Audited every caller of `copyStores(` across `core/`:
  - `core/record_write.go:244` (`lockedData`): selects `*`, so `rowValues(row)` reads every column.
  - `core/record_identity_base.go:233` (`writeCredentialsChecked`): `lockCredentials` selects `email`, `password`, and `tokenKey`; `stored.value` returns `(..., true)` only for those three columns and `(nil, false)` for all others. `resolveCredentials` and `resolveTokenKey` inspect `others` only for `email`, `password`, and `tokenKey`.
  - `core/record_identity_base.go:256` (`resolvePlainGuarded`): same `stored.value` contract; `resolveGuarded` inspects `others` only for `email`, `password`, and `tokenKey`.
  - `core/record_write_shared.go:286` (`replaySharedOps`): selects every column in `record.modifiers` plus every tracked changeable column in `data` (when `record.sharedSet() != nil`). Unselected columns return `(nil, false)` so `foundStored` does not compare against a zero value and does not store into `mark.outcome.found`.
- Verified non-selected column behavior in `replaySharedOps`:
  - `omitBaseValues` skips columns absent from `data`; identity columns (`email`, `password`, `tokenKey`, `verified`) have `changes[name] == nil` and are resolved separately by `resolvePlainGuarded` (which calls `lockCredentials`).
  - `replay` and `takenOps` operate only on columns in `record.modifiers`, which are always included in `read`.
  - RLS hiding the row returns `row == nil` before `copyStores` runs; column-level privilege denial on a selected column fails `scanRecord` and returns an error fail-closed.
  - Because `columnChange.id` allocates a distinct `new(patchOpID)` per column, an unselected column's change ID added to the ephemeral `others.changes` map in `copyStores` cannot collide with a selected column's modifier or plain-change IDs.
- Confirmed `core/record_write_unknown_copy_test.go` adds `TestRecordScopedSaveDoesNotSettleUnselectedUnknownColumn`, which verifies a scoped-role save touching only `n` does not mistake an unselected `title` zero value for a stored unknown-outcome write, leaving `title` as `other` until the retrying save writes `mine`.

## Findings

### A11P-1 (high, mandatory, resolved): Value set in a rolled back save lost when a modifier was applied on top

Resolved in earlier rounds; unchanged by `8b842c1b`.

### A11P-2 (high, mandatory, resolved): Modifier could be applied twice by a copy saved during commit

Resolved in earlier rounds; unchanged by `8b842c1b`.

### A11P-3 (medium, mandatory, resolved): Uploaded file named by a committed row could be deleted by a later failed save

Resolved in earlier rounds; unchanged by `8b842c1b`.

### A11P-4 (low, not mandatory, open): With IgnoreUnchangedFields a value set back to the loaded one after a save is not stored

Unchanged from base and prior rounds. Backlog item.

### A11P-5 (low, not mandatory, resolved): Missing tests for A11P-1 to A11P-3

Resolved in earlier rounds; unchanged by `8b842c1b`.

### A11P-6 (high, mandatory, resolved): Value below a modifier lost if a copy stored it in a rolled back transaction

Resolved in earlier rounds; unchanged by `8b842c1b`.

### A11P-7 (medium, mandatory, resolved): Modifier after a save in a transaction could overwrite a foreign write if a copy had stored the value

Resolved in earlier rounds; unchanged by `8b842c1b`.

### A11P-8 (low, not mandatory, resolved): Replaced and removed file uploaded again and left unused

Resolved in earlier rounds; unchanged by `8b842c1b`.

### A11P-9 (low, not mandatory, open): Value set back before a copy is written over a later value of the record

Unchanged from base and documented in `docs/COMPATIBILITY.md`. Backlog item.

### A11P-10 (low, not mandatory, resolved): After a lost reply of a single statement, a further modifier on a plain value could overwrite a foreign change

Resolved in earlier rounds; unchanged by `8b842c1b`.

### A11P-11 (low, not mandatory, open): Upload stays as an unused file when saved in a transaction and savepoint that both roll back

No committed row references the file and no stored data is lost. Unchanged by `8b842c1b`. Backlog item.

### A11P-12 (medium, mandatory, resolved): Change lost if an older copy is saved after a save with an unknown result that wasn't stored

Fixed in `bc6ba51f` and preserved in `8b842c1b`; re-verified by `TestRecordOlderCopyKeepsLostChange` on PostgreSQL 17 and PostgreSQL 18 (`-race`).

### A11P-13 (medium, mandatory, resolved): Scoped-role partial row read could settle an unselected column's unknown-outcome write (S-134-12)

Previously, `replaySharedOps` passed `rowValues(row)` from the partial `SELECT` of `lockSharedRow` into `copyStores`. Unselected columns returned Go zero values with `ok == true`, so `foundStored` could compare `mark.known` against a fabricated zero value and permanently record `mark.outcome.found.Store(column, true)` when the writer's known value was non-zero. Commit `8b842c1bedef5b034545f47c1963a30667f472a3` fixes this by returning the `read` column map from `lockSharedRow` and returning `(nil, false)` for unselected columns. Verified independently on PostgreSQL 17 and PostgreSQL 18 (`-race`) via `TestRecordScopedSaveDoesNotSettleUnselectedUnknownColumn`.

## Tests

Executed independently from read-only worktree `/Users/abdullahzaher/ruxbase/.claude/worktrees/devcycle-a0-a6` on disposable PostgreSQL 17 (`127.0.0.1:55437`, container `rux-r03-pg17`) and PostgreSQL 18 (`127.0.0.1:55438`, container `rux-r03-pg18`) using temporary non-superuser role and database `ruxbase_a11p` (`LOGIN CREATEDB NOSUPERUSER NOBYPASSRLS NOCREATEROLE`, granted `ruxbase_app`, plus `ruxbase_anon`, `ruxbase_authenticated`, and `ruxbase_api` `WITH INHERIT FALSE, SET TRUE`, extensions `vector` and `pgcrypto`, throwaway random password). On PG17, one leftover temp test database (`ruxbase_t_owz8tmmev21u`) owned by `ruxbase_a11p` blocked the trap's `DROP ROLE`; both the database and role were explicitly dropped afterward and confirmed absent (`0`/`0`) on both PG17 and PG18.

- `pass`: `go vet -structtag=false ./core/...` (exit 0, no findings).
- `pass`: PostgreSQL 17 (`127.0.0.1:55437`): `go test -count=1 -v ./core -run '^(TestRecordScopedSaveDoesNotSettleUnselectedUnknownColumn|TestRecordOlderCopyKeepsLostChange)$'` (`ok github.com/AbdullahZaher/ruxbase/core 2.885s`).
- `pass`: PostgreSQL 18 (`127.0.0.1:55438`, `-race`): `go test -count=1 -race -v ./core -run '^(TestRecordScopedSaveDoesNotSettleUnselectedUnknownColumn|TestRecordOlderCopyKeepsLostChange|TestRecordFoundWriteIsStoredForCopies)$'` (`ok github.com/AbdullahZaher/ruxbase/core 7.553s`, zero data races).
- `not_run`: `TestRecordSaveModelLostAnswers` and broader `core` / `apis` / SDK suites — unchanged outside `replaySharedOps`; `TestRecordSaveModelLostAnswers` passed in round 6 on `bc6ba51f`, and full exact-candidate CI suites are left to GitHub Actions for `8b842c1bedef5b034545f47c1963a30667f472a3`.
- `not_run`: Standalone probes for unchanged low non-mandatory backlog items A11P-4, A11P-9, and A11P-11.

## Limitations

- Full `core`, `apis`, `e2e`, and SDK suites were not re-executed in this delta session and must pass on exact candidate `8b842c1bedef5b034545f47c1963a30667f472a3` in CI.
- In `copyStores`, when `mark.outcome.unknown.Load()` is true and `stored(mark.column)` returns `(nil, false)`, `foundStored` returns `true` without persisting to `mark.outcome.found`. This is safe for all current partial-row callers (`replaySharedOps`, `writeCredentialsChecked`, `resolvePlainGuarded`) because none consults `others` for unselected columns, though returning `true` does transiently place the unselected column's mark in the ephemeral `copyStores` struct returned by that call.
- Temporary role `ruxbase_a11p` required `CREATEDB` (while remaining `NOSUPERUSER NOBYPASSRLS NOCREATEROLE`) so `tests.NewTestDatabase()` can clone per-test template databases.
- As documented in `docs/COMPATIBILITY.md`, after a save with an unknown result that was not stored, a subsequent write by another actor to the same column causes the unknown change to count as stored.
- Secondary certification covering credentials, authorization, and tenant isolation is independent and required alongside this primary record because critical paths changed.
- This report certifies the exact candidate commit and tree listed above and is not a release, deployment, or production approval.

## Verdict

PASS

All mandatory primary findings, including A11P-12 and A11P-13 (S-134-12), are resolved in candidate `8b842c1bedef5b034545f47c1963a30667f472a3` (tree `0c37e0e85327b786c98593d2928921d82e319801`). The delta audit across all `copyStores` callers and independent PostgreSQL 17 and PostgreSQL 18 (`-race`) test runs passed cleanly with no new mandatory defects found.
