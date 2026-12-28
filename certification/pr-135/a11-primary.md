# A11 Primary Certification Report (Round 2) — Ruxbase PR #135

## Scope

- **Repository:** `ruxbase/ruxbase`
- **Pull request:** `#135` (`perf/realtime-combined-reads`)
- **Candidate commit:** `37683cdb9f69c8d4d576a0b2d50c29e45046ad4a`
- **Candidate tree:** `982c57222bccb445af68bf23c9ee332f20bd1b27`
- **Merge base:** `f98ce79d3bb6306dbf4a827b1973bac250ea5456`
- **Prior Round 1 commit:** `4e4b3d5ba0ac8ab9bad6f8fafeed11ded01a6484`
- **Critical scope:** `true` (touches realtime authorization, auth/membership refresh and recheck concurrency, `RequestInfo.RuleQueryRunner`, and `docs/contracts/reference.json`).
- **Role:** `primary` (Round 2 delta re-review of `37683cdb` on top of the full Round 1 primary review of all 18 changed files).
- **Agent provenance:** A11 / `Gemini Helium (High)` / session `a11-135-primary-agy-e1d834b2` / invoked `2026-12-28T21:47:30Z`.
- **Mode:** strictly read-only on `/Users/abdullahzaher/ruxbase/.claude/worktrees/agent-afa93ff9b28c185d8`; did not participate in implementation (`implementer_session_ids: ["c82208b0-e50b-413c-83a0-21f35cea46ff"]`); did not read any secondary review.

All 18 changed files in `f98ce79d3bb6306dbf4a827b1973bac250ea5456..37683cdb9f69c8d4d576a0b2d50c29e45046ad4a` were inspected (15 unchanged from Round 1 full review, 3 modified in delta commit `37683cdb`):

- `CHANGELOG.md`
- `apis/export_test.go`
- `apis/realtime.go`
- `apis/realtime_combine.go` (delta inspected in `37683cdb`)
- `apis/realtime_combine_complete_test.go`
- `apis/realtime_combine_delivery_test.go`
- `apis/realtime_combine_differential_test.go`
- `apis/realtime_combine_fanout_internal_test.go`
- `apis/realtime_combine_fixture_test.go` (delta inspected in `37683cdb`)
- `apis/realtime_combine_internal_test.go`
- `core/event_request.go`
- `core/record_query.go`
- `core/request_info_runner_test.go`
- `docs/REALTIME.md`
- `docs/contracts/reference.json` (delta inspected in `37683cdb`)
- `ruxbase.go`
- `ruxbase_realtime_reads_test.go`
- `tests/app.go`

## Delta Review (`4e4b3d5b..37683cdb`)

Commit `37683cdb9f69c8d4d576a0b2d50c29e45046ad4a` modifies 3 files (5 insertions, 5 deletions):

1. **`apis/realtime_combine.go` (`do()`):** Replaced `for { if !c.join(r) { break } ... }` with `for c.join(r) { ... }` (staticcheck QF1006 cleanup). Strictly semantically equivalent; deadlock freedom, panic safety, slot accounting, and memory-model happens-before guarantees remain intact.
2. **`apis/realtime_combine_fixture_test.go` (`combineWorld.user()`):** Added deterministic unique username assignment:
   ```go
   if w.users.Fields.GetByName("username") != nil {
       u.Set("username", u.Id)
   }
   ```
   Because `u.Id` is `fmt.Sprintf("cmbuser%08d", i)` and `u.Load(values)` still runs afterward, random username collisions are eliminated while preserving caller overrides.
3. **`docs/contracts/reference.json`:** Updated `"docs/REALTIME.md"` from `"aa6bd3cc86a455743c1f2e123548971b44f5f8fd"` to `"5a9f44f0bad098f1f09fcc3da432e1f1514dc96c"`. All 57 evidence blob hashes now match `HEAD`.

### Round 1 Baseline Summary

In Round 1 (`4e4b3d5b`), all 18 files were audited in full for deadlock freedom, panic safety, slot accounting, race freedom, boundedness (`realtimeCombineStatements = 2`, `1` for pool `<= 5`, `realtimeCombineSize = 32`, `realtimeCombineProbe = 2`, `realtimeFanOutClients = 64`, `realtimeCombineAge = 50ms`), completeness guards in `readAuth` and `readRules`, slow-rule probing/fallback, and documentation accuracy (`docs/REALTIME.md`, `CHANGELOG.md`, `apis/realtime_combine.go` header). Round 1 flagged `P135-01` (stale `reference.json` hash) as the sole mandatory issue and `P135-02` (random username collision flake) as a low non-mandatory fixture issue. Both are verified resolved in `37683cdb`.

## Findings

### P135-01 — `high` (mandatory, resolved): Stale `docs/REALTIME.md` hash in `docs/contracts/reference.json`

- **Resolution:** Commit `37683cdb` updated `"docs/REALTIME.md"` in `docs/contracts/reference.json` to `"5a9f44f0bad098f1f09fcc3da432e1f1514dc96c"`. Verified with `website/scripts/export-references.mjs` (`verifyReferenceInputs()` succeeded) and by comparing all 57 evidence entries against `git rev-parse HEAD:<path>` (`0` mismatches).

### P135-02 — `low` (non-mandatory, resolved): Random username collision flakiness in `combineWorld.user`

- **Resolution:** Commit `37683cdb` sets `username` deterministically to `u.Id` (`cmbuser%08d`) when the `username` field exists. Verified with `TestRealtimeCombinedReadsSlowRule` passing on PG18 (`2 combined, 57 single`).

### P135-03 — `info` (non-mandatory, open): `readAuth` completeness check relies on PK uniqueness rather than explicit bijection

- Unchanged non-blocking observation: `readAuth` checks exact row count (`len(records) == len(batch)`) and relies on PostgreSQL PK uniqueness on `collection.id`, whereas `readRules` additionally checks explicit index bijection via `seen[i]`.

### P135-04 — `info` (non-mandatory, open): `judge()` can set `ruleFast = true` after `ruleSlow = true`

- Unchanged non-blocking observation: if an already-in-flight probe batch completes fast after another batch set `c.ruleSlow = true`, `c.ruleFast` is also set `true`. `join()` always checks `c.ruleSlow` first, so behavior is unaffected.

### P135-05 — `info` (non-mandatory, open): Test name `TestRealtimeCombinedReadsMidStream` not present in candidate

- Unchanged note: the corresponding completeness tests are `TestRealtimeCombinedReadsRuleFailureAfterRows` and `TestRealtimeCombinedReadsResultCutShort`, both of which passed on PG17 and PG18 in Round 1 and are unchanged in `37683cdb`.

## Tests

### Executed on Round 2 candidate `37683cdb9f69c8d4d576a0b2d50c29e45046ad4a`

- `node -e "import('./website/scripts/export-references.mjs').then(m => m.verifyReferenceInputs()).then(() => console.log('VERIFY_REFERENCE_INPUTS: OK'))"` — **pass**
- Python verification of all 57 `evidence` blob hashes in `docs/contracts/reference.json` against `git rev-parse HEAD:<path>` — **pass** (`57 checked, 0 mismatches`)
- `go vet -structtag=false ./apis/... ./core/...` — **pass**
- `go test -race -count=1 ./apis -run 'TestRealtimeCombiner|TestRealtimeRenameParams|TestRealtimeFanOutOfBatchPerClient|TestRealtimeCombinedAccessResetsTheRunner'` — **pass** (`2.878s`)
- PG18 (`rux-r03-pg18:55438`, disposable non-superuser role `ruxbase_b11p`, dropped on exit): `go test -v -count=1 ./apis -run TestRealtimeCombinedReadsSlowRule` — **pass** (`5.92s`, `2 combined, 57 single`)
- Cleanup check: verified `ruxbase_b11p` role and all its databases removed on PG18 and worktree `git status --short` is empty.

### Prior Round 1 tests on `4e4b3d5b` (unchanged logic files)

- PG17 (`rux-r03-pg17:55437`, `ruxbase_b11p`): all 10 `TestRealtimeCombinedReads*` tests (`RuleFailureAfterRows`, `ResultCutShort`, `RecordPerStream`, `SlowRule`, `RevokedBeforeQueueing`, `OfBatches`, `SurvivePanics`, `FailedRuleOfOneSubscriber`, `ConnectionLoss`, `StatementCounts/{1,24,100}`) and `TestPocketBaseReadsRecordsAsBaseApp` passed.
- PG18 (`rux-r03-pg18:55438`, `ruxbase_b11p`): 9/10 `TestRealtimeCombinedReads*` tests plus `TestPocketBaseReadsRecordsAsBaseApp` passed on first run; `SlowRule` passed on re-run and again on `37683cdb`.
- `go test -count=1 ./core -run TestRequestInfoRuleQueryRunnerIsNotCarried` passed.

## Limitations

- Full PG17/PG18 matrix for all 10 `TestRealtimeCombinedReads*` tests was executed on Round 1 commit `4e4b3d5b`; on Round 2 commit `37683cdb`, the delta touched only the semantically equivalent `for c.join(r)` loop in `apis/realtime_combine.go`, `combineWorld.user` in `apis/realtime_combine_fixture_test.go`, and `docs/contracts/reference.json`, so Round 2 ran `verifyReferenceInputs()`, all 57 blob hash checks, `go vet`, the `-race` combiner/fan-out suite, and PG18 `TestRealtimeCombinedReadsSlowRule`.
- Differential test `TestRealtimeCombinedReadsDeliverAsSingleReads`, `make test-accept`, `make lint`, SDK compatibility tests, and full Astro website build were not executed in this primary certification run.
- No secondary review was read; independent secondary certification is required for `critical: true` scope.

## Verdict

PASS

Both `P135-01` and `P135-02` are verified resolved in `37683cdb9f69c8d4d576a0b2d50c29e45046ad4a`, the QF1006 cleanup in `apis/realtime_combine.go` is semantically equivalent, all 57 evidence hashes match `HEAD`, and all Round 2 verification checks completed cleanly.
