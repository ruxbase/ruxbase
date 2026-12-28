# A11 Secondary Certification Report — PR #134 (Round 7)

- **Role:** `secondary` (accounts, credentials, identity columns, session keys, authorization, rule checks, tenant isolation, security)
- **Repository:** `ruxbase/ruxbase`
- **Pull request:** `#134`
- **Candidate commit:** `8b842c1bedef5b034545f47c1963a30667f472a3`
- **Candidate tree:** `0c37e0e85327b786c98593d2928921d82e319801`
- **Merge base:** `3dfae21a14a6d8425a65ec49235f5c8a4495be32`
- **Prior candidate reviewed in Round 6:** `bc6ba51fd9e0d1a98823559f3eee198ae6757b77`
- **Agent:** `A11` (`Gemini Helium (High)`)
- **Session ID:** `a11-134-secondary-agy-a7e125d8`
- **Invoked at:** `2026-12-28T20:05:11Z`
- **Independence:** Read-only assessment; did not write, design, or fix any part of this candidate; did not read the primary review.

## Scope

Performed a Round 7 delta re-review of commit `8b842c1bedef5b034545f47c1963a30667f472a3` on top of `bc6ba51fd9e0d1a98823559f3eee198ae6757b77` (which itself built on `0c7e9c11`), and re-verified the full 45-file diff list `3dfae21a14a6d8425a65ec49235f5c8a4495be32..8b842c1bedef5b034545f47c1963a30667f472a3`:

- Full delta inspected: `git show 8b842c1bedef5b034545f47c1963a30667f472a3` (`core/record_write_shared.go`, `core/record_write_unknown_copy_test.go`).
- Re-verified all interacting callers of `copyStores`, `foundStored`, and `lockSharedRow`: `core/record_write.go:244`, `core/record_write_shared.go:243-362`, `core/record_change_shared.go:164-238`, `core/record_change.go:70-76,167-191`, `core/record_identity_base.go:63-113,219-261`, `core/record_guard.go:136-172`, `core/db.go:378-496`.
- Retained Round 6 line-by-line inspection coverage of `0c7e9c11..bc6ba51f` and interacting identity/credential/session-key/rule-check/tenant-isolation paths.

### Evaluation of `8b842c1b` and keeping `!ok -> return true` in `foundStored`

1. **`lockSharedRow` and `replaySharedOps` (`core/record_write_shared.go:245-287`):**
   - `lockSharedRow` now returns `(row, read, err)` where `read` is the exact map of column names included in the `SELECT` list (all `record.modifiers` keys plus all `data` keys where `record.tracks(name) && record.changeableField(name) != nil`).
   - `replaySharedOps` passes a closure returning `(nil, false)` whenever `!read[column]` and `(row.GetRaw(column), true)` otherwise.
   - Synthesized zero values from `newRecordFromNullStringMap` (`core/record_model.go:524-546`) are therefore no longer passed to `foundStored` with `ok = true`. `mark.outcome.found.Store(mark.column, true)` can never be triggered for an unselected column.

2. **Exhaustive audit of `!ok -> return true` in `foundStored` (`core/record_change_shared.go:215-218`):**
   - **In `replaySharedOps` (`core/record_write_shared.go:286-306`):**
     - `omitBaseValues` checks `others.has(change)` only for columns in `data` where `m.tracks(name)` and `changeableField(name) != nil` — every such column is in `read`. (For `loginIdentityFields`, `currentChanges()` omits them so `change == nil`, and `nothingToWrite` ignores `others.has(change)`.)
     - `pendingModifiers`, `appliedOps`, `w.replay`, `relativeModifiers`, and `takenOps` query `others.changes` only for columns in `record.modifiers` — every such column is in `read`.
     - `replacedAfter` is checked in `nothingToWrite` only for columns in `data` with `m.tracks(name)` and `changeableField(name) != nil` — every such column is in `read`.
     - `mergeStoredRecord` runs at `core/db.go:426`, after `replaySharedOps` at line 419, so it cannot introduce a new column that `lockSharedRow` missed.
     - Therefore, returning `true` on `!ok` without setting `mark.outcome.found` cannot drop or corrupt any change inside `replaySharedOps`.
   - **In `writeCredentialsChecked` and `resolvePlainGuarded` (`core/record_identity_base.go:231,255`):**
     - Both lock `SELECT email, password, tokenKey` (`lockCredentials`) and pass `stored.value`, which returns `ok = true` for `email`, `password`, and `tokenKey` and `ok = false` for everything else (including `verified` and non-identity columns).
     - `resolveCredentials` (`core/record_identity_base.go:96`) and `resolveGuarded` (`core/record_guard.go:147,164`) query `others` solely for `FieldNameEmail`, `FieldNamePassword`, and `FieldNameTokenKey` — never for `FieldNameVerified` or non-identity columns.
     - Even if an identity mark lacks `writer.sub` (`mark.writer.sub == ""` and `mark.outcome.unknown == true`), a scoped-role save on another column cannot poison `mark.outcome.found` (fixed by `8b842c1b`), and any subsequent credential retry (scoped or unscoped) executes `lockCredentials` with real locked values (`ok = true`) for `email`, `password`, and `tokenKey`, comparing accurately against `mark.known`.
   - **In `requestSave.locked` (`core/record_write.go:170,244`):**
     - Executes `SELECT *`, so every column is genuinely present in `row`.
   - **Conclusion:** Keeping `foundStored`'s `!ok -> return true` is safe for all current callers and causes no bug on either non-identity or identity marks (including identity marks lacking `writer.sub`). It remains documented under `S-134-13` strictly as a low-friction defensive hardening note in case a future caller inspects `others` for a column absent from its `stored` callback.

3. **Security, identity, and authorization invariants:**
   - Unchanged since Round 6 outside `core/record_write_shared.go` and `core/record_write_unknown_copy_test.go`: replaced email/password/`tokenKey` cannot be restored, `email`/`verified` stay paired, invalidated session keys cannot become valid again, `privateValue` protects `mark.known` against shared slice/password mutation, and tenant isolation / `arm.check` update rules remain intact.

## Findings

### S-134-12 (medium, mandatory, resolved) — `replaySharedOps` passed synthesized zero values from `lockSharedRow` into `foundStored`

- **Resolution in `8b842c1b`:** `lockSharedRow` (`core/record_write_shared.go:245-265`) now returns the exact `read` column map, and `replaySharedOps` (`core/record_write_shared.go:276-286`) passes a `stored` closure returning `(nil, false)` for every unselected column instead of `rowValues(row)`. Unselected columns can no longer compare synthesized zero values against `mark.known` or poison `mark.outcome.found`. Covered by `TestRecordScopedSaveDoesNotSettleUnselectedUnknownColumn` (`core/record_write_unknown_copy_test.go:84-119`), verified passing with `-race` on both PostgreSQL 17 and PostgreSQL 18.

### S-134-11 (info, non-mandatory, open) — `privateValue` performs shallow cloning of `[]any` / `[]*filesystem.File` and `copyFieldValue` only clones `*PasswordFieldValue`

- **Locations:** `core/record_change.go:33-50`, `core/record_model.go:692-698`.
- **Notes:** Carried over unchanged. Current field types in `core/field_*.go` do not store mutable maps inside `Record` data, and `-race` tests pass on PostgreSQL 17 and 18.

### S-134-13 (info, non-mandatory, open) — `foundStored` returns `true` on `!ok`

- **Location:** `core/record_change_shared.go:215-218`.
- **Notes:** Audited exhaustively across all callers (`replaySharedOps`, `writeCredentialsChecked`, `resolvePlainGuarded`, `requestSave.locked`). Safe for all current callers because none inspect `others` for a column where their `stored` closure returns `!ok`, and `!ok` does not write `mark.outcome.found`. Keeping as a non-mandatory defensive note: if a future caller ever reads a column from `others` that was not supplied by `stored`, returning `false` on `!ok` (or skipping `!ok` marks in `copyStores`) would avoid treating an unread column as stored.

## Tests

All database tests were executed independently against disposable PostgreSQL 17 (`127.0.0.1:55437`, container `rux-r03-pg17`) and PostgreSQL 18 (`127.0.0.1:55438`, container `rux-r03-pg18`) using a temporary non-superuser role `ruxbase_a11s` (`LOGIN CREATEDB NOSUPERUSER`, granted `ruxbase_app` and `ruxbase_anon, ruxbase_authenticated, ruxbase_api WITH INHERIT FALSE, SET TRUE`) and database `ruxbase_a11s` with `vector` and `pgcrypto` extensions and a throwaway `openssl rand -hex 16` password. All temporary `ruxbase_a11s` databases (including cloned `ruxbase_t_*` DBs) and roles were dropped and verified absent afterwards.

| Check / Command | Target | Outcome | Notes |
| --- | --- | --- | --- |
| `go vet -structtag=false ./core/... ./apis/...` | local | pass | Clean exit 0, no diagnostics |
| `go test -race -count=1 ./core -run '^(TestRecordScopedSaveDoesNotSettleUnselectedUnknownColumn\|TestRecordOlderCopyKeepsLostChange\|TestRecordLaterSaveScopedRole\|TestRecordSaveModelLostAnswers\|TestRecordIdentityValueSetAgain\|TestRecordCopyDoesNotStoreReplacedCredentials\|TestRecordVerifiedNeverFollowsAnotherAddress)'` | PG 17 | pass | `ok github.com/AbdullahZaher/ruxbase/core 157.117s` |
| `go test -race -count=1 ./core -run '^(TestRecordScopedSaveDoesNotSettleUnselectedUnknownColumn\|TestRecordOlderCopyKeepsLostChange\|TestRecordLaterSaveScopedRole\|TestRecordSaveModelLostAnswers\|TestRecordIdentityValueSetAgain\|TestRecordCopyDoesNotStoreReplacedCredentials\|TestRecordVerifiedNeverFollowsAnotherAddress)'` | PG 18 | pass | `ok github.com/AbdullahZaher/ruxbase/core 156.427s` |

## Limitations

- `TestRecordScopedSaveDoesNotSettleUnselectedUnknownColumn` covers a non-identity column (`title`); no dedicated dynamic test simulates `writerOfRow` returning an empty `opWriter` for an identity column followed by a scoped-role save (that path is verified safe by source inspection of `lockCredentials` / `stored.value` / `resolveCredentials` / `resolveGuarded`).
- Did not read the primary review for Round 7.
- Did not re-run the `apis` test subset (no files under `apis/` changed in `bc6ba51f..8b842c1b`; Round 6 `apis` checks passed on PG17/PG18) or the full `make test-accept`, `tests/e2e/...`, and `./scripts/sdk-test.sh` suites.
- Did not perform a new line-by-line audit of historical files outside the `bc6ba51f..8b842c1b` delta and the `copyStores`/`foundStored`/`lockSharedRow` callers.

## Verdict

PASS
