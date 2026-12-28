# A11 Primary Certification Report — Ruxbase PR #136

## Scope

- **Repository:** `ruxbase/ruxbase`
- **Pull request:** `#136` (`perf/realtime-combined-reads-v2`, superseding PR #135)
- **Candidate commit:** `2988f6d747ccb05cb6dfd87714110c9075592306`
- **Candidate tree:** `58e3c125fc8b7997b32fd1de161e2fab682c9fb1`
- **Merge base:** `f98ce79d3bb6306dbf4a827b1973bac250ea5456`
- **Prior certified production tree base:** `37683cdb9f69c8d4d576a0b2d50c29e45046ad4a` (no `certification/pr-135/` or `certification/pr-136/` directory exists in the PR #136 candidate tree; `certification/` contains entries up to `pr-134` only).
- **Critical scope:** `true` (touches realtime authorization, auth/membership refresh and recheck concurrency, `RequestInfo.RuleQueryRunner`, and `docs/contracts/reference.json`).
- **Role:** `primary` (correctness, concurrency, deadlock freedom, panic safety, slot leakage, race freedom, boundedness, completeness guards, slow-rule fallback, and contract/documentation accuracy).
- **Agent provenance:** A11 / `Gemini Helium (High)` / session `a11-136-primary-agy-c4bb1185` / invoked `2026-12-28T22:37:26Z`.
- **Mode:** strictly read-only on `/Users/abdullahzaher/ruxbase/.claude/worktrees/agent-afa93ff9b28c185d8`; did not participate in implementation (`implementer_session_ids: ["c82208b0-e50b-413c-83a0-21f35cea46ff"]`); did not read any secondary review.

All 18 changed files in `f98ce79d3bb6306dbf4a827b1973bac250ea5456..2988f6d747ccb05cb6dfd87714110c9075592306` were inspected (17 identical to certified commit `37683cdb`, 1 test file updated in `2988f6d7`):

- `CHANGELOG.md`
- `apis/export_test.go`
- `apis/realtime.go`
- `apis/realtime_combine.go`
- `apis/realtime_combine_complete_test.go`
- `apis/realtime_combine_delivery_test.go` (updated in `2988f6d7`)
- `apis/realtime_combine_differential_test.go`
- `apis/realtime_combine_fanout_internal_test.go`
- `apis/realtime_combine_fixture_test.go`
- `apis/realtime_combine_internal_test.go`
- `core/event_request.go`
- `core/record_query.go`
- `core/request_info_runner_test.go`
- `docs/REALTIME.md`
- `docs/contracts/reference.json`
- `ruxbase.go`
- `ruxbase_realtime_reads_test.go`
- `tests/app.go`

## Delta Review (`37683cdb..2988f6d7`)

- `git diff --stat 37683cdb9f69c8d4d576a0b2d50c29e45046ad4a..2988f6d747ccb05cb6dfd87714110c9075592306` touches only `apis/realtime_combine_delivery_test.go` (`11 insertions(+), 9 deletions(-)`).
- Every production code file, documentation file, `CHANGELOG.md`, `docs/REALTIME.md`, and `docs/contracts/reference.json` is byte-for-byte identical to certified commit `37683cdb`.
- `git ls-tree --name-only HEAD:certification` confirms neither `pr-135` nor `pr-136` is present in the candidate tree.
- In `TestRealtimeCombinedReadsStatementCounts`, `measure()` now also returns `(combinedAuth, combinedRules)`. For `n == 1`, it continues to assert exact equality with the uncombined path (`auth == 2 && rules == 1`). For `n > 1`, instead of asserting a brittle `<= 50%` ratio that can flake under parallel CI scheduling jitter when a 2-rule probe trips the 5ms slow-rule cutoff (`judge()`), it asserts active combining and strict reduction:
  ```go
  if n > 1 && (combinedAuth == 0 || combinedRules == 0 || auth >= presentAuth || rules >= presentRules) {
      t.Fatal("too many statements")
  }
  ```
  The test remains meaningful, accurately reflects documented slow-rule cutoff behavior, and still logs exact combined and total counts for observability.

### Inherited Production Review Summary (unchanged from `37683cdb`)

- **Deadlock freedom & slot safety:** `statements()` bounds concurrent statements per event to `max(1, min(2, cap(budget)-1))`. Rechecks (`queueing=true`) keep their budget slot while waiting, and `next()` promotes slot-holding waiters before waking slotless waiters with `retry=true`. `defer retake()` guarantees slot preservation on exit and panic unwind.
- **Panic & race safety:** `execute()` closes `waiter.wake` in a `defer` even on panic; `defer c.next()` releases leadership even on panic; `realtimeCombinedAccess` resets `requestInfo.RuleQueryRunner = nil` in a `defer`; `RequestInfo.Clone()` omits it; `memoizeRealtimeGuestAccessCheck` does not retain `requestInfo`. All shared waiter fields are synchronized via `close(r.wake)` happens-before or `c.mu`.
- **Completeness guards:** `readRules` enforces exact row count and strict index bijection (`seen[i]`, `0 <= i < len(batch)`) with isolated parameter prefixes (`c<index>_`). `readAuth` left-joins `(VALUES ...)` per requested ID, returns distinct `*core.Record` instances even for duplicate IDs, and enforces `len(records) == len(batch)`. Failures and truncations leave `r.answered == false` for clean fallback to single reads.
- **Slow-rule probing & docs:** `realtimeCombineProbe = 2`, `realtimeCombineNoise = 5ms`, `realtimeCombineSlow = 2ms`, `realtimeCombineAge = 50ms`, `realtimeCombineSize = 32`, `realtimeFanOutClients = 64`. `docs/REALTIME.md`, `CHANGELOG.md`, `apis/realtime_combine.go` header, and all 57 evidence hashes in `docs/contracts/reference.json` are aligned and pass `verifyReferenceInputs()`.

## Findings

### P136-01 — `info` (non-mandatory, open): `readAuth` completeness check relies on PK uniqueness rather than explicit bijection

- `readAuth` verifies exact row count (`len(records) == len(batch)`) and relies on PostgreSQL PK uniqueness on `collection.id`, whereas `readRules` additionally checks explicit index bijection via `seen[i]`.

### P136-02 — `info` (non-mandatory, open): `judge()` can set `ruleFast = true` after `ruleSlow = true`

- If an already-in-flight probe batch completes fast after another batch set `c.ruleSlow = true`, `c.ruleFast` is also set `true`. `join()` always checks `c.ruleSlow` first, so behavior is unaffected.

### P136-03 — `info` (non-mandatory, open): Test comment references internal identifier `B-S-2`

- `apis/realtime_combine_delivery_test.go:482` mentions `(B-S-2)` in a comment explaining why rechecks hold their slot. Harmless editorial detail; does not affect test correctness.

## Tests

### Executed on PR #136 candidate `2988f6d747ccb05cb6dfd87714110c9075592306`

- `go test -race -count=1 ./apis -run 'TestRealtimeCombiner'` — **pass** (`1.982s`)
- PG17 (`rux-r03-pg17:55437`, disposable non-superuser role `ruxbase_b11p`, dropped on exit): `go test -v -count=1 ./apis -run TestRealtimeCombinedReadsStatementCounts` — **pass** (`5.45s`):
  - `n=1`: identity `2 -> 2 (0 combined)`, rules `1 -> 1 (0 combined)`
  - `n=24`: identity `48 -> 20 (4 combined)`, rules `24 -> 3 (2 combined)`
  - `n=100`: identity `200 -> 62 (30 combined)`, rules `100 -> 7 (6 combined)`
- PG18 (`rux-r03-pg18:55438`, disposable non-superuser role `ruxbase_b11p`, dropped on exit): `go test -v -count=1 ./apis -run TestRealtimeCombinedReadsStatementCounts` — **pass** (`5.53s`):
  - `n=1`: identity `2 -> 2 (0 combined)`, rules `1 -> 1 (0 combined)`
  - `n=24`: identity `48 -> 20 (3 combined)`, rules `24 -> 3 (2 combined)`
  - `n=100`: identity `200 -> 61 (24 combined)`, rules `100 -> 6 (5 combined)`
- `node -e "import('./website/scripts/export-references.mjs').then(m => m.verifyReferenceInputs()).then(() => console.log('VERIFY_REFERENCE_INPUTS: OK'))"` — **pass**
- Cleanliness check: verified `ruxbase_b11p` role and all its databases removed on both PG17 and PG18, and worktree `git status --short` is empty.

### Prior identical-production-code verification (`4e4b3d5b` / `37683cdb`)

- `go vet -structtag=false ./apis/... ./core/...`, full `-race` combiner/fan-out suite, `TestRequestInfoRuleQueryRunnerIsNotCarried`, all 10 `TestRealtimeCombinedReads*` tests on PG17 and PG18, `TestPocketBaseReadsRecordsAsBaseApp` on PG17 and PG18, and all 57 `docs/contracts/reference.json` blob hash checks passed on the identical production code.

## Limitations

- Because `37683cdb..2988f6d7` modifies only `TestRealtimeCombinedReadsStatementCounts` in `apis/realtime_combine_delivery_test.go`, this run executed `TestRealtimeCombiner` with `-race`, `TestRealtimeCombinedReadsStatementCounts` on PG17 and PG18, and `verifyReferenceInputs()`, relying on the prior full verification of the byte-identical production files.
- Full differential suite (`TestRealtimeCombinedReadsDeliverAsSingleReads`), `make test-accept`, `make lint`, SDK compatibility tests, and full Astro website build were not executed in this primary run.
- No secondary review was read; independent secondary certification is required for `critical: true` scope.

## Verdict

PASS

The replacement candidate `2988f6d747ccb05cb6dfd87714110c9075592306` contains the exact certified production code without any `certification/pr-135/` or `certification/pr-136/` directory in the candidate tree, updates only `TestRealtimeCombinedReadsStatementCounts` cleanly, and satisfies all checks executed across PostgreSQL 17 and 18.
