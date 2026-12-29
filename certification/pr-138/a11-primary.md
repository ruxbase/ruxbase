# A11 Primary Certification Report — Ruxbase PR #138 (Round 2)

- **Role:** `primary` (security, authorization correctness, concurrency, pool lifecycle, and realtime delivery semantics)
- **Certifying Agent:** `A11`
- **Model:** `Antigravity (Google DeepMind; exact model variant not exposed to runtime)`
- **Session ID:** `2e42f4df-e9ae-496c-886d-61be7ca80bbf`
- **Invoked At (UTC):** `2026-12-29T13:53:54Z`
- **Pull Request:** `#138` (`https://github.com/ruxbase/ruxbase/pull/138`, branch `perf/c8r-realtime-remediation`)
- **Candidate Commit:** `197636e113f39497a3954dab31b511e10289458f`
- **Candidate Tree:** `ea20a2b80b2a46985d75bc3f02da1abc57888154`
- **Merge Base:** `dc73b0ad50c1db7057dae935656c9cd79817bfbd`
- **Prior Candidate:** Round 1 `d5cef1733f17405882c5c001fad6cadc0aa77d16` (REQUEST_CHANGES — `PRI-138-001`)
- **Scope Critical:** `true` (modifies realtime authorization, session revocation, rule/filter combining, and snapshot access checks)
- **Independence:** Strictly read-only on `/Users/abdullahzaher/ruxbase/.claude/worktrees/agent-afa93ff9b28c185d8`; did not participate in implementation; excluded implementer session ID: `c82208b0-e50b-413c-83a0-21f35cea46ff`.

## Scope and Changed Files

`git diff --stat dc73b0ad50c1db7057dae935656c9cd79817bfbd..197636e113f39497a3954dab31b511e10289458f` covers 5 changed files (all inspected in full across Rounds 1–2):

1. `apis/realtime.go` (modified in Round 2: `routine.SafeWrap` restored on inline path; comment tightened)
2. `apis/realtime_c8r_test.go` (modified in Round 2: `singleFilterQueries` assertion and `TestRealtimeC8RViaBackRelationClientFilter` added)
3. `apis/realtime_cluster.go` (unchanged from Round 1)
4. `apis/realtime_combine.go` (modified in Round 2: `execute` returns `error`, `judge` gated on `batchErr == nil`, `readSnapshots` uses single non-sleeping `realtimeRecordSnapshot`)
5. `apis/realtime_frontier.go` (modified in Round 2: `realtimeUsesBackRelation(requestInfo, nil)` fallback, deferred `requestInfo.RowVersionSink = nil`, `writeWaitTimeouts` excludes `<-f.done`, `lastReleaseLagMs` doc clarified)

Round 2 delta (`git diff --stat d5cef1733f17405882c5c001fad6cadc0aa77d16..197636e113f39497a3954dab31b511e10289458f`): 4 files changed, 146 insertions(+), 18 deletions(-).

## Round 2 Delta Verification

1. **`PRI-138-001` (`apis/realtime_frontier.go:836-862`):** Resolved. Inside `if sent != "" && judged == sent`, when `filter != ""`, `if realtimeUsesBackRelation(requestInfo, nil)` now delegates directly to `realtimeSentContentAccess(app, record, snapshot, requestInfo, rule)`, restoring the exact pre-PR #138 recovery for `_via_` back-relations in client filters (including nested back-relations; `viaRegex` in `core/record_field_resolver_runner.go:464` is case-sensitive lowercase `_via_`). In addition, `requestInfo.RowVersionSink = nil` is now guaranteed via `defer` even if `current()` panics.
2. **`PRI-138-002` (`apis/realtime.go:426-451`):** Resolved. The inline `len(matching) <= clientsChunkSize` path is now wrapped in `routine.SafeWrap`, matching the chunked goroutine path and pre-PR behavior. The comment accurately describes matching the updated auth record by same id and collection.
3. **`PRI-138-003` (`apis/realtime_combine.go:182-190, 290-307`):** Mitigated for failed batches. `execute(batch)` now returns `err`, and `c.judge(len(batch), time.Since(start))` is skipped when `batchErr != nil` so fast failures cannot falsely set `ruleFast` or trip `ruleSlow`. A *successful* slow CTE snapshot filter batch can still share `realtimeRuleGroup` with `CanAccessRecord` and trip `c.ruleSlow` for that event (performance heuristic only, non-blocking).
4. **Non-sleeping `readSnapshots` (`apis/realtime_combine.go:575-586`):** Clean. Uses a single `realtimeRecordSnapshot(c.app, batch[0].snapCol, batch[0].id)` call so the leader never holds a budget slot across 150ms retry sleeps. `sql.ErrNoRows` maps to `snapshot="", exists=false, err=nil`. Any other error (including `42P01` dropped table) returns `err` without marking `r.answered`, so callers fall back to `single()` -> `realtimeStoredSnapshot`, which still handles `realtimeMissingRelation(err)`.
5. **`PRI-138-004` (`apis/realtime_frontier.go:451-456, 761, 1340`):** Resolved. `publish` checks `select { case <-f.done: default: f.stats.writeWaitTimeouts.Add(1) }` so shutdowns are not counted as timeouts. Comments on `step()` and `RealtimeFrontierStats` accurately define `lastReleaseLagMs` as the most recent step's `load + prepare + fanout` wall time.
6. **`PRI-138-005` (`apis/realtime_c8r_test.go:203-205, 216-322`):** Substantially addressed. `singleFilterQueries.Load() >= nClients` is now asserted, and `TestRealtimeC8RViaBackRelationClientFilter` adds a direct regression test for a non-superuser client using `c8r_br_children_via_parent.tag='match'` with a non-empty access rule alongside a control subscriber. Remaining unit tests for `realtimeUpdateClientsAuth` fast-skip, `findSnapshot` missing-row/error fallback, and `sent == judged` missing/virtual columns are noted as non-blocking info follow-ups.

## Tests Executed

| Command | Environment | Outcome | Summary |
| --- | --- | --- | --- |
| `go build ./...` | Local Go toolchain | `pass` | Clean exit 0 on `197636e113f39497a3954dab31b511e10289458f`. |
| `go vet -structtag=false ./apis/... ./core/...` | Local Go toolchain | `pass` | Clean exit 0. |
| `./scripts/check-sql-patterns.sh` | Local shell | `pass` | Output: `no SQLite only SQL found`. |
| `go test -race -count=1 ./apis -run "TestRealtimeSentContentAccessReturnsTheRereadFailure\|TestRealtimeDryCache\|TestRealtimeExpiry\|TestRealtimeRuleBounds\|TestRealtimeWriteDeadline\|TestRealtimeRetentionInternal"` | Local Go toolchain (`-race`) | `pass` | `ok github.com/AbdullahZaher/ruxbase/apis 1.689s`. |
| `docker exec rux-r03-pg17/pg18 psql` (`FROM (WITH ... SELECT ...) AS q(v)` inside `UNION ALL`) | PG 17 and PG 18 (Round 1; `realtime_cluster.go` unchanged) | `pass` | Both returned expected 2 rows (`0:1`, `1`). |
| `go test -race ./apis` (PG 17 & PG 18) | Running `rux-r03-pg17` / `rux-r03-pg18` | `not_run` | Not independently executed by this subagent due to `SQLSTATE 28P01` credential mismatch with public CI password (caller reports `-race` pass on PG 17 in `21.493s` and PG 18 in `21.540s`; not relied on as independently executed evidence). |

## Findings

- **PRI-138-001 (`high`, mandatory, `resolved`):** Fixed in `197636e1` by delegating `_via_` client filters in `realtimeCommittedContentAccessCheck` (`apis/realtime_frontier.go:855-857`) back to `realtimeSentContentAccess`, deferring `requestInfo.RowVersionSink = nil`, and adding `TestRealtimeC8RViaBackRelationClientFilter` (`apis/realtime_c8r_test.go:220-322`).
- **PRI-138-002 (`low`, non-mandatory, `resolved`):** Fixed in `197636e1` by wrapping the inline `realtimeUpdateClientsAuth` path in `routine.SafeWrap` and updating the comment (`apis/realtime.go:426-451`).
- **PRI-138-003 (`low`, non-mandatory, `open`):** `execute(batch)` error gating (`apis/realtime_combine.go:182-190`) prevents failed batches from affecting `c.judge`. Residual non-blocking note: a *successful* slow `jsonb_populate_record` CTE snapshot filter batch still shares `realtimeRuleGroup` with `CanAccessRecord` and can disable combining for the event (performance heuristic only).
- **PRI-138-004 (`info`, non-mandatory, `resolved`):** Fixed in `197636e1` (`writeWaitTimeouts` skips `<-f.done`; `lastReleaseLagMs` doc clarified).
- **PRI-138-005 (`info`, non-mandatory, `open`):** `singleFilterQueries` assertion and `TestRealtimeC8RViaBackRelationClientFilter` are now in place; `realtimeUpdateClientsAuth` fast-skip, `findSnapshot` missing-row/error fallback, and `sent == judged` missing/virtual-column cases remain unexercised by dedicated tests in `apis/realtime_c8r_test.go`.

## Limitations

- Database-backed Go integration tests could not be independently executed by this subagent against `rux-r03-pg17`/`rux-r03-pg18` due to credential mismatch (`SQLSTATE 28P01` using public CI password); did not inspect secrets or alter shared container roles. Caller-reported `-race` PG 17/18 passes are recorded as context only, not as independently executed tests.
- Did not run `make test-accept`, E2E cluster/realtime suites, SDK compatibility suite, or `golangci-lint`.
- Exact underlying model variant string is not exposed in runtime metadata; agent provenance records this truthfully without guessing.
- `scope.critical` is `true`; an independent `secondary` A11 certification record is also required for commit `197636e113f39497a3954dab31b511e10289458f`.

## Verdict

PASS
