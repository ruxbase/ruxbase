# A11 Secondary Certification Report (Round 2) — Ruxbase PR #135

- **Role:** `secondary` (security, per-subscriber authorization, freshness, revocation, tenant isolation, hidden-field visibility, expand/enrich isolation, delete/replay safety)
- **Round:** `2` (delta re-review over Round 1 commit `4e4b3d5ba0ac8ab9bad6f8fafeed11ded01a6484`)
- **Repository:** `ruxbase/ruxbase`
- **Pull Request:** `#135`
- **Candidate Commit:** `37683cdb9f69c8d4d576a0b2d50c29e45046ad4a`
- **Candidate Tree:** `982c57222bccb445af68bf23c9ee332f20bd1b27`
- **Merge Base:** `f98ce79d3bb6306dbf4a827b1973bac250ea5456`
- **Agent:** `A11` / `Gemini Helium (High)`
- **Session ID:** `a11-135-r2-secondary-agy-fb3c7161`
- **Invoked At:** `2026-12-28T21:47:39Z`
- **Independence:** Strictly read-only assessment on `/Users/abdullahzaher/ruxbase/.claude/worktrees/agent-afa93ff9b28c185d8`. Did not participate in implementation, did not read the primary review, and made no edits to any git worktree.

## Scope

Critical scope (`scope.critical = true`) covering all 18 files changed between merge base `f98ce79d3bb6306dbf4a827b1973bac250ea5456` and candidate commit `37683cdb9f69c8d4d576a0b2d50c29e45046ad4a` (tree `982c57222bccb445af68bf23c9ee332f20bd1b27`):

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

### Round 2 Delta Inspection (`4e4b3d5b..37683cdb`)

All 3 changed files in `git show 37683cdb9f69c8d4d576a0b2d50c29e45046ad4a` (5 insertions, 5 deletions) were inspected in full:

1. `apis/realtime_combine.go` — Simplified `for { if !c.join(r) { break } ... }` to `for c.join(r) { ... }` (satisfies `staticcheck` QF1006). Control flow, lock discipline, `holdsSlot`/`leads`/`retry` semantics, and panic safety are strictly identical.
2. `apis/realtime_combine_fixture_test.go` — Sets `u.Set("username", u.Id)` when `w.users.Fields.GetByName("username") != nil` in `combineWorld.user`. Test-fixture only; eliminates random username variance without weakening authorization or uniqueness checks.
3. `docs/contracts/reference.json` — Updated `"docs/REALTIME.md"` Git blob SHA from `aa6bd3cc86a455743c1f2e123548971b44f5f8fd` to `5a9f44f0bad098f1f09fcc3da432e1f1514dc96c`, matching `git hash-object docs/REALTIME.md`. `ruxbase.go` (`28c691625611ac5c4f26f58e999c740a079f45dc`) and `apis/realtime.go` (`ff3bb943f066158b4dff461c7a792c654e422c2c`) continue to match.

### Security Properties Retained from Round 1

No other files changed between `4e4b3d5b` and `37683cdb`. All Round 1 secondary security invariants remain intact:

- Per-event `realtimeCombiner` with no cross-subscriber authorization reuse, no cross-event cache, and distinct `*core.Record` instances per stream (even for duplicate streams of the same user via `VALUES` + `LEFT JOIN`).
- Disjoint parameter namespacing (`c<index>_`) in `realtimeRenameParams` matching `dbx@v1.14.0` `plRegex` verbatim, bound values only, and fail-closed fallback to single reads on any error or row-count mismatch.
- Per-row tenant membership and active-tenant checks via `realtimeMemberPredicate("[[__rt_want.id]]")`; superusers (`filtered == ""`) separated from tenant-filtered users (`filtered == tenant`).
- Rechecks retain their budget slot (`holdsSlot = true`) and are promoted before slotless waiters in `next()`, guaranteeing freshness and deadlock freedom across budgets 1, 2, 3, and 10 (now also verified under `-race`).
- `RuleQueryRunner` is cleared in `defer`, tagged `json:"-"`, omitted from `RequestInfo.Clone()`, and never populated from HTTP requests.
- Deletes, replay, subscription filters, enrich/expand reads, transactions, and wrapped/embedded apps remain excluded from combining.

## Findings

- **SEC-01 (`low`, non-mandatory, resolved):** The stale `docs/REALTIME.md` Git blob SHA in `docs/contracts/reference.json` reported in Round 1 is fixed in commit `37683cdb` (`5a9f44f0bad098f1f09fcc3da432e1f1514dc96c`). Verified by `git hash-object` and `verifyReferenceInputs()` from `website/scripts/export-references.mjs` (57 evidence blobs checked, exit 0).
- **SEC-02 (`info`, non-mandatory, open):** `realtimeCombiner.enable` checks `realtimeReadsAsBaseApp(c.app)` on the outer event app rather than the per-call `readApp` from `reads.on(...)`. Currently safe because deletes set `combine = nil` and all `fine == true` production callers pass `reads == nil`.
- **SEC-03 (`info`, non-mandatory, open):** Carried forward from Round 1 — implemented test names are `TestRealtimeCombinedReadsDeliverAsSingleReads` and `TestRealtimeCombinedReads{RuleFailureAfterRows,ResultCutShort,RecordPerStream,SlowRule}` rather than literal `*Differential` / `*Complete`.

## Tests

Round 2 checks executed directly against exact candidate `37683cdb9f69c8d4d576a0b2d50c29e45046ad4a`:

- `git show 37683cdb9f69c8d4d576a0b2d50c29e45046ad4a` & `git hash-object docs/REALTIME.md ruxbase.go apis/realtime.go` — **PASS** (exact match on all three hashes)
- `node --input-type=module -e "import { verifyReferenceInputs } from './website/scripts/export-references.mjs'; const res = await verifyReferenceInputs(); console.log('VERIFY_REF_OK', Object.keys(res.refs.evidence || {}).length);"` — **PASS** (`VERIFY_REF_OK 57`)
- `go vet -structtag=false ./apis/...` — **PASS** (`VET_OK`)
- `go test -v -race -count=1 ./apis -run 'TestRealtimeCombiner'` — **PASS** (`1.960s`, all 9 tests and subtests including `budget_1`, `budget_2`, `budget_3`, `budget_10`, `error`, and `panic`, zero data races)

Note: Full disposable PG17 (`rux-r03-pg17:55437`) and PG18 (`rux-r03-pg18:55438`) integration tests (`TestRealtimeCombined*`, `TestRequestInfo`, `TestPocketBaseReadsRecordsAsBaseApp`) passed on Round 1 commit `4e4b3d5b` and were not re-run in this Round 2 delta pass because the only Go production change is the equivalent loop syntax simplification `for c.join(r)`.

## Limitations

- Database integration tests on PG17 and PG18 were not re-run after `37683cdb` because the delta only simplified `for { if !c.join(r) { break } ... }` to `for c.join(r) { ... }`, stabilized a test fixture username, and refreshed a `reference.json` blob hash.
- Full repository suites (`make test-accept`, `./scripts/sdk-test.sh`, `tests/e2e/...`) were not executed in this focused secondary delta certification pass.
- No WAN latency benchmarking of adaptive rule probing was performed.

## Verdict

PASS
