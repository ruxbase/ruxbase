# A11 Primary Review Report -- PR #140 (Option F, Final Re-Certification)

- **PR**: `#140` (`perf(realtime): replace post-commit wakeCaptured UPDATE with read-only SELECT (Option F)`)
- **Role**: `primary` (Retention, Replay, Durability & Scope)
- **Candidate Commit**: `4737d584d8c7add58b041b0deb37010f45561978`
- **Candidate Tree**: `7872335d452616d532d65256fcb175455f2205e3`
- **Base Commit**: `37072203460ead47b5df9710d04cdd4d45f028d4`
- **Remediation Delta (`8fd9a13d..4737d584`)**: Touches only `CHANGELOG.md`, `apis/realtime_option_f_internal_test.go` (test-only helpers), `apis/realtime_option_f_test.go`, `docs/REALTIME.md`, and `docs/contracts/reference.json` (`docs/REALTIME.md` blob SHA refreshed to `c769b6d4516e46916804bca7a71e302835957e4d`). Production code in `apis/realtime_cluster.go` is byte-identical to `8fd9a13d` (SHA-256 `378531fb5225be4d3bbc38956da11bc0081008c6ad75181976ed19f04baa717d`).
- **Session ID**: `fcf1d0ba-eafe-4111-a8f0-a21ebe6dad39` (independent of implementer `e5df4c53-f0b8-45cb-8607-26d0e63903de`)
- **Mode**: Read-only; no repository files modified.

# Findings

## Scope Verification
`git diff --stat 37072203460ead47b5df9710d04cdd4d45f028d4..4737d584d8c7add58b041b0deb37010f45561978` touches exactly 6 files (`CHANGELOG.md`, `apis/realtime_cluster.go`, `apis/realtime_option_f_internal_test.go`, `apis/realtime_option_f_test.go`, `docs/REALTIME.md`, `docs/contracts/reference.json`; 520 insertions / 11 deletions). Production code change remains strictly Option F in `apis/realtime_cluster.go:203-212`: replacing the post-commit `UPDATE ... RETURNING` in `wakeCaptured` with the equivalent read-only `SELECT id, created, commit_xid::text AS xid_text, coalesce(snapshot::text,'') AS snapshot ... ORDER BY commit_xid DESC, created DESC, id COLLATE "C" DESC LIMIT 1`. `apis/realtime_option_f_internal_test.go` compiles only during `go test` and introduces no production API or behavior change. No observability API changes, no Options A-E, no connection pool changes, no migrations, and no redesign are included.

## Durability, Ordering, Isolation & Compatibility
- **Atomic capture & rollback isolation**: Trigger-based capture (`public._realtime_capture_row()` in `core/realtime_capture.go`) remains atomic with DML. Model after-success hooks fire post-commit (`core/db.go:144-160, 319-338, 533-549`). Rollback leaves zero journal rows and publishes nothing (`TestRealtimeOptionFRollbackNeverPublishes`).
- **Deterministic zero-UPDATE wake-up**: `TestRealtimeOptionFWakeCapturedZeroUpdateStatements` binds `wakeCaptured` with the frontier stopped and installs a `FOR EACH STATEMENT` `BEFORE UPDATE` trigger on `public._realtime_events`, proving create/update/delete record zero failures and leave all 3 capture rows unstamped.
- **Commit ordering, monotonicity & replay-to-live**: Identical projection, aliases, filter, and `ORDER BY commit_xid DESC, created DESC, id COLLATE "C" DESC LIMIT 1` as the prior subquery. Frontier release order, `xid8` horizon fencing, replay-to-live gate fencing, and duplicate suppression are unchanged.
- **Auth, tenant isolation & read-only role compatibility**: Unchanged authorization/tenant enforcement at delivery, replay, and sync time. `TestRealtimeOptionFConcurrentObserveAndReadOnlyRole` exercises 4 concurrent bounded `realtimeObserveCapturedCommits` workers (`LIMIT 100 FOR UPDATE SKIP LOCKED`, confirming `captureMore=true` and 0 unstamped rows across 250 pending captures) and verifies `has_table_privilege(current_user, 'public._realtime_events', 'UPDATE')` returns `false` under `SET ROLE ruxbase_api` on both PG17.12 and PG18.7 (no skip).

## Explicit Assessment: `NULL capture_expires_at` Retention Window & Disclosure
When stamping is delayed or unavailable (or no stamper holds table-level `UPDATE` privilege), `NULL capture_expires_at` extends legacy timestamp eligibility beyond 5 minutes:
1. `apis/realtime.go:2452` (legacy timestamp SSE replay), `apis/realtime_sync.go:94` (delta sync live records), and `apis/realtime_sync_deleted.go:24` (delta sync deleted IDs) unconditionally include `rt.capture.%` rows where `capture_expires_at IS NULL` regardless of `created`.
2. `TestRealtimeOptionFNullExpiryReplayAndRetentionContract` now verifies all five behaviors directly on both PG17.12 and PG18.7: delta sync with backdated `updated` and `created` returns both live and deleted unstamped records; legacy timestamp SSE replay delivers both without `PB_RESYNC_REQUIRED`; exact-cursor SSE replay rejects a 10-minute-old `created` anchor with `PB_RESYNC_REQUIRED` even while `capture_expires_at IS NULL`; `Cluster.DeleteExpired()` fails closed while `UPDATE` is blocked; and once unblocked and expired, `Cluster.DeleteExpired()` deletes the row and writes a prune fence.
3. Both `docs/REALTIME.md:324-343` and `CHANGELOG.md:4-23` accurately disclose the bounded 100-row `FOR UPDATE SKIP LOCKED` observer vs unbounded pre-existing `Cluster.DeleteExpired()`, table-level `UPDATE` privilege requirement, `>100` `replay_window_exceeded` / `>500` HTTP `409` burst bounds, unbounded retention when no stamper has `UPDATE`, unchanged exact-cursor 5-minute anchor rejection, and explicit authorization superseding `PLAN.md` after migration `1763000000` (`idx__realtime_events_capture_pending`).

## Itemized Findings
- **PRI-140-001 (low, non-mandatory, resolved)**: Fixed in `4737d584`. `CHANGELOG.md` lines 11-14 now accurately distinguish bounded 100-row `FOR UPDATE SKIP LOCKED` batches in `realtimeObserveCapturedCommits` from the unbounded pre-existing `UPDATE` in `Cluster.DeleteExpired()`, matching `docs/REALTIME.md:324-328`.
- **PRI-140-002 (low, non-mandatory, open)**: Inherent operational trade-off of Option F (not a defect): normal mutations start with `capture_expires_at IS NULL` until asynchronous stamping runs (~500 ms active, ~2 s idle, immediate drain at >=100 rows). Under delayed/unavailable stamping or absent table-level `UPDATE` privilege across all stampers, legacy timestamp replay and delta sync include unstamped rows beyond 5 minutes and can trigger `replay_window_exceeded` (>100 events), HTTP 409 (>500 distinct records/deletes), or unbounded retention until stamping resumes. Accurately disclosed in `CHANGELOG.md:4-23` and `docs/REALTIME.md:324-343`; exact-cursor 5-minute anchor rejection and fail-closed `Cluster.DeleteExpired()` remain intact.
- **PRI-140-003 (info, non-mandatory, resolved)**: Fixed in `4737d584`. `TestRealtimeOptionFWakeCapturedZeroUpdateStatements` removes the background-observer trigger race; `TestRealtimeOptionFRestartDrainsPendingBacklog` exercises router restart + `frontier.ensure()` + `captureMore` draining; `TestRealtimeOptionFConcurrentObserveAndReadOnlyRole` tests 4 concurrent bounded `realtimeObserveCapturedCommits` workers plus `SET ROLE ruxbase_api` `has_table_privilege == false`; `TestRealtimeOptionFNullExpiryReplayAndRetentionContract` tests backdated `updated` delta sync (live and deleted), legacy timestamp SSE replay, and exact-cursor 5-minute anchor rejection with `NULL capture_expires_at`.
- **PRI-140-004 (info, non-mandatory, open)**: Pre-existing `Cluster.DeleteExpired()` behavior (`core/cluster/maintenance.go:68-105`) runs an unordered, unbounded `UPDATE` without `SKIP LOCKED` and continues to execute `DELETE` after an `UPDATE` error (safe for `rt.capture.%` rows because `NULL <= now()` is unknown, returning the `UPDATE` error via `errors.Join`).
- **PRI-140-005 (info, non-mandatory, open)**: The read-only `wakeCaptured` `SELECT` uses `Index Scan` (not `Index Only Scan`) on `idx__realtime_events_hooks_lookup` because `snapshot` is fetched from the heap (verified in prior run on `8fd9a13d`: 1 row, 3 local buffer hits; 0.020 ms PG17 / 0.016 ms PG18; `apis/realtime_cluster.go` unchanged in `4737d584`).

# Tests

All checks were executed independently read-only on candidate `4737d584d8c7add58b041b0deb37010f45561978` (Go `go1.25.5 darwin/arm64`, PG `17.12` on `127.0.0.1:55417`, PG `18.7` on `127.0.0.1:55418`):
- `git rev-parse HEAD HEAD^{tree}`, `git status --short`, `git diff --stat 37072203..4737d584`, `git diff 8fd9a13d..4737d584`: PASS (exact commit/tree match, clean worktree, `apis/realtime_cluster.go` unchanged from `8fd9a13d`).
- `python3` verification of all 57 `docs/contracts/reference.json` blob SHAs vs `git rev-parse HEAD:<path>`: PASS (`checked=57 mismatches=[]`).
- `go vet ./apis/... ./core/... ./migrations/...`: PASS (exit 0).
- `go build ./...`: PASS (exit 0).
- PG17.12 `go test -v -race -count=1 -run 'TestRealtimeOptionF' ./apis/`: PASS (`16.238s`; all 6 tests passed, zero skips, including `SET ROLE ruxbase_api` privilege check).
- PG18.7 `go test -v -race -count=1 -run 'TestRealtimeOptionF' ./apis/`: PASS (`15.206s`; all 6 tests passed, zero skips, including `SET ROLE ruxbase_api` privilege check).
- Carried forward unchanged from `8fd9a13d` (production code in `apis/realtime_cluster.go` byte-identical): PG17/PG18 `TestRealtimeAtomicCapture*`, migration index tests (`TestRealtimeHooksLookupIndexMigration`, `TestRealtimeCapturePendingIndexMigration`), PG17 replay/frontier/prune/sync/`TestClusterDeleteExpired` suite (`apis` `73.529s`, `core` `1.055s`), `./scripts/check-sql-patterns.sh`, and PG17/PG18 `EXPLAIN (ANALYZE, BUFFERS)` temp-table plans.

# Limitations

- `TestRealtimeAtomicCapturePostgreSQLImmediateCrash` and `TestRealtimeAtomicCapturePruneFenceSurvivesCrash` were skipped on `8fd9a13d` (and not re-run on `4737d584`) because they require an isolated PostgreSQL crash runner.
- `TestRealtimeAtomicCapture*`, migration index tests, replay/frontier/prune/sync suite, `./scripts/check-sql-patterns.sh`, and `EXPLAIN (ANALYZE, BUFFERS)` were not re-run on `4737d584` because `apis/realtime_cluster.go` and all other production/migration files are byte-identical to `8fd9a13d`.
- Did not execute latency/WAL-fsync benchmarks, full `make test-accept`, E2E cluster/realtime suites, SDK compatibility suite, or `golangci-lint`.
- Exact underlying model variant string is not exposed in runtime metadata; agent provenance records this truthfully.
- `scope.critical=true` (realtime journal wake-up/retention semantics); an independent secondary A11 certification record is also required for commit `4737d584d8c7add58b041b0deb37010f45561978`.

# Verdict
PASS

PR #140 candidate `4737d584d8c7add58b041b0deb37010f45561978` satisfies Option F scope, atomic capture, rollback isolation, deterministic zero-UPDATE wake-up, journal ordering, replay-to-live fencing, authorization/tenant isolation, read-only role compatibility, and accurate retention disclosure across both PG17.12 and PG18.7 with `-race`. Only non-mandatory low/info observations remain open (PRI-140-002, PRI-140-004, PRI-140-005).
