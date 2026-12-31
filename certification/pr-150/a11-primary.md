# A11 Primary Certification Report - PR #150

## Scope and Candidate Provenance

- Pull Request: #150
- Role: Primary independent A11 reviewer (read-only)
- Reviewer session ID: `77f1c00d-7b6b-4ffc-a5ce-ca32a5ae1eff`
- Implementer session ID: `c82208b0-e50b-413c-83a0-21f35cea46ff`
- Candidate commit: `ee1969b5db30f2bc76881ea19dcfbe1d8a625bed`
- Candidate tree: `7cca2cbfa6d025b1e6ef458a3b066d5250ac7b89`
- Merge-base commit: `86768f34575e5b587fc9a04a29b313247e7e8882`
- Candidate commit time: `2026-12-31T04:02:21Z`
- Critical scope: `false` (verified via `scripts/agent_certification_gate.py:is_critical_path`)

Changed files relative to merge-base `86768f34575e5b587fc9a04a29b313247e7e8882`:
- `core/record_relation_armed_test.go` (109 lines changed)
- `tests/e2e/realtime_frontier_multinode_test.go` (500 lines changed)

No production code, SQL migrations, credentials, lockfiles, CI workflows, or governance files are modified. `certification/pr-150/` is confirmed absent from candidate tree `7cca2cbfa6d025b1e6ef458a3b066d5250ac7b89`.

## Delta From Prior Candidate `ae1808f961f50cb8e977dbccfe0ffb8d967683cd`

- `git diff ae1808f961f50cb8e977dbccfe0ffb8d967683cd..ee1969b5db30f2bc76881ea19dcfbe1d8a625bed` deletes strictly 7 lines in `tests/e2e/realtime_frontier_multinode_test.go`: the unused `streamCollect` wrapper function.
- Intermediate commit `66083b5b22a877810b4298745f3fbfb2d9287a65` added `certification/pr-150/a11-primary.json` and `certification/pr-150/a11-primary.md`, and `ee1969b5db30f2bc76881ea19dcfbe1d8a625bed` removed both stale files. Neither file exists in `ee1969b5db30f2bc76881ea19dcfbe1d8a625bed`.
- `git grep -nw streamCollect ee1969b5db30f2bc76881ea19dcfbe1d8a625bed` returned zero matches; all three callers in `tests/e2e/realtime_frontier_multinode_test.go` use `streamCollectDiag` directly.

## Technical Review

### 1. `core/record_relation_armed_test.go`

In `TestRelationArmedModifierReplayDuringDelete`, the `rollback == true` path replaces the 300ms `orphanSettle` wait inside `f.during`/`f.start` with deterministic overlap synchronization so the uncommitted delete does not consume 300ms of the 1s `referenceWaitTx` budget (`core/record_references.go:29`).

- Captures `txPID` via `SELECT pg_backend_pid()` on `txApp.DB()`, deletes `target` inside the transaction, and runs `f.save(op, stale)` in a goroutine with buffered result channel `res` and close-signal channel `finished`.
- Waits on `<-reached` (validation passed), `<-finished`, or `orphanTimeout`.
- Polls up to `orphanTimeout` for `finished`, `f.hasLockWaiter()`, or `hasOtherRowExclusiveLock(f, children.Name, txPID)`, sleeping 5ms between polls.
- Holds the uncommitted delete open for up to 50ms (or until `finished`), records `held` and `lockWaiter`, and returns `errOrphanRollback`.
- Uses `errors.Is(err, errOrphanRollback)` before assigning `deleteErr`, then awaits `result` via `f.await(result)`.
- `hasOtherRowExclusiveLock` queries `pg_locks` joined with `pg_class` using parameterized dbx bindings (`{:t}`, `{:p}`), excludes both `txPID` and `pg_backend_pid()`, and uses PostgreSQL 17 compatible SQL.
- Preserves all assertions: `f.checkNoOrphans(children)`, `writeErr == nil` (with diagnostic context on failure), and `slices.Equal(ids, want)` including `target.Id`.

### 2. `tests/e2e/realtime_frontier_multinode_test.go`

- `streamCollector` and `streamCollectDiag` keep one SSE connection open, verify `PB_CONNECT` JSON and HTTP 204 subscribe status, separate `PB_*` control frames into `pbEvents`, record `scanner.Err()` or `"EOF"` into `streamErr` under `mu`, and expose race-safe `frames()`, `diag()`, and `stop()`.
- `streamReplayProbe` uses a bounded `context.WithTimeout`, sends `Last-Event-ID`, never calls `t.Fatal`, closes HTTP response bodies, records HTTP/subscribe errors, captures `PB_RESYNC_REQUIRED` and other `PB_*` frames, and reports `streamErr` and `timedOut`.
- `analyzeReplayFrames` clones and sorts expected missing IDs and accurately classifies `recovered`, `stillMissing`, `duplicates`, `unexpected`, and `unparseable` frames.
- `reportInterruptionFailure` logs all original failure diagnostics (delivery counts, backend terminations, `streamClosed`, `streamErr`, `pbEvents`, `lastCursor`, `missingJournaled`, `missingUnjournaled`, `classifyQueryErrs`, `journalCoords`, and `apis.RealtimeFrontierStats(a)`) BEFORE attempting replay. Empty `lastCursor` skips replay cleanly and still calls `rep.fatalf`. A replay probe error or `PB_RESYNC_REQUIRED` never hides the original evidence, and `rep.fatalf` is always called.
- `TestRealtime_DatabaseInterruptionLosesNoCommittedRow` preserves both journal count query errors (`classifyErrs`) and journal coordinate query errors (`coord.QueryErr`). All SQL queries use dbx parameter binding (`{:c}`, `{:r}`) and PostgreSQL 17 compatible casts.
- `TestRealtime_InterruptionDiagnosticsPreserveEvidenceOnReplayFailure` exercises exact record-ID matching, fault-injected HTTP 500 replay outage with journal query errors, and fault-injected `PB_RESYNC_REQUIRED` during replay, asserting `fatalCount == 1` and exact log ordering and content.

## Tests

- `git diff --check 86768f34575e5b587fc9a04a29b313247e7e8882..ee1969b5db30f2bc76881ea19dcfbe1d8a625bed`: pass
- `gofmt -l core/record_relation_armed_test.go tests/e2e/realtime_frontier_multinode_test.go`: pass (no unformatted files)
- `go vet -structtag=false ./core/... ./tests/e2e/...`: pass
- `./scripts/check-sql-patterns.sh`: pass (`no SQLite only SQL found`)
- `go test -c -o /tmp/pr150-core.test ./core && go test -c -o /tmp/pr150-e2e.test ./tests/e2e && rm -f /tmp/pr150-core.test /tmp/pr150-e2e.test`: pass
- Live PostgreSQL 17 and PostgreSQL 18 test execution (`TestRelationArmedModifierReplayDuringDelete`, `TestRealtime_DatabaseInterruptionLosesNoCommittedRow`, `TestRealtime_InterruptionDiagnosticsPreserveEvidenceOnReplayFailure`): not_run in this read-only subagent session (executed on the implementer's disposable PG17/18 containers and on GitHub Actions CI for PR #150).

## Findings

- `A11-PR150-001` (info, mandatory: false, status: open): `hasOtherRowExclusiveLock` in `core/record_relation_armed_test.go` filters `pg_class.relname` without constraining `pg_namespace.nspname = current_schema()`. This is safe inside the ephemeral single-schema fixture with unique collection names, but schema-qualifying the join would guard against hypothetical cross-schema name collisions.
- `A11-PR150-002` (info, mandatory: false, status: open): In the rollback branch of `TestRelationArmedModifierReplayDuringDelete`, `deleteErr` is included in the `t.Fatalf` message if `writeErr != nil` rather than asserted separately with `f.must(deleteErr)`. This matches the prior `f.during` rollback behavior and improves diagnostic visibility.
- `A11-PR150-003` (info, mandatory: false, status: open): `TestRealtime_InterruptionDiagnosticsPreserveEvidenceOnReplayFailure` starts `ephemeralNodes(t)` to supply a `core.App` for `apis.RealtimeFrontierStats(a)`, so running it requires a disposable PostgreSQL database even though its replay probes use `httptest.NewServer` mocks.

## Limitations

- Live PostgreSQL 17 and PostgreSQL 18 integration tests were not run inside this read-only subagent session; live database verification relies on the implementer's disposable PG17/18 test runs and GitHub Actions CI for PR #150.
- Full `golangci-lint` (`make lint`) was not re-run inside this subagent session; `gofmt -l`, `go vet -structtag=false`, `./scripts/check-sql-patterns.sh`, and compile-only `go test -c` were executed, and the unused `streamCollect` function flagged by `ci/lint` was verified removed with zero remaining references.
- Race detector execution (`go test -race`) against live PostgreSQL was not run in this read-only subagent session; mutex and channel synchronization in `streamCollector` and the rollback overlap goroutine were verified by code inspection.

## Verdict

PASS

Candidate `ee1969b5db30f2bc76881ea19dcfbe1d8a625bed` (tree `7cca2cbfa6d025b1e6ef458a3b066d5250ac7b89`) is strictly scoped to two test files, removes the unused `streamCollect` wrapper with zero remaining references, excludes `certification/pr-150/`, preserves all behavioral assertions and diagnostic evidence ordering, and passes all executed read-only verification checks with zero mandatory findings.
