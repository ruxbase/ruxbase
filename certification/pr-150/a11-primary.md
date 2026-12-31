# A11 Primary Independent Review - Ruxbase PR #150

- **PR**: #150 (`inv/ci-intermittents`)
- **Role**: primary (A11, independent, read-only)
- **Session ID**: `57ce1aa4-b6ca-4731-b4fe-51fb7aa53963`
- **Implementer Session ID**: `c82208b0-e50b-413c-83a0-21f35cea46ff`
- **Candidate Commit**: `2287e9646b5d3dad3f752cc392fe9674e45cec94`
- **Candidate Tree**: `0aad09b25b65d90dbe9e349096d487ed0f02220a`
- **Base / Merge-Base**: `06c7c9029a76d91eb77b75cd49dcbaf5a35bdcc3` (`origin/main`, PocketBase v0.44.0 + `js-yaml` `4.3.3`)
- **Scope**: non-critical (`is_critical_path` returned `False` for all changed files)

## Scope and Merge Integrity

`git diff --name-only 06c7c9029a76d91eb77b75cd49dcbaf5a35bdcc3..2287e9646b5d3dad3f752cc392fe9674e45cec94`
contains strictly two test files:

1. `core/record_relation_armed_test.go` (+100 / -9 lines)
2. `tests/e2e/realtime_frontier_multinode_test.go` (+479 / -21 lines)

Total diffstat: `2 files changed, 579 insertions(+), 30 deletions(-)`.
`git ls-tree -r --name-only 2287e9646b5d3dad3f752cc392fe9674e45cec94 -- certification/pr-150/`
returned zero entries, confirming the candidate tree does not contain `certification/pr-150/`.

No production Go files, migrations, workflows (`.github/`), scripts (`scripts/`), credentials,
`UPSTREAM.lock.json`, `go.mod`, `go.sum`, or `website/` files are modified by PR #150 relative
to `origin/main` (`06c7c9029a76d91eb77b75cd49dcbaf5a35bdcc3`). Verification of the merge commit
`2287e9646b5d3dad3f752cc392fe9674e45cec94` (parents `4cd3aeab` and `06c7c902`) confirmed that:

- PocketBase v0.44.0 integration from `origin/main` is preserved untouched (`UPSTREAM.lock.json`
  records `reference_version: "v0.44.0"`, `reference_commit: "150266e5f3e444a47b2e979ac430dd85dbbdc733"`).
- `website/package-lock.json` retains `node_modules/js-yaml` at version `4.3.3`.
- `apis/realtime.go` changes from v0.44.0 (excluding OAuth2 clients from idle-timeout extension
  and requiring confirmation on cross-site `sec-fetch-site`) are preserved untouched and do not
  conflict with the non-OAuth2 collection SSE streams exercised by the e2e test.
- Optimized CI workflows and security scripts from `origin/main` (`scripts/ci-test.sh`,
  `scripts/sdk-test.sh`, `scripts/test_upstream_monitor.py`,
  `scripts/test_version_alignment_gate.py`) are preserved untouched.

## Technical Review

### 1. `core/record_relation_armed_test.go`

In `TestRelationArmedModifierReplayDuringDelete`, the `rollback == true` path replaces
`f.during(...)` (which waits up to `orphanSettle` = 300 ms and could consume a large share of the
`referenceWaitTx` = 1 s budget in `core/record_references.go`) with explicit overlap
synchronization:

- Opens `f.app.RunInTransaction(...)`, records `txPID` via `SELECT pg_backend_pid()`, and executes
  `txApp.Delete(f.find(target))`.
- Launches `f.save(op, stale)` on a goroutine and waits on `reached` (`f.validated(children)`),
  early `finished`, or `orphanTimeout` (calling `t.Fatal` only on the test goroutine, not the
  spawned goroutine).
- Polls up to `orphanTimeout` (5 ms interval) until `f.hasLockWaiter()` or
  `hasOtherRowExclusiveLock(f, children.Name, txPID)` observes overlap, then holds the delete
  transaction open for at most `50ms` (or until `finished`) before returning `errOrphanRollback`.
- `errors.Is(err, errOrphanRollback)` suppresses the intentional rollback sentinel while preserving
  unexpected errors in `deleteErr`, and `f.await(result)` collects `writeErr`.
- All original assertions remain intact: `f.checkNoOrphans(children)`, `writeErr == nil` on
  rollback (with enriched failure context), `writeErr` containing `"rel: "` on commit, and
  `slices.Equal(ids, want)`.
- `hasOtherRowExclusiveLock` uses bound parameters (`{:t}`, `{:p}`), PG17+-standard `pg_locks` /
  `pg_class` / `pg_database` catalogs, filters `l.mode = 'RowExclusiveLock' AND l.granted`, and
  excludes both `excludePID` and `pg_backend_pid()`.

### 2. `tests/e2e/realtime_frontier_multinode_test.go`

The realtime interruption test is updated to preserve failure evidence without changing pass/fail
semantics or weakening assertions:

- `streamCollectDiag` wraps the SSE collector, validates `PB_CONNECT` payload and subscribe HTTP
  `204 No Content`, tracks `PB_*` control events, close/scanner error (`streamErr`), completion
  state (`closed`), and `lastCursor`. No remaining callers of the removed `streamCollect` wrapper
  exist in the repository.
- `streamReplayProbe` opens a bounded `Last-Event-ID` replay stream with `context.WithTimeout`,
  never calls `t.Fatal`, captures HTTP/subscribe/scanner errors and `PB_RESYNC_REQUIRED` events,
  and stops early once `stopWhen` is satisfied.
- `analyzeReplayFrames` performs exact record-ID accounting across `expected`, `recovered`,
  `stillMissing`, `duplicates`, `unexpected`, and `unparseable` frame counts.
- `reportInterruptionFailure` queries `apis.RealtimeFrontierStats(a)` (compatible with
  `apis/realtime_frontier.go`), logs all pre-replay diagnostics (including `classifyQueryErrs`,
  `journalCoords`, `streamClosed`, `streamErr`, `pbEvents`, `lastCursor`, and `frontierStats`)
  BEFORE attempting replay, skips replay cleanly when `lastCursor == ""`, logs the replay probe
  result, and unconditionally calls `rep.fatalf(...)`.
- In `TestRealtime_DatabaseInterruptionLosesNoCommittedRow`, errors from `_realtime_events` count
  and coordinate queries are captured into `classifyErrs` and `coord.QueryErr` instead of
  short-circuiting via `t.Fatal`. Entering `reportInterruptionFailure` triggers whenever
  `len(missingJournaled) > 0 || len(classifyErrs) > 0`.
- `TestRealtime_InterruptionDiagnosticsPreserveEvidenceOnReplayFailure` exercises exact ID
  accounting, an HTTP 500 replay outage with non-empty `classifyErrs` and `QueryErr`, and a
  `PB_RESYNC_REQUIRED` replay response, verifying pre-replay log ordering and exactly one fatal
  call per failure path.

Original realtime interruption CI incident classification: `INSUFFICIENT_EVIDENCE` (this PR adds
diagnostics and does not claim a proven root-cause fix for the prior transient CI failure).

## Findings

- **A11-PR150-001** (`info`, non-mandatory, `open`): `hasOtherRowExclusiveLock` in
  `core/record_relation_armed_test.go` filters `pg_class.relname = {:t}` within the current
  database without constraining `c.relnamespace`. Safe in isolated per-test databases with unique
  collection names, and low-risk test-only code.
- **A11-PR150-002** (`info`, non-mandatory, `open`): In `reportInterruptionFailure`, if invoked
  solely due to `len(classifyErrs) > 0` with `len(missingJournaled) == 0`, `expectedSet` is empty
  and `stopWhen` returns `true` on the first non-`PB_` frame (or waits up to `probeDeadline` if no
  frames arrive). Safe because pre-replay diagnostics are already logged and `rep.fatalf` is always
  called unconditionally afterward.
- **A11-PR150-003** (`info`, non-mandatory, `open`): The coordinate query
  `SELECT id, commit_xid::text AS xid, created::text AS created FROM public._realtime_events WHERE record_id = {:r} LIMIT 1`
  has no `ORDER BY` clause; acceptable because the test only performs inserts for each record ID.
- **A11-PR150-004** (`info`, non-mandatory, `open`): The original realtime interruption CI incident
  remains classified as `INSUFFICIENT_EVIDENCE`; PR #150 only improves diagnostic preservation
  without altering production realtime code.

No critical, high, medium, or mandatory findings were identified.

## Tests

Executed read-only in `/Users/abdullahzaher/ruxbase/.claude/worktrees/inv-ci-intermittents`:

- `git diff --check 06c7c9029a76d91eb77b75cd49dcbaf5a35bdcc3..2287e9646b5d3dad3f752cc392fe9674e45cec94` -> PASS
- `gofmt -l core/record_relation_armed_test.go tests/e2e/realtime_frontier_multinode_test.go` -> PASS (no unformatted files)
- `go vet -structtag=false ./core/... ./tests/e2e/...` -> PASS
- `./scripts/check-sql-patterns.sh` -> PASS (`no SQLite only SQL found`)
- `go test -c -o /tmp/pr150-a11-core.test ./core && go test -c -o /tmp/pr150-a11-e2e.test ./tests/e2e && rm -f /tmp/pr150-a11-core.test /tmp/pr150-a11-e2e.test` -> PASS (compile-only; temporary binaries removed)
- Live PostgreSQL 17 and PostgreSQL 18 runtime tests (`TestRelationArmedModifierReplayDuringDelete`,
  `TestRealtime_DatabaseInterruptionLosesNoCommittedRow`,
  `TestRealtime_InterruptionDiagnosticsPreserveEvidenceOnReplayFailure`) -> NOT RUN in this
  read-only subagent session (no `RUXBASE_TEST_URL` configured; executing on GitHub Actions CI for
  PR #150).

## Limitations

- Live PostgreSQL 17 and PostgreSQL 18 integration and e2e tests were not executed inside this
  read-only subagent session because no disposable PostgreSQL database (`RUXBASE_TEST_URL`) is
  configured here. Runtime verification relies on GitHub Actions CI for PR #150 on candidate commit
  `2287e9646b5d3dad3f752cc392fe9674e45cec94`.
- The original realtime interruption CI incident remains `INSUFFICIENT_EVIDENCE` until a live
  reproduction emits the new pre-replay and replay diagnostics.
- `core` and `tests/e2e` packages were verified by static inspection, `go vet`, SQL portability
  checking, and compile-only `go test -c` builds.

## Verdict

PASS

Candidate commit `2287e9646b5d3dad3f752cc392fe9674e45cec94` (tree
`0aad09b25b65d90dbe9e349096d487ed0f02220a`) cleanly merges `origin/main` (`06c7c902`, PocketBase
v0.44.0 and `js-yaml` `4.3.3`) with zero changes outside the two reviewed test files. All static
and compile-only checks succeeded, production contracts and safeguards remain untouched, and no
mandatory issues were found.
