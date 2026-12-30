A11 Secondary Independent Re-Certification — PR #140 (Option F)

- **PR**: #140 (`perf(realtime): replace post-commit wakeCaptured UPDATE with read-only SELECT (Option F)`)
- **Role**: secondary (independent read-only review: concurrency, crash recovery, authorization, background stamping, and test rigor)
- **Reviewer Session ID**: `ca6ef447-d6d8-4324-8f71-000c378fabdb`
- **Model**: Antigravity (exact model ID not exposed to subagent)
- **Invoked At**: `2026-12-30T11:37:29Z`
- **Implementer Session ID (excluded)**: `e5df4c53-f0b8-45cb-8607-26d0e63903de`
- **Base Commit**: `37072203460ead47b5df9710d04cdd4d45f028d4`
- **Previous Reviewed Candidate (Round 1)**: `8fd9a13d931321f95256192950ce83542c156c86`
- **Candidate Commit**: `4737d584d8c7add58b041b0deb37010f45561978`
- **Candidate Tree**: `7872335d452616d532d65256fcb175455f2205e3`
- **Worktree (read-only)**: `/Users/abdullahzaher/ruxbase-option-f`
- **Changed Files (`37072203..4737d584`)**:
  - `CHANGELOG.md`
  - `apis/realtime_cluster.go`
  - `apis/realtime_option_f_internal_test.go`
  - `apis/realtime_option_f_test.go`
  - `docs/REALTIME.md`
  - `docs/contracts/reference.json`

## Production Code Assessment

`apis/realtime_cluster.go` is byte-for-byte unchanged from `8fd9a13d931321f95256192950ce83542c156c86` (SHA-256 `378531fb5225be4d3bbc38956da11bc0081008c6ad75181976ed19f04baa717d`). Its sole production change replaces the post-commit `UPDATE ... RETURNING` in `wakeCaptured` with the equivalent read-only `SELECT ... ORDER BY commit_xid DESC, created DESC, id COLLATE "C" DESC LIMIT 1`.

Re-verified invariants:

1. **Crash between source commit and `wakeCaptured`**: Row trigger `public._realtime_capture_row()` (`core/realtime_capture.go`) persists the event atomically inside the source transaction with `capture_expires_at = NULL`, `commit_xid = pg_current_xact_id()`, and `snapshot = to_jsonb(OLD/NEW)`.
2. **Restart before `capture_expires_at` is stamped**: `bindRealtimeFrontier` calls `f.ensure()` (`apis/realtime_frontier.go:359`), which stamps the first 100 pending rows and starts `f.run()`; with `lastCaptureObservation` initially zero, `f.run()` immediately drains remaining batches via `captureMore` (`rows >= 100`). Unstamped rows are never deleted by `Cluster.DeleteExpired()`.
3. **Long-running / out-of-order commits**: `frontier.step()` remains fenced strictly below `horizon` (`apis/realtime_frontier.go:631-656`). Unstamped rows are hidden until commit via MVCC and conservatively included in legacy timestamp replay (`apis/realtime.go:2452`), delta sync (`apis/realtime_sync.go:94`), and deleted-ID sync (`apis/realtime_sync_deleted.go:24`).
4. **Concurrent instances & backlogs >100**: `realtimeObserveCapturedCommits` (`apis/realtime_durability.go:150-156`) uses `ORDER BY commit_xid, created, id COLLATE "C" LIMIT 100 FOR UPDATE SKIP LOCKED`, matching `idx__realtime_events_capture_pending` (`migrations/1763000000_ruxbase_realtime_capture_pending_index.go`). Concurrent `Cluster.DeleteExpired()` re-evaluates `capture_expires_at IS NULL` under READ COMMITTED EPQ.
5. **Concurrent `DeleteExpired()` with replay and `wakeCaptured`**: Atomic CTE deletion plus monotonic `_realtime_replay_gaps` fence (`core/cluster/maintenance.go:72-94`) and double `historyOK()` in `realtimeReplayCursorForClient` preserve fail-closed replay.
6. **Read-only role compatibility, authorization & tenant isolation**: `wakeCaptured` no longer requires `UPDATE` privilege. `realtimeObserveCapturedCommits` guards `UPDATE` with `has_table_privilege(current_user, 'public._realtime_events', 'UPDATE')`. Authorization rules, tenant scoping, and RLS policies are untouched. `docs/contracts/reference.json` matches `docs/REALTIME.md` (`c769b6d4516e46916804bca7a71e302835957e4d`).

# Findings

- **OPTF-SEC-001 (MEDIUM, mandatory, resolved)**: `TestRealtimeOptionFNullExpiryReplayAndRetentionContract` (`apis/realtime_option_f_test.go:167-327`) now uses `newObserverFixture(t, false)`, adds `&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true}`, and backdates `updated` by 10 minutes so `realtimeDeltaSync` (`apis/realtime_sync.go:90,135`) must execute the `capturedIDs` `capture_expires_at IS NULL` query. It also seeds and stamps `delRec` prior to `since` before deleting it under `optf_hold_null` to exercise `syncDeletedIds` (`apis/realtime_sync_deleted.go:24`), verifies legacy timestamp SSE replay returns both unstamped backdated events, and verifies an exact cursor with `created` 10 minutes old receives `PB_RESYNC_REQUIRED` (cursor format matches `realtimeJournalCursorMarker = "j."` in `apis/realtime_cursor.go:18,68`).
- **OPTF-SEC-002 (MEDIUM, mandatory, resolved)**: `TestRealtimeOptionFWakeCapturedZeroUpdateStatements` (`apis/realtime_option_f_test.go:331-377`) uses `apis.BindRealtimeClusterEventsForTest(app)` (`apis/realtime_option_f_internal_test.go:7-12`), which binds `wakeCaptured` hooks and calls `f.stop()` before installing a `BEFORE UPDATE ON public._realtime_events FOR EACH STATEMENT` trigger. This eliminates the Round 1 500 ms observer race and deterministically proves zero `UPDATE` statements are issued across create, update, and delete. Live SSE delivery and eventual background stamping are covered separately in `TestRealtimeOptionFWakeCapturedLiveDelivery`.
- **OPTF-SEC-003 (MEDIUM, mandatory, resolved)**: `TestRealtimeOptionFRestartDrainsPendingBacklog` (`apis/realtime_option_f_test.go:120-165`) now binds a fresh `apis.NewRouter(app)` over 250 backdated unstamped rows, exercising `f.ensure()` startup stamping and `f.run()` `captureMore` draining to `total=250, unstamped=0, retained=250`. `TestRealtimeOptionFConcurrentObserveAndReadOnlyRole` (`apis/realtime_option_f_test.go:381-449`) runs 4 concurrent goroutines invoking `apis.ObserveCapturedCommitsForTest(app)` (`LIMIT 100 FOR UPDATE SKIP LOCKED`), verifies `captureMore=true` and `unstamped=0`, and checks `has_table_privilege` is `false` for `ruxbase_api`.
- **OPTF-SEC-004 (MEDIUM, mandatory, resolved)**: `CHANGELOG.md` and `docs/REALTIME.md` now explicitly distinguish bounded 100-row `FOR UPDATE SKIP LOCKED` `realtimeObserveCapturedCommits` from unbounded pre-existing `Cluster.DeleteExpired()`, disclose that bursts >100 unstamped writes trigger `PB_RESYNC_REQUIRED` (`replay_window_exceeded`) for legacy timestamp SSE clients (exact cursors unaffected), bursts >500 unstamped writes/deletes return HTTP `409` on `GET /api/realtime/sync`, and deployments lacking any table-level `UPDATE` observer retain unstamped rows without bound until stamping resumes, and record explicit owner authorization superseding `docs/performance/extreme-efficiency/PLAN.md` after migration `1763000000` fixed the O(backlog) sort cost behind revert `2f9edec9`. `docs/contracts/reference.json` is updated and matches `git hash-object docs/REALTIME.md`.
- **OPTF-SEC-005 (LOW, non-mandatory, open)**: Pre-existing operational edge cases remain unchanged: `Cluster.DeleteExpired()` (`core/cluster/maintenance.go:68-97`) executes stamping `UPDATE` and pruning `DELETE` non-transactionally without `SKIP LOCKED` (unstamped `rt.capture.%` rows remain safe because `NULL <= now()` is UNKNOWN); `f.ensure()` (`apis/realtime_frontier.go:359`) loops stalled if `realtimeObserveCapturedCommits` errors despite `has_table_privilege` returning `true` (e.g., read-only transaction/standby or trigger block); and `has_table_privilege` (`apis/realtime_durability.go:141`) returns `false` for column-only `UPDATE (capture_expires_at)` grants.
- **OPTF-SEC-006 (INFO, non-mandatory, open)**: Database-backed PG17/PG18 runtime tests were not executed directly by this read-only secondary reviewer (`RUXBASE_TEST_URL` unset, `psql`/`pg_ctl` absent, pre-existing Docker containers left untouched).
- **OPTF-SEC-007 (LOW, non-mandatory, open)**: Minor non-blocking test-hygiene notes in `apis/realtime_option_f_test.go`: (a) in `TestRealtimeOptionFConcurrentObserveAndReadOnlyRole` (lines 433-448), `pool.Exec("SET ROLE ruxbase_api")` and `pool.QueryRow(...)` are issued on `pgxpool` rather than one pinned `Acquire()`d connection (a pool mismatch would fail loudly rather than silently passing) and `ruxbase_api` is checked via raw `has_table_privilege` rather than through `ObserveCapturedCommitsForTest` on a `ruxbase_api`-connected `core.App`, plus `sawMore` could theoretically flake if 4 workers interleave strictly fewer than 100 rows each on 250 rows; (b) in `TestRealtimeOptionFNullExpiryReplayAndRetentionContract` (line 271), `staleExactCursor` uses a 10-minute-old timestamp prefix, which rejects at `parseRealtimeCursor` (`cursor_expired`) before reaching the `time.Since(anchor.Created) > realtimeReplayRetention` check at `apis/realtime.go:2466`.

# Tests

- `git rev-parse HEAD HEAD^{tree}` — **pass** (`4737d584d8c7add58b041b0deb37010f45561978` / `7872335d452616d532d65256fcb175455f2205e3`, worktree clean)
- `git diff 8fd9a13d931321f95256192950ce83542c156c86..4737d584d8c7add58b041b0deb37010f45561978` — **pass** (all 5 delta files audited; `apis/realtime_cluster.go` unchanged)
- `go build ./...` — **pass**
- `go vet -structtag=false ./...` — **pass**
- `./scripts/check-sql-patterns.sh` — **pass** (`no SQLite only SQL found`)
- `go test -c -race -o /dev/null ./apis` — **pass** (clean `-race` compilation with zero worktree artifacts)
- `git hash-object docs/REALTIME.md` vs `docs/contracts/reference.json` — **pass** (`c769b6d4516e46916804bca7a71e302835957e4d` matches)
- `go test -race ./apis -run 'TestRealtimeOptionF|TestRealtimeAtomicCapture|TestRealtimeRetention'` (PG17/PG18) — **not_run** (`RUXBASE_TEST_URL` unset and `psql`/`pg_ctl` absent; pre-existing Docker containers `ruxbase-optf-pg17` and `ruxbase-optf-pg18` left untouched to preserve strict read-only non-interference)
- `make test-accept`, `tests/e2e/...`, and SDK compatibility suite — **not_run** (out of scope for this read-only secondary review without a disposable `RUXBASE_TEST_URL`)

# Limitations

- No PostgreSQL 17 or 18 runtime tests were executed directly by this secondary reviewer (`RUXBASE_TEST_URL` is unset, `psql`/`pg_ctl` are absent, and pre-existing Docker containers were left untouched to maintain strict read-only non-interference).
- Only static checks (`go build`, `go vet -structtag=false`, `scripts/check-sql-patterns.sh`), `-race` test binary compilation, git diff inspection, `docs/contracts/reference.json` hash verification, and manual code audit were performed.
- The exact underlying model identifier is not exposed inside this subagent runtime context; `agent.model` records this honestly.
- No files were written inside `/Users/abdullahzaher/ruxbase-option-f`; report and record contents were returned to the parent session.

# Verdict

PASS

All four mandatory Round 1 findings (OPTF-SEC-001 through OPTF-SEC-004) are resolved in candidate 4737d584d8c7add58b041b0deb37010f45561978 (tree 7872335d452616d532d65256fcb175455f2205e3). Production code in apis/realtime_cluster.go preserves atomic trigger capture, horizon-fenced ordered delivery, authorization, tenant isolation, and read-only role compatibility. Only low and informational non-mandatory findings remain open (OPTF-SEC-005, OPTF-SEC-006, OPTF-SEC-007).
