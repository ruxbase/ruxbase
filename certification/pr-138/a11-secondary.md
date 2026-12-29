# A11 Secondary Independent Security Review — PR #138 (Round 2)

- **PR**: https://github.com/ruxbase/ruxbase/pull/138
- **Role**: secondary (independent adversarial security & correctness reviewer)
- **Round**: 2 (targeted re-review of delta `d5cef173..197636e1` + full PR `dc73b0ad..197636e1`)
- **Reviewer Session ID**: `b4f636a6-77b3-4396-a563-29850226c86b`
- **Model**: Antigravity (exact model ID not exposed to subagent)
- **Implementer Session ID (excluded)**: `c82208b0-e50b-413c-83a0-21f35cea46ff`
- **Base Commit**: `dc73b0ad50c1db7057dae935656c9cd79817bfbd`
- **Previous Candidate Commit**: `d5cef1733f17405882c5c001fad6cadc0aa77d16`
- **Candidate Commit**: `197636e113f39497a3954dab31b511e10289458f`
- **Candidate Tree**: `ea20a2b80b2a46985d75bc3f02da1abc57888154`
- **Worktree (read-only)**: `/Users/abdullahzaher/ruxbase/.claude/worktrees/agent-afa93ff9b28c185d8`
- **Changed Files**:
  - `apis/realtime.go`
  - `apis/realtime_c8r_test.go`
  - `apis/realtime_cluster.go`
  - `apis/realtime_combine.go`
  - `apis/realtime_frontier.go`

## Executive Summary

All Round 1 mandatory and security findings (`SEC-138-001` through `SEC-138-005`)
have been verified resolved in `197636e113f39497a3954dab31b511e10289458f`, with
no new security, fail-open, SQL injection, deadlock, or data-race defects
introduced by the Round 2 delta. Build, `go vet -structtag=false`, SQL
portability check, and targeted `-race` regression suites all passed on both
disposable PostgreSQL 17 and PostgreSQL 18 containers.

### Correction to Round 1 PoC Note

For strict accuracy: during Round 2 trace verification (`debug_via.go`), it was
discovered that the Round 1 scratch script `repro_via.go` omitted
`children.ListRule`, so that script actually failed earlier in
`realtimeCheckRecordAccess` (`BuildExpr` rejecting a guest back-relation filter
against a collection with `ListRule = nil`) rather than inside
`realtimeCommittedContentAccessCheck`. With `children.ListRule` properly set
(`id != ''`), `debug_via.go` confirmed on PG17 that the exact Round 2 fix
(`if realtimeUsesBackRelation(requestInfo, nil)`) invokes
`realtimeSentContentAccess`, checks the CTE access rule and `stored == snapshot`,
and delivers the matching update event to the `_via_` client-filter subscriber.
The underlying Round 1 code-level defect at `apis/realtime_frontier.go:844-853`
was real and is also covered by `TestRealtimeC8RViaBackRelationClientFilter`
(passing with `-race` on PG17 and PG18).

## Findings

### SEC-138-001 (MEDIUM, mandatory, resolved) — Back-relation (`_via_`) client filters skipped `realtimeUsesBackRelation` fallback when `sent == judged`

- **Location**: `apis/realtime_frontier.go:855-857`
- **Resolution**: Added `if realtimeUsesBackRelation(requestInfo, nil) { return realtimeSentContentAccess(app, record, snapshot, requestInfo, rule) }` inside the `sent != "" && judged == sent` branch when `filter != ""`. Passing `nil` for `rule` checks only `requestInfo.Query[search.FilterQueryParam]` for `_via_` (matching the case-sensitive `viaRegex` in `core/record_field_resolver_runner.go:464`).
- **Verification**: Confirmed via `debug_via.go` query trace on PG17 (6 queries: `xmin` snapshot, `CanAccessRecord`, live `_via_` filter check, `realtimeCheckRecordSnapshotAccess` CTE check, two `realtimeRecordSnapshot` re-reads confirming `stored == snapshot`, event delivered) and `TestRealtimeC8RViaBackRelationClientFilter` with `-race` on both PG17 (1.67s) and PG18 (1.69s).

### SEC-138-002 (LOW, non-mandatory, resolved) — Erroring client filters could poison `c.ruleFast` via `c.judge`

- **Location**: `apis/realtime_combine.go:182-190,290-307`
- **Resolution**: `execute(batch)` now returns `err`, and `c.judge(len(batch), time.Since(start))` is only invoked when `batchErr == nil`. Fast SQL evaluation errors (e.g., `22P02`) no longer set `c.ruleFast = true` or expand batch size from `realtimeCombineProbe` (2) to `realtimeCombineSize` (32).
- **Verification**: Inspected code paths including panic unwinding (`defer c.next()`, `defer retake()`, `defer close(waiter.wake)`); verified `TestRealtimeCombinedReadsFailedRuleOfOneSubscriber` and `TestRealtimeCombinedReadsSlowRule` pass with `-race` on PG17 and PG18.

### SEC-138-003 (LOW, non-mandatory, resolved) — `readSnapshots` held `c.budget` slot across 150ms retry sleeps

- **Location**: `apis/realtime_combine.go:575-586`
- **Resolution**: `readSnapshots` now performs a single non-sleeping `realtimeRecordSnapshot(c.app, batch[0].snapCol, batch[0].id)` call, mapping `sql.ErrNoRows` to `("", false, nil)` and returning any other error (including `realtimeMissingRelation`) so callers fall back to `single()` (`realtimeStoredSnapshot`) for full missing/renamed-collection resolution without holding a budget slot across retry sleeps.
- **Verification**: Inspected fail-closed behavior and fallback path; verified `TestRealtimeCombinedReadsConnectionLoss` and `TestRealtimeC8RSnapshotAndFilterCombine` pass with `-race` on PG17 and PG18.

### SEC-138-004 (LOW, non-mandatory, resolved) — `realtimeUpdateClientsAuth` omitted `routine.SafeWrap` on fast path

- **Location**: `apis/realtime.go:442-451`
- **Resolution**: The `len(matching) <= clientsChunkSize` path now runs inside `routine.SafeWrap(func() error { ... })()`, matching the `errgroup` chunk path. Thread safety (`Clients()` snapshot, `DefaultClient.mu.RLock()`, `realtimeAuthMu`) and revocation semantics remain intact.

### SEC-138-005 (LOW, non-mandatory, resolved) — Non-deferred `RowVersionSink` reset, `lastReleaseLagMs` naming, and shutdown timeout count

- **Location**: `apis/realtime_frontier.go:451-457,761-762,839-842,1340`
- **Resolution**: `requestInfo.RowVersionSink = nil` is now executed in a `defer` around `current(...)`; comments on `lastReleaseLagNs` and `RealtimeFrontierStats` accurately state it reports step wall time (`load + prepare + fanout`, not commit-to-release lag); `writeWaitTimeouts` is guarded with a non-blocking `select { case <-f.done: default: ... }` so shutdown does not inflate timeout counts. `realtimeFrontierWriteWait` remains unchanged at `2 * time.Second` with no bypass.

### SEC-138-006 (LOW, non-mandatory, open) — Remaining minor test-robustness items in `apis/realtime_c8r_test.go`

- **Location**: `apis/realtime_c8r_test.go:141,173,203,220`
- **Status**: Substantially improved in Round 2 with the `singleFilterQueries < nClients` assertion (line 203) and the new `TestRealtimeC8RViaBackRelationClientFilter` regression test (lines 220-321). Minor non-blocking items remain: `snaps < nClients` is scheduling-dependent, non-matching clients still sleep a fixed `1500ms` timer, and there are no dedicated unit tests for `findSnapshot` `exists=false`/error fallback, `sent==judged` missing/virtual generated column, `realtimeUpdateClientsAuth` fast-skip/revocation, or `writeWaitTimeouts` incrementing.

## Adversarial Checklist Verification (Round 2)

1. **SQL injection / `PreFragment` / `realtimeRenameParams` / row-count checks**: Unchanged from Round 1; `snapshot` bound as `{:__pb_rt_snapshot}::jsonb`, `realtimeRenameParams` isolates `c<i>_` parameters, `FROM (WITH ... SELECT ...) AS q(v)` verified on PG17 and PG18, `readRules` enforces `len(rows) == len(batch)` and unique index coverage.
2. **`realtimeCheckRecordAccess:2202-2216` with `RuleQueryRunner`**: Unchanged and safe; `sql.ErrNoRows` -> `(false, nil)`, evaluation errors and DB errors fall back to `single()` preserving error classification.
3. **`realtimeCommittedContentAccessCheck` equivalence**: Now preserves `_via_` client-filter fallback via `realtimeUsesBackRelation(requestInfo, nil)`, `RowVersionSink` reset is deferred, missing/unreadable columns fail closed identically to `realtimeCheckRecordSnapshotAccess`, superusers bypass via `realtimeAllowsAnyContent`, and tenant-scoped public rules fall through via `judged == ""`.
4. **`findSnapshot` slot accounting & error handling**: Group key collision-free; `statements()` keeps 1 slot reserved for waiters; `readSnapshots` never sleeps while holding a `c.budget` slot; `sql.ErrNoRows` maps to `exists=false`; all other errors (including missing/renamed table) fall back fail-closed to `realtimeStoredSnapshot`; `attempt > 1` skips combining.
5. **`realtimeUpdateClientsAuth` fast-skip**: `routine.SafeWrap` restored on inline path; revocation preserved for every matching client.
6. **`realtimeFrontier.publish()` / `RealtimeFrontierStats`**: `realtimeFrontierWriteWait` unchanged (`2s`); no bypass; `writeWaitTimeouts` guarded against `<-f.done`; atomic stats race-free.

## Tests

All commands were executed against the exact candidate worktree (`197636e113f39497a3954dab31b511e10289458f`) using fresh isolated disposable PostgreSQL 17 and 18 containers (`pgvector/pgvector:0.8.7-pg17-trixie` and `pgvector/pgvector:0.8.7-pg18-trixie`) initialized with `scripts/ci-db-setup.sql` (non-superuser `ruxbase_app` role) and removed after execution:

- `go build ./...` — **PASS**
- `go vet -structtag=false ./...` — **PASS**
- `./scripts/check-sql-patterns.sh` — **PASS** (`no SQLite only SQL found`)
- PG17 `go test -v -race -count=1 ./apis -run 'TestRealtimeC8R|TestRealtimeCommittedContentAccessFollowsTheSentContent|TestRealtimeCombinedReadsFailedRuleOfOneSubscriber|TestRealtimeCombinedReadsConnectionLoss|TestRealtimeCombinedReadsSurvivePanics|TestRealtimeCombinedReadsSlowRule|TestRealtimeCombinedReadsDeliverAsSingleReads|TestRealtimeEventsWithBackRelationRule|TestRealtimeSubscribe_DeterministicTOCTOUAndConcurrency'` — **PASS** (174.323s)
- PG18 same `-race` test command — **PASS** (173.165s)
- PG17 `go run .../scratch/debug_via.go` (with `children.ListRule = "id != ''"`, `docs.ListRule = "note != 'secret'"`, guest `_via_` client filter) — **PASS** (verified exact 6-query fallback trace and event delivery)

## Limitations

- Full `make test-accept`, full `apis` package suite, `tests/e2e/...`, and SDK compatibility suite were not executed.
- `debug_via.go` query-trace check was run against PG17 only; `TestRealtimeC8RViaBackRelationClientFilter` passed with `-race` on both PG17 and PG18.
- Exact underlying model identifier is not exposed inside the subagent runtime context; `agent.model` records this honestly.
- Local artifacts were written to `/Users/abdullahzaher/Downloads/Ruxbase-PR138-a11/` because the reviewer operated strictly read-only on the repository worktree.
- Note on metadata schema: `scripts/agent_certification_gate.py` accepts `VERDICTS = {"PASS", "REQUEST_CHANGES", "HOLD"}` (so `secondary-meta.json` uses `"verdict": "PASS"`, not `"APPROVE"`).

## Verdict

PASS

All Round 1 mandatory and security findings (SEC-138-001 through SEC-138-005) are resolved and verified on candidate 197636e113f39497a3954dab31b511e10289458f (tree ea20a2b80b2a46985d75bc3f02da1abc57888154) with zero regressions across PG17 and PG18 -race test runs. Only low, non-mandatory test-robustness suggestions remain (SEC-138-006).
