# A11 Primary Certification Report -- PR #150

- **Repository:** `ruxbase/ruxbase`
- **Pull Request:** #150 (`inv/ci-intermittents`)
- **Role:** `primary`
- **Candidate Commit:** `9fd71682b498335c56b375550777814538d3b7b0`
- **Candidate Tree:** `0627b3bd1c1d963af4d7a997e48e63e4df9bf81a`
- **Merge-Base:** `86768f34575e5b587fc9a04a29b313247e7e8882`
- **Scope:** `critical: false` (verified via `scripts/agent_certification_gate.py:is_critical_path`)
- **Agent:** A11 (`Antigravity (Google DeepMind)`)
- **Session ID:** `4886f585-adde-4ffa-9e67-48c9e6892199`
- **Implementer Session ID:** `c82208b0-e50b-413c-83a0-21f35cea46ff`
- **Invoked At (UTC):** `2026-12-31T03:43:19Z`
- **Mode:** Read-only certification review (no edits, commits, pushes, or worktree modifications)

## Scope and Candidate Verification

Verified directly in `/Users/abdullahzaher/ruxbase/.claude/worktrees/inv-ci-intermittents`:

- `git rev-parse HEAD` returned `9fd71682b498335c56b375550777814538d3b7b0`.
- `git rev-parse HEAD^{tree}` returned `0627b3bd1c1d963af4d7a997e48e63e4df9bf81a`.
- `git merge-base HEAD 86768f34575e5b587fc9a04a29b313247e7e8882` returned `86768f34575e5b587fc9a04a29b313247e7e8882`.
- `git status --short --branch` showed a clean worktree on `inv/ci-intermittents...origin/inv/ci-intermittents`.
- `git diff --stat 86768f34575e5b587fc9a04a29b313247e7e8882..9fd71682b498335c56b375550777814538d3b7b0` touched strictly two test files (152 insertions, 26 deletions):
  1. `core/record_relation_armed_test.go`
  2. `tests/e2e/realtime_frontier_multinode_test.go`
- Zero production files, migrations, credentials, or governance files were modified.
- `git diff --check` produced zero whitespace issues, and `gofmt -l` produced zero formatting diffs on both changed files.
- `agent_certification_gate.is_critical_path` returned `False` for both files, confirming `scope.critical: false`.

## Detailed Review

### 1. `core/record_relation_armed_test.go`

- The four scenarios (`{false, false}`, `{true, false}`, `{false, true}`, `{true, true}`) for `inTx` and `rollback` are preserved unchanged.
- The `rollback == false` path continues to call `f.during(...)` directly with `f.validated(children)`, preserving `f.must(deleteErr)` and the `"rel: "` error check (adding only elapsed duration context `during=%s` to diagnostic messages).
- The `rollback == true` path preserves the exact armed-modifier replay overlap:
  - Registers `reached := f.validated(children)` before starting the writer goroutine.
  - Inside `f.app.RunInTransaction`, executes `txApp.Delete(f.find(target))` to hold the uncommitted delete lock on `target`.
  - Spawns the writer goroutine with buffered `res := make(chan error, 1)` and `finished := make(chan struct{})`, assigning `result = res` before waiting.
  - Waits for `<-reached` (with early exit on `<-finished` returning `errOrphanRollback`, or `t.Fatal` on `orphanTimeout = 30s`).
  - After validation passes, waits up to `50 * time.Millisecond` (or until `finished` closes) before returning `errOrphanRollback`.
  - Calls `writeErr = f.await(result)` outside the transaction so the writer goroutine completes cleanly without leaking or blocking on the buffered channel.
- Cross-checked against `core/record_references.go` and `core/record_references_check.go`:
  - `referencePollMin` is `5 * time.Millisecond`, `referencePollMax` is `100 * time.Millisecond`, `referenceWaitBlocking` is `100 * time.Millisecond`, and `referenceWaitTx` is `1 * time.Second`.
  - The prior `orphanSettle = 300 * time.Millisecond` in `core/record_relation_orphans_test.go` held the uncommitted delete longer than `referenceWaitBlocking` (100ms) and consumed ~30% of the 1s `referenceWaitTx` budget before rolling back. Tightening the post-validation hold to `50 * time.Millisecond` preserves overlap with `pollReferences` while staying under `referenceWaitBlocking` and leaving substantially more headroom within `referenceWaitTx` under CI contention.
- Assertions are unweakened: `f.checkNoOrphans(children)` runs unconditionally on every scenario, `rollback == true` still fails fatally if `writeErr != nil` (now logging `duringElapsed`, `deleteErr`, and stored `rel` IDs), and the stored slice equality check `slices.Equal(ids, want)` runs unconditionally.
- Goroutine safety and channel synchronization are sound; no race condition or silent error masking was found.

### 2. `tests/e2e/realtime_frontier_multinode_test.go`

- Introduces `streamCollector` (`frames`, `diag`, `stop`) and `streamCollectDiag`, while retaining `streamCollect` as a thin wrapper returning `sc.frames, sc.stop`.
- All three tests using `streamCollect` (`TestRealtime_DatabaseInterruptionLosesNoCommittedRow`, `TestRealtime_NodeFailureLosesNoCommittedRow`, `TestRealtime_RecordReadFailureHoldsTheReleaseInsteadOfSkipping`) now call `streamCollectDiag`.
- `streamCollectDiag` strictly improves subscription handling compared to the prior implementation:
  - Cancels `ctx` before `t.Fatal(err)` if the initial GET fails.
  - Uses buffered `connected := make(chan error, 1)` so the reader goroutine cannot block after timeout.
  - Validates `PB_CONNECT` JSON parsing and non-empty `ClientId`, checks `http.NewRequest` and `http.DefaultClient.Do` errors, and verifies `r.StatusCode == http.StatusNoContent` (previously subscribe errors and non-204 statuses were silently ignored).
  - Separates `PB_*` control frames into `pbEvents` (`event:data`) and non-`PB_` data frames into `got`, both guarded by `mu`.
  - Captures `scanner.Err()` (or `"EOF"`) into `streamErr` under `mu` upon loop exit.
  - `diag()` performs a non-blocking check on `finished` (`closed`), locks `mu`, derives `lastCursor` from `got[len(got)-1].id` when non-empty, and returns a defensive copy of `pbEvents`. No lock ordering or deadlock risk exists.
  - `stop()` cancels `ctx` and waits for `<-finished`.
- Failure diagnostic block in `TestRealtime_DatabaseInterruptionLosesNoCommittedRow` (entered only when `journaled > 0`, which is already a guaranteed test failure):
  - Calls `sc.diag()` safely without blocking or interacting with deferred `stop()`.
  - Queries `SELECT id, commit_xid::text AS xid, created::text AS created FROM public._realtime_events WHERE record_id = {:r} LIMIT 1` with bound parameter `{:r}`. Column names and types match `migrations/1761400000_ruxbase_cluster.go` (`id TEXT`, `record_id TEXT`, `created TIMESTAMPTZ`) and `migrations/1762500000_ruxbase_realtime_commit_fence.go` (`commit_xid XID8`); casts are PostgreSQL 17 and 18 compatible.
  - Calls `apis.RealtimeFrontierStats(a)` (verified in `apis/realtime_frontier.go` as a safe read-only atomic snapshot returning `nil` if unavailable).
  - When `lastCursor != ""`, attempts a 3s replay probe via `streamUntil` and appends all collected diagnostics into `t.Fatalf`.
  - Cannot turn a failure into a pass under any execution path.

## Findings

- **A11-PR150-001** (`info`, non-mandatory, status: `open`): Inside the `journaled > 0` failure diagnostic block of `TestRealtime_DatabaseInterruptionLosesNoCommittedRow`, `streamUntil` calls `t.Fatal` on HTTP errors, invalid `PB_CONNECT`, non-204 subscribe status, or `PB_RESYNC_REQUIRED`. If the diagnostic replay probe itself hits any of those conditions, the test still terminates as a failure (no pass masking), but `t.Fatalf` on the following line will not print `streamClosed`, `streamErr`, `pbEvents`, `lastCursor`, `row`, or `frontierStats`.
- **A11-PR150-002** (`info`, non-mandatory, status: `open`): The diagnostic query `_ = a.DB().NewQuery(...).One(&row)` in `TestRealtime_DatabaseInterruptionLosesNoCommittedRow` discards its error, leaving `row` fields blank in the failure message if the query fails. Safe because it runs strictly in the failure diagnostic path immediately before `t.Fatalf`.
- **A11-PR150-003** (`info`, non-mandatory, status: `open`): In `core/record_relation_armed_test.go`, the inline `rollback == true` block uses direct error comparison `err != errOrphanRollback` (whereas `orphanFixture.during` uses `errors.Is(firstErr, errOrphanRollback)`) and omits `f.hasLockWaiter()` polling during the 50ms post-validation wait. Low impact: `RunInTransaction` returns the sentinel directly, `deleteErr` is only diagnostic in `t.Fatalf`, and the wait is capped at 50ms.

No critical, high, medium, or mandatory findings were identified.

## Tests

Independently executed in `/Users/abdullahzaher/ruxbase/.claude/worktrees/inv-ci-intermittents`:

1. `git diff --check 86768f34575e5b587fc9a04a29b313247e7e8882..9fd71682b498335c56b375550777814538d3b7b0` -- **pass** (exit 0, no whitespace issues).
2. `gofmt -l core/record_relation_armed_test.go tests/e2e/realtime_frontier_multinode_test.go` -- **pass** (exit 0, no formatting diffs).
3. `go vet -structtag=false ./core/... ./tests/e2e/...` -- **pass** (exit 0, no diagnostics).
4. `go test -c -o /tmp/pr150-a11-primary/core.test ./core && go test -c -o /tmp/pr150-a11-primary/e2e.test ./tests/e2e` -- **pass** (compile-only verification succeeded; temporary binaries removed).
5. `./scripts/check-sql-patterns.sh` -- **pass** (`no SQLite only SQL found`).
6. Live PostgreSQL 17 and PostgreSQL 18 runtime test execution (`TestRelationArmedModifierReplayDuringDelete`, `TestRealtime_DatabaseInterruptionLosesNoCommittedRow`, `TestRealtime_NodeFailureLosesNoCommittedRow`, `TestRealtime_RecordReadFailureHoldsTheReleaseInsteadOfSkipping`, full CI parity suite) -- **not_run** in this read-only subagent session because live database tests require disposable PostgreSQL instances; previously executed by the implementer and running on GitHub Actions CI for PR #150.

## Limitations

- Live PostgreSQL 17 and PostgreSQL 18 runtime tests were not executed inside this read-only subagent session (no Docker or disposable PostgreSQL databases were started or mutated here); runtime behavior under real PG17/18 contention relies on the implementer's prior disposable-container runs and GitHub Actions CI on PR #150.
- The `streamUntil` diagnostic replay path and `public._realtime_events` diagnostic query inside the `journaled > 0` branch of `TestRealtime_DatabaseInterruptionLosesNoCommittedRow` were verified by code and migration schema inspection rather than forcing a live interruption loss inside this session.
- `core/record_relation_armed_test.go` timing headroom (`50 * time.Millisecond` post-validation hold vs `referenceWaitTx = 1s`) was verified against source constants and control flow rather than live stress runs in this session.

## Verdict

PASS

The candidate diff (`9fd71682b498335c56b375550777814538d3b7b0`, tree `0627b3bd1c1d963af4d7a997e48e63e4df9bf81a`) modifies strictly two non-critical test files with zero production code changes, zero weakened assertions, and zero mandatory findings. The `rollback == true` path in `core/record_relation_armed_test.go` preserves the armed-modifier replay overlap, orphan checks, and result assertions while avoiding excessive hold time against `referenceWaitBlocking` (100ms) and `referenceWaitTx` (1s). The `streamCollectDiag` helper and interruption diagnostics in `tests/e2e/realtime_frontier_multinode_test.go` are concurrency-safe, tighten subscribe error checking, use verified `public._realtime_events` columns with bound parameters, and keep every assertion intact. All offline checks (`git diff --check`, `gofmt`, `go vet`, `go test -c`, and SQL portability check) passed cleanly.
