# A11 Secondary Certification Report — Ruxbase PR #136

- **Role:** `secondary` (security, per-subscriber authorization, freshness, revocation, tenant isolation, hidden-field visibility, expand/enrich isolation, delete/replay safety)
- **Repository:** `ruxbase/ruxbase`
- **Pull Request:** `#136` (replacement PR superseding PR `#135`, rebuilt cleanly without `certification/pr-135/` in the candidate tree)
- **Candidate Commit:** `2988f6d747ccb05cb6dfd87714110c9075592306`
- **Candidate Tree:** `58e3c125fc8b7997b32fd1de161e2fab682c9fb1`
- **Merge Base:** `f98ce79d3bb6306dbf4a827b1973bac250ea5456`
- **Agent:** `A11` / `Gemini Helium (High)`
- **Session ID:** `a11-136-secondary-agy-b25d9e13`
- **Invoked At:** `2026-12-28T22:37:30Z`
- **Independence:** Strictly read-only assessment on `/Users/abdullahzaher/ruxbase/.claude/worktrees/agent-afa93ff9b28c185d8`. Did not participate in implementation, did not read the primary review, and made no edits to any git worktree.

## Scope

Critical scope (`scope.critical = true`) covering all 18 files changed between merge base `f98ce79d3bb6306dbf4a827b1973bac250ea5456` and candidate commit `2988f6d747ccb05cb6dfd87714110c9075592306` (tree `58e3c125fc8b7997b32fd1de161e2fab682c9fb1`). Verified via `git ls-tree --name-only HEAD certification/` that neither `certification/pr-135/` nor `certification/pr-136/` exists in the candidate tree.

1. `CHANGELOG.md`
2. `apis/export_test.go`
3. `apis/realtime.go`
4. `apis/realtime_combine.go`
5. `apis/realtime_combine_complete_test.go`
6. `apis/realtime_combine_delivery_test.go`
7. `apis/realtime_combine_differential_test.go`
8. `apis/realtime_combine_fanout_internal_test.go`
9. `apis/realtime_combine_fixture_test.go`
10. `apis/realtime_combine_internal_test.go`
11. `core/event_request.go`
12. `core/record_query.go`
13. `core/request_info_runner_test.go`
14. `docs/REALTIME.md`
15. `docs/contracts/reference.json`
16. `ruxbase.go`
17. `ruxbase_realtime_reads_test.go`
18. `tests/app.go`

### Delta vs PR #135 Round 2 (`37683cdb..2988f6d7`)

`git diff 37683cdb9f69c8d4d576a0b2d50c29e45046ad4a..2988f6d747ccb05cb6dfd87714110c9075592306 --stat` confirms exactly 1 file changed (`apis/realtime_combine_delivery_test.go`, `11 insertions(+), 9 deletions(-)`). All production code, documentation, and `docs/contracts/reference.json` are byte-identical to `37683cdb`.

- In `TestRealtimeCombinedReadsStatementCounts`, `measure` now returns `(totalAuth, totalRules, combinedAuth, combinedRules)`.
- Single-subscriber non-combining check (`n == 1 && (auth != 2 || rules != 1)`) is preserved unchanged.
- Multi-subscriber assertion changed from `auth > presentAuth/2 || rules > presentRules/2` to `combinedAuth == 0 || combinedRules == 0 || auth >= presentAuth || rules >= presentRules`, avoiding brittle flakes when parallel CI jitter trips the documented 5 ms slow-rule cutoff while still requiring active combining and strict statement reduction for both identity reads and rule checks.
- No authorization, tenant isolation, revocation, freshness, hidden-field, expand/enrich, delete, or replay behavior was modified.

### Security Properties Verified (Carried Intact from `37683cdb`)

- **No cross-subscriber authorization reuse or shared records:** Per-event `realtimeCombiner` holds no cross-event cache; `readAuth` groups strictly by `"auth\x00" + collection + "\x00" + tenant` (separating superusers from tenant-filtered users) and uses `VALUES` + `LEFT JOIN` so duplicate streams of the same user receive distinct `*core.Record` instances. Missing/errored/incomplete batches fail closed and fall back to individual single reads.
- **Parameter isolation and SQL injection safety:** `realtimeRenameParams` matches `dbx@v1.14.0` `plRegex` (`\{:\w+\}`) verbatim, assigns strictly disjoint `c<index>_` prefixes, binds all values via `dbx.Params`, and errors on missing parameters. `readAuth` evaluates `realtimeMemberPredicate("[[__rt_want.id]]")` per requested row (active membership and active tenant status); missing IAM tables fail back to single reads and deny access.
- **Freshness, revocation, and deadlock freedom (`B-S-1`, `B-S-2`):** Requests are answered only by statements started after `join` returned. Prepare reads release their budget slot and discard answers older than `realtimeCombineAge` (50 ms). Pre-queueing rechecks keep their slot (`holdsSlot = true`) and are promoted ahead of slotless waiters in `next()`, preventing stalls behind slow subscriber hooks and deadlocks across budget sizes 1, 2, 3, and 10.
- **`RuleQueryRunner` isolation and exclusions:** Set and unconditionally cleared via `defer` in `realtimeCombinedAccess`, tagged `json:"-"`, omitted from `RequestInfo.Clone()`, and never populated from HTTP requests. Deletes, replay, subscription filters, enrich/expand reads, transactions, and wrapped/embedded apps stay on single reads.

## Findings

- **SEC-01 (`low`, non-mandatory, resolved):** Stale `docs/REALTIME.md` Git blob SHA in `docs/contracts/reference.json` originally identified on `4e4b3d5b` was resolved in `37683cdb` (`5a9f44f0bad098f1f09fcc3da432e1f1514dc96c`, `verifyReferenceInputs()` passed all 57 evidence hashes) and remains intact in `2988f6d7`.
- **SEC-02 (`info`, non-mandatory, open):** `realtimeCombiner.enable` checks `realtimeReadsAsBaseApp(c.app)` on the outer event app rather than the per-call `readApp` from `reads.on(...)`. Currently safe because deletes set `combine = nil` and all `fine == true` production callers pass `reads == nil`.
- **SEC-03 (`info`, non-mandatory, open):** Test-only update in `2988f6d7` relaxes the multi-subscriber statement-count assertion in `TestRealtimeCombinedReadsStatementCounts` from `<= present/2` to active combining plus strict reduction (`combinedAuth > 0 && combinedRules > 0 && auth < presentAuth && rules < presentRules`). This does not weaken any security invariant and preserves single-subscriber non-combining enforcement.

## Tests

Checks executed directly against exact candidate `2988f6d747ccb05cb6dfd87714110c9075592306`:

- `git show 2988f6d747ccb05cb6dfd87714110c9075592306`, `git diff 37683cdb..2988f6d7 --stat`, `git diff --name-only f98ce79d..2988f6d7`, and `git ls-tree --name-only HEAD certification/` — **PASS** (18 changed files, 1 test file delta `11+/9-`, no `certification/pr-135/` or `pr-136/` in candidate tree)
- `go vet -structtag=false ./apis/...` — **PASS** (`VET_OK`)
- **PG17** (`rux-r03-pg17:55437`, disposable non-superuser role `ruxbase_b11s` with `vector` and `pgcrypto`, dropped and verified absent on EXIT):
  - `go test -v -count=1 ./apis -run '^TestRealtimeCombinedReadsStatementCounts$'` — **PASS** (`5.989s`)
    - `subscribers=1`: identity `2 -> 2 (0 combined)`, rule `1 -> 1 (0 combined)`
    - `subscribers=24`: identity `48 -> 15 (7 combined)`, rule `24 -> 6 (2 combined)`
    - `subscribers=100`: identity `200 -> 54 (29 combined)`, rule `100 -> 17 (5 combined)`
- **PG18** (`rux-r03-pg18:55438`, disposable non-superuser role `ruxbase_b11s` with `vector` and `pgcrypto`, dropped and verified absent on EXIT):
  - `go test -v -count=1 ./apis -run '^TestRealtimeCombinedReadsStatementCounts$'` — **PASS** (`5.996s`)
    - `subscribers=1`: identity `2 -> 2 (0 combined)`, rule `1 -> 1 (0 combined)`
    - `subscribers=24`: identity `48 -> 20 (4 combined)`, rule `24 -> 3 (2 combined)`
    - `subscribers=100`: identity `200 -> 53 (34 combined)`, rule `100 -> 6 (6 combined)`

(Full combined-reads PG17/PG18 integration, revocation, differential, completeness, panic, connection-loss, core, and root tests passed on byte-identical production code in PR #135 Round 1 on `4e4b3d5b`, and `-race` `TestRealtimeCombiner` plus `verifyReferenceInputs()` passed on `37683cdb` in Round 2.)

## Limitations

- Only `TestRealtimeCombinedReadsStatementCounts` (the sole file modified since `37683cdb`) and `go vet -structtag=false ./apis/...` were executed on `2988f6d7`; full combined-reads suites, `-race` runs, `make test-accept`, `./scripts/sdk-test.sh`, and `tests/e2e/...` were not re-run in this replacement-PR verification pass.
- Prior full PG17/PG18 integration results apply to byte-identical production code from `37683cdb` / `4e4b3d5b`.
- No WAN latency benchmarking of adaptive rule probing was performed.

## Verdict

PASS
