# A11 Primary Certification Report - PR #150

- **PR:** 150 (https://github.com/ruxbase/ruxbase/pull/150)
- **Role:** primary
- **Branch:** `inv/ci-intermittents`
- **Candidate commit:** `ae1808f961f50cb8e977dbccfe0ffb8d967683cd`
- **Candidate tree:** `59d1520aedf85572fa227a37eb05e6f1156a13d9`
- **Base commit:** `86768f34575e5b587fc9a04a29b313247e7e8882`
- **Reviewer session ID:** `94d61a92-1bc4-48c2-b111-ac3becd6efd7`
- **Implementer session ID:** `c82208b0-e50b-413c-83a0-21f35cea46ff`
- **Scope:** non-critical (`scripts/agent_certification_gate.py:is_critical_path` returned `False` for both changed files)

## Scope and Independence Verification

- Verified `git rev-parse HEAD` equals `ae1808f961f50cb8e977dbccfe0ffb8d967683cd`.
- Verified `git rev-parse HEAD^{tree}` equals `59d1520aedf85572fa227a37eb05e6f1156a13d9`.
- Verified `git diff --stat 86768f34575e5b587fc9a04a29b313247e7e8882..ae1808f961f50cb8e977dbccfe0ffb8d967683cd` modifies only:
  1. `core/record_relation_armed_test.go` (+109/-...)
  2. `tests/e2e/realtime_frontier_multinode_test.go` (+507/-...)
  Total: 2 files changed, 586 insertions(+), 30 deletions(-).
- Confirmed zero production code, credentials, migrations, or governance files are modified.
- Confirmed `certification/pr-150/` is absent from candidate tree `59d1520aedf85572fa227a37eb05e6f1156a13d9` (0 entries).
- Confirmed this review operated strictly read-only on `/Users/abdullahzaher/ruxbase/.claude/worktrees/inv-ci-intermittents` and `/Users/abdullahzaher/ruxbase`, writing output only under `/tmp/pr150-a11-primary-v2/`.

## Detailed Inspection

### 1. `core/record_relation_armed_test.go`

- `errors.Is(err, errOrphanRollback)` is properly used when handling the rollback transaction return value (`if err != nil && !errors.Is(err, errOrphanRollback)`).
- On the `rollback == true` branch, the transaction records its own backend PID via `SELECT pg_backend_pid()` on `txApp.DB()`, deletes `target`, spawns `f.save(op, stale)` writing to a buffered channel `res` (capacity 1) with `close(finished)`, waits for `reached` (closed by `OnRecordUpdateExecute(children.Name)` after validations) or `finished`, then polls up to `orphanTimeout` every `5ms` until `finished`, `f.hasLockWaiter()`, or `hasOtherRowExclusiveLock(f, children.Name, txPID)` becomes true.
- `hasOtherRowExclusiveLock` binds both `{:t}` (table name) and `{:p}` (excluded `txPID`), excludes `pg_backend_pid()`, and restricts to `current_database()`, `mode = 'RowExclusiveLock'`, and `l.granted`. No SQL string concatenation is used.
- Once overlap is detected, the uncommitted delete is held for `50ms` (down from `300ms` in `orphanSettle`), leaving ample headroom under `referenceWaitTx = 1s` (and `referenceWaitSingle = 3s`). Because `pollReferences` begins only after `UPDATE children`, the overlap poll does not prematurely consume `referenceWaitTx`.
- Assertions are preserved and enriched with diagnostic context: `f.checkNoOrphans(children)` runs unconditionally, `writeErr != nil` fails fatally with elapsed time, hold time, lock flags, `deleteErr`, and stored `rel` values, and `slices.Equal(ids, want)` verifies exact stored IDs for both commit and rollback paths.
- `f.must` inside `hasOtherRowExclusiveLock` executes on the main test goroutine, not inside the spawned writer goroutine.

### 2. `tests/e2e/realtime_frontier_multinode_test.go`

- `reportInterruptionFailure` clones and sorts `missingJournaled` and `missingUnjournaled`, reads `apis.RealtimeFrontierStats(a)` (confirmed read-only and nil-safe in `apis/realtime_frontier.go`), and logs all pre-replay diagnostics (`delivered`, `wanted`, `backendsTerminated`, `streamClosed`, `streamErr`, `pbEvents`, `lastCursor`, `missingJournaled`, `missingUnjournaled`, `classifyQueryErrs`, `journalCoords` including `QueryErr`, and `frontierStats`) BEFORE checking `lastCursor == ""` or invoking `streamReplayProbe`.
- `streamReplayProbe` takes no `*testing.T`, handles request creation errors, HTTP transport errors, context deadline timeouts, non-200 SSE status, invalid `PB_CONNECT` payloads, non-204 subscribe status, `PB_RESYNC_REQUIRED`, other `PB_*` control events, and scanner/EOF errors cleanly without suppressing pre-replay diagnostics or converting any failure into a pass.
- `analyzeReplayFrames` performs exact JSON `record.id` matching and separately reports `expected`, `recovered`, `stillMissing`, `duplicates` (formatted as `id(xN)`), `unexpected`, and `unparseable`.
- `TestRealtime_DatabaseInterruptionLosesNoCommittedRow` checks the replay gap count query error fatally, preserves `count(*)` query errors in `classifyErrs`, preserves journal coordinate query errors in `journalCoord.QueryErr`, triggers `reportInterruptionFailure` whenever `len(missingJournaled) > 0 || len(classifyErrs) > 0`, and keeps the `lost > 0` fatal assertion intact.
- `TestRealtime_InterruptionDiagnosticsPreserveEvidenceOnReplayFailure` tests exact ID matching, HTTP 500 replay outage with journal query errors, and `PB_RESYNC_REQUIRED` during replay, asserting `fatalCount == 1`, `len(events) == 3`, and ordering of pre-replay diagnostics before replay output.
- `streamCollectDiag` guards `got`, `pbEvents`, and `streamErr` with a `sync.Mutex`, returns slice copies, checks `finished` non-blockingly for `closed`, enforces HTTP 204 on subscribe, separates `PB_*` events from data frames, and backs `streamCollect` as a thin wrapper. `TestRealtime_NodeFailureLosesNoCommittedRow` and `TestRealtime_RecordReadFailureHoldsTheReleaseInsteadOfSkipping` use `streamCollectDiag` cleanly.

## Tests

- `git diff --stat 86768f34575e5b587fc9a04a29b313247e7e8882..ae1808f961f50cb8e977dbccfe0ffb8d967683cd` -> pass (2 test files only)
- `git diff --check 86768f34575e5b587fc9a04a29b313247e7e8882..ae1808f961f50cb8e977dbccfe0ffb8d967683cd` -> pass
- `gofmt -l core/record_relation_armed_test.go tests/e2e/realtime_frontier_multinode_test.go` -> pass (no unformatted files)
- `go vet -structtag=false ./core/... ./tests/e2e/...` -> pass
- `./scripts/check-sql-patterns.sh` -> pass (`no SQLite only SQL found`)
- `go test -c -o /tmp/pr150-core.test ./core && go test -c -o /tmp/pr150-e2e.test ./tests/e2e && rm -f /tmp/pr150-core.test /tmp/pr150-e2e.test` -> pass
- Live PostgreSQL 17 and PostgreSQL 18 test execution -> not_run (not executed inside this read-only subagent session; executed on the implementer's disposable PG17/18 containers and on GitHub Actions CI for PR #150)

## Findings

1. **A11-PR150-001 (low, non-mandatory, open):** In `core/record_relation_armed_test.go` (`rollback == true`), if `SELECT pg_backend_pid()` or `txApp.Delete(f.find(target))` fails unexpectedly before `result = res` is assigned, `result` stays `nil` and `f.await(result)` waits for `orphanTimeout` (30s) before failing with `"timeout"` instead of reporting `deleteErr` immediately (unlike `f.during`, which checks `if result == nil`). It still fails closed and cannot produce a false pass.
2. **A11-PR150-002 (info, non-mandatory, open):** In `core/record_relation_armed_test.go`, `hasOtherRowExclusiveLock` filters `pg_locks` by `c.relname = {:t}` without constraining `pg_namespace` (e.g., `current_schema()`). Safe in `newOrphanFixture`'s isolated test database where `children` is unique; all parameters are safely bound.
3. **A11-PR150-003 (info, non-mandatory, open):** In `tests/e2e/realtime_frontier_multinode_test.go`, `reportInterruptionFailure` still invokes `streamReplayProbe` when `len(missingJournaled) == 0` and only `len(classifyErrs) > 0` triggered failure (if `lastCursor != ""`). The probe stops on the first data frame or `probeDeadline` (3s), pre-replay diagnostics are already logged, and `rep.fatalf` still runs unconditionally.
4. **A11-PR150-004 (info, non-mandatory, open):** In `tests/e2e/realtime_frontier_multinode_test.go`, `streamCollectDiag` sends the subscribe POST via `http.NewRequest` without `ctx` and does not wait on `<-finished` on the 5-second subscribe timeout path. Acceptable in test code because the server is closed via `defer srvA.Close()`.

## Limitations

- Live PostgreSQL 17 and PostgreSQL 18 tests were not run inside this read-only subagent session (they ran on the implementer's disposable PG17/18 containers and run on GitHub Actions CI for PR #150).
- Runtime behavior of `hasOtherRowExclusiveLock`, `streamReplayProbe`, and `TestRealtime_InterruptionDiagnosticsPreserveEvidenceOnReplayFailure` was verified via source review, `go vet`, SQL portability checks, and test-binary compilation rather than live database execution in this session.
- Only the two candidate-changed test files and their immediate helper/contract dependencies (`core/record_relation_orphans_test.go`, `core/record_references.go`, `core/record_references_check.go`, `apis/realtime_frontier.go`) were inspected.

## Verdict

PASS
