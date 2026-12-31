# A11 Primary Certification Report -- PR #149

- **Repository:** `ruxbase/ruxbase`
- **Pull Request:** #149 (`fix/test-drop-db-42501-v3`, clean replacement of PR #147)
- **Role:** `primary`
- **Candidate Commit:** `8f1fe41cf6e98fe61b8d2110fb0ff174a2a25c99`
- **Candidate Tree:** `3ff2312dea4c5174b818c8faa231f38ca029f28d`
- **Merge-Base:** `0207ae8d276dba7e47f16a27b1ee099cff25b387`
- **Scope:** `critical: false` (verified via `scripts/agent_certification_gate.py:is_critical_path`)
- **Agent:** A11 (`Antigravity (Google DeepMind)`)
- **Session ID:** `6cde7ba1-44e8-47ff-adfe-ca2731b6b977`
- **Implementer Session ID:** `c82208b0-e50b-413c-83a0-21f35cea46ff`
- **Invoked At (UTC):** `2026-12-30T21:15:40Z`
- **Mode:** Read-only certification review (no git edits, commits, pushes, or worktree modifications)

## Scope and Candidate Verification

Verified directly in `/Users/abdullahzaher/ruxbase/.claude/worktrees/fix-drop-db-42501-v3`:

- `git rev-parse HEAD` returned `8f1fe41cf6e98fe61b8d2110fb0ff174a2a25c99`.
- `git rev-parse HEAD^{tree}` returned `3ff2312dea4c5174b818c8faa231f38ca029f28d`.
- `git merge-base HEAD 0207ae8d276dba7e47f16a27b1ee099cff25b387` returned `0207ae8d276dba7e47f16a27b1ee099cff25b387`.
- `git status --short --branch` showed a clean worktree on `fix/test-drop-db-42501-v3...origin/fix/test-drop-db-42501-v3`.
- `git diff --stat 0207ae8d276dba7e47f16a27b1ee099cff25b387..8f1fe41cf6e98fe61b8d2110fb0ff174a2a25c99` touched strictly three files (75 insertions, 3 deletions):
  1. `internal/pgrolecheck/connector.go` (+10, -1)
  2. `tests/db.go` (+39, -2)
  3. `tests/db_test.go` (+26, -0)
- `git diff --check` produced zero whitespace issues, and `gofmt -l` produced zero formatting diffs on the three changed files.
- `agent_certification_gate.is_critical_path` returned `False` for all three changed files, confirming `scope.critical: false`.

## Detailed Review

### 1. `tests/db.go`

- `DropTestDatabase` retains the strict prefix check allowing only `TestDatabasePrefix` (`ruxbase_t_`) and `FixturesDatabasePrefix` (`ruxbase_fx_`) and continues to call `dropReplicationSlots(db, name)` before dropping.
- `dropDatabaseWithRetry` issues `DROP DATABASE IF EXISTS <quoted> WITH (FORCE)` directly on every attempt, eliminating any blocking plain `DROP DATABASE` loop.
- The database identifier is escaped with `quoteIdent(name)` (`"` wrapping with internal `"` doubled). No unquoted identifier or value concatenation is introduced.
- The retry loop is bounded at `maxAttempts = 20` with linear backoff `time.Duration(attempt*50) * time.Millisecond` (19 waits from 50ms to 950ms, 9.5s total maximum sleep before attempt 20). On `attempt == maxAttempts` or any non-transient error, it returns `lastErr` verbatim without sleeping further.
- `isTransientDropError` extracts `*pgconn.PgError` via `errors.As` and returns `true` only for:
  - SQLSTATE `55006` (`object_in_use`), or
  - SQLSTATE `42501` (`insufficient_privilege`) whose message contains `"permission denied to terminate process"`.
- Ownership `42501` errors (e.g., `"must be owner of database ..."`), other PostgreSQL errors, `nil`, non-`PgError` errors, and persistent termination `42501` errors after attempt 20 all return the original error unmodified (fail-closed).
- No privilege widening, role changes, or SQL portability regressions are introduced.

### 2. `internal/pgrolecheck/connector.go`

- Independently inspected `/Users/abdullahzaher/go/pkg/mod/github.com/jackc/pgx/v5@v5.11.0/stdlib/sql.go` lines 288-290:
  ```go
  if err = c.AfterConnect(ctx, conn); err != nil {
      return nil, err
  }
  ```
  This confirms `pgx/v5` v5.11.0 `stdlib.connector.Connect` does not close `conn` when `OptionAfterConnect` returns an error.
- The new wrapper in `OpenGuardedPool` invokes `check(ctx, conn)`. On error, it closes `conn` using a detached `context.WithTimeout(context.Background(), 5*time.Second)` (so an already-canceled caller context does not prevent closing the physical backend), defers `cancel()`, ignores any close error, and returns the original authority-rejection `err`.
- On success (`check` returns `nil`), `OptionAfterConnect` returns `nil` with zero change to admitted connections.
- The `check` query, role/database/schema checks, and `OptionResetSession` (`driver.ErrBadConn` discard behavior) are completely unchanged, preserving authority screening and preventing rejected connections from lingering as backends owned by another role during test teardown.

### 3. `tests/db_test.go`

- Adds parallel unit test `TestIsTransientDropError` covering six cases: `nil`, plain error, SQLSTATE `55006` (`object_in_use`), SQLSTATE `42501` with `"permission denied to terminate process"`, SQLSTATE `42501` with `"must be owner of database ruxbase_t_x"`, and SQLSTATE `42P01`.
- Existing unit tests `TestDatabaseURLHelpers` and `TestDropTestDatabaseRefusesNonTestDatabases` remain intact and pass.

## Findings

- **A11-PR149-001** (`info`, non-mandatory, status: `open`): `dropDatabaseWithRetry` accepts `maxAttempts` and `backoff` parameters that enable deterministic unit testing, yet `tests/db_test.go` only tests `isTransientDropError` directly and does not add unit tests for retry count bounds, backoff invocation, or wrapped `*pgconn.PgError` inputs. Because `dropDatabaseWithRetry` is unexported with a single caller passing `20` and `attempt * 50ms`, this is informational only.
- **A11-PR149-002** (`info`, non-mandatory, status: `open`): `isTransientDropError` matches the English PostgreSQL message substring `"permission denied to terminate process"` for SQLSTATE `42501`. Under a non-English `lc_messages` locale, retries would not trigger and `DropTestDatabase` would return the original error immediately. That behavior is fail-closed and introduces no privilege risk.

No critical, high, medium, or mandatory findings were identified.

## Tests

Independently executed in `/Users/abdullahzaher/ruxbase/.claude/worktrees/fix-drop-db-42501-v3`:

1. `go test -count=1 ./tests -run 'TestDatabaseURLHelpers|TestDropTestDatabaseRefusesNonTestDatabases|TestIsTransientDropError'` -- **pass** (`ok github.com/AbdullahZaher/ruxbase/tests 0.296s`).
2. `go vet -structtag=false ./tests/... ./internal/pgrolecheck/...` -- **pass** (exit 0, no diagnostics).
3. `./scripts/check-sql-patterns.sh` -- **pass** (`no SQLite only SQL found`).
4. `go test -v -count=1 ./internal/pgrolecheck/...` -- **pass** (`ok github.com/AbdullahZaher/ruxbase/internal/pgrolecheck 0.300s`; non-DB unit tests passed, PostgreSQL-backed tests skipped because `RUXBASE_TEST_URL` was not configured).
5. `git diff --check` and `gofmt -l internal/pgrolecheck/connector.go tests/db.go tests/db_test.go` -- **pass** (clean).
6. Live PostgreSQL 17 and PostgreSQL 18 integration tests (`TestNewTestDatabase`, `TestRestrictedIdentityAdmissionPostgreSQL`, and full CI parity suite) -- **not_run** in this read-only subagent environment (no `RUXBASE_TEST_URL` configured); executed by CI on the candidate PR.

## Limitations

- Live PostgreSQL 17 and PostgreSQL 18 integration tests were not executed in this read-only subagent session because no disposable PostgreSQL database (`RUXBASE_TEST_URL`) is configured here; live teardown and guarded-pool rejection behavior rely on CI execution.
- `dropDatabaseWithRetry` itself and the `OptionAfterConnect` close call were verified by code inspection and `pgx/v5` v5.11.0 source inspection rather than a live database fault-injection test in this session.
- `internal/pgrolecheck/contract_test.go` PostgreSQL subtests (`TestInspectPostgreSQL`, `TestRestrictedIdentityAdmissionPostgreSQL`) skipped locally for the same reason (`RUXBASE_TEST_URL` unset).

## Verdict

PASS

The candidate diff (`8f1fe41cf6e98fe61b8d2110fb0ff174a2a25c99`, tree `3ff2312dea4c5174b818c8faa231f38ca029f28d`) is minimal, well-scoped, fail-closed, and strictly matches the stated design: direct `DROP DATABASE IF EXISTS ... WITH (FORCE)` with bounded retry restricted to `55006` and backend-termination `42501` races in `tests/db.go`, explicit bounded `conn.Close` on `OptionAfterConnect` rejection in `internal/pgrolecheck/connector.go` (matching verified `pgx/v5` v5.11.0 behavior), and unit coverage in `tests/db_test.go`. All offline tests, vet, and SQL portability checks passed with zero mandatory findings.
