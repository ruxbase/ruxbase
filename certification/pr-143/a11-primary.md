# A11 Primary Independent Certification Report — PR #143

- **PR:** `#143` (`ci: parallelize and shard PG17/18 suites with fail-closed aggregation`)
- **Role:** `primary` (independent read-only review)
- **Scope:** `critical: true` (modifies `.github/workflows/ci.yml` and `scripts/*`)
- **Candidate Commit:** `6c747f685d358ac6203b79427544c49071605069`
- **Candidate Tree:** `619059554dfc0b5ac291ac0383024bc44f0fd476`
- **Merge Base (`origin/main`):** `01deb312399aee7e9b1364c946f7b4b98d79ac9f`
- **Review Worktree:** `/Users/abdullahzaher/ruxbase/.claude/worktrees/ci-perf-opt` (clean, unmodified)
- **Implementer Session IDs:** `c82208b0-e50b-413c-83a0-21f35cea46ff`
- **Reviewer Session ID:** `63bb6a4d-a40f-4b28-b246-9d84a17a709e`

## Inspected Files

All 6 files changed in `01deb312399aee7e9b1364c946f7b4b98d79ac9f..6c747f685d358ac6203b79427544c49071605069` were inspected in full:

1. `.github/workflows/ci.yml` (modified)
2. `apis/middlewares_log_redact_test.go` (modified)
3. `scripts/check_ci_aggregate.py` (added)
4. `scripts/ci-apis-timings.json` (added)
5. `scripts/ci_test_shards.py` (added)
6. `scripts/test_ci_optimization.py` (added)

Supporting read-only context also inspected: `scripts/ci-test.sh`, `scripts/check-recovered-panics.sh`, `scripts/release_publication_gate.py`, `scripts/agent_certification_gate.py`, and `tests/cmd/parity/main.go`.

## Review Summary

### 1. Workflow Equivalence and Step Coverage (`.github/workflows/ci.yml`)

A structural YAML and step-by-step comparison against `01deb312399aee7e9b1364c946f7b4b98d79ac9f:.github/workflows/ci.yml` confirmed:

- `on`, `permissions`, `env`, `lint`, `build`, `dev`, and `sdk` are identical.
- `ui` adds npm caching (`cache: 'npm'`, `cache-dependency-path: ui/package-lock.json`).
- `release-snapshot` mounts `GOMODCACHE` and `GOCACHE` into the GoReleaser container and restores host ownership via `sudo chown -R`.
- Top-level `concurrency` cancels superseded runs only for `pull_request` events (`cancel-in-progress: ${{ github.event_name == 'pull_request' }}`); pushes to `main` and `wave/**` include `github.run_id` in the group and are never cancelled.
- Neither `.github/workflows/release.yaml` nor `.github/workflows/release-qualification.yml` uses PR-scoped cancellation.
- Zero `continue-on-error: true` directives exist in `.github/workflows/ci.yml`.
- All 21 steps from the prior monolithic `test` job are preserved across `test-std-apis` (2 shards x PG17/18), `test-std-other` (PG17/18), `test-strict` (2 shards x PG17/18), `test-extra` (PG17/18), and the `test` aggregator (PG17/18):
  - `test-std-apis`: dynamically discovers and runs `./apis` in 2 LPT shards with `RUXBASE_TEST_URL`, `RUXBASE_TEST_WAL_URL`, `check-recovered-panics.sh`, artifact upload (`if: always()`, `if-no-files-found: error`), and leftover DB check.
  - `test-std-other`: runs `bash scripts/test-check-recovered-panics.sh`, all 79 non-`./apis` packages (`go list ./... | grep -vx 'github.com/AbdullahZaher/ruxbase/apis'`, `-count=1 -p 4 -timeout 20m -json`), `check-recovered-panics.sh`, `M01_CHECKOUT samples=` reporting, `M01_COMBINED_WAL` and `M01_PREPARED_READINESS` strict presence checks, failure diagnostics, and the 3-trial serial `TestRestrictedIdentityAdmissionPostgreSQL` checkout measurement (`M01_CHECKOUT samples=200 `, 3 `--- PASS` assertions).
  - `test-strict`: runs with `RUXBASE_RLS_STRICT: 'true'` across 2 LPT shards weighted with `--initial-loads 0,94`; shard 2 additionally runs all 6 non-`./apis` subpackages from `./apis/... ./tests/...`, followed by `check-recovered-panics.sh` and artifact upload (`if: always()`, `if-no-files-found: error`).
  - `test-extra`: retains SSEPool generation evidence, replay/recovery race checks, SSE recovery artifact upload, 30s `TestReleaseStability` smoke test (`scripts/require_tests.py`), focused race regression (identical regex, identical packages, identical 65-test pass check loop), physical crash recovery, standby promotion, matched capture performance diagnostics, matched authenticated realtime fanout diagnostics, concurrent authenticated fanout preflight, leftover DB check, main binary no-SQLite check, and binary smoke + importer integration test.
  - `test`: preserves exact required check names `test (17)` and `test (18)`, runs with `if: always()` and `needs: [test-std-apis, test-std-other, test-strict, test-extra]`, enforces `scripts/check_ci_aggregate.py` fail-closed before downloading artifacts, re-verifies shard completeness for both standard and strict `./apis` JSONL outputs via `scripts/ci_test_shards.py verify`, concatenates `test-output.jsonl` and `strict-test-output.jsonl`, re-runs `scripts/check-recovered-panics.sh` on both, runs `go run ./tests/cmd/parity -in test-output.jsonl`, and uploads `test-output-pg${{ matrix.postgres }}`.

### 2. Sharding Determinism and Completeness (`scripts/ci_test_shards.py`, `scripts/ci-apis-timings.json`)

- Dynamic discovery parses `go test -list '^Test' ./apis`, ignores non-test/benchmark lines, rejects duplicates and empty outputs, and sorts deterministically.
- Live verification against `./apis` discovered 527 top-level `Test*` functions (zero `Example*`, zero `Fuzz*`, zero `TestMain`, zero names outside `^Test[A-Za-z0-9_]+$`).
- `scripts/ci-apis-timings.json` contains 522 valid non-negative numeric entries, 0 stale entries, and 5 missing entries (which are dynamically discovered and assigned `DEFAULT_WEIGHT_SECONDS = 2.0`).
- LPT packing with alphabetical tie-breaking produced identical, disjoint, exhaustive partitions:
  - Standard: sizes `[233, 294]`, estimated loads `[596.45, 596.43]s`, anchored regex lengths `[8941, 11889]`.
  - Strict (`--initial-loads 0,94`): sizes `[294, 233]`, estimated loads `[643.43, 549.45]s`, anchored regex lengths `[11759, 9071]`.
  - Every generated anchored regex matched its exact shard subset with `fullmatch`.
- `verify_jsonl_coverage` accurately rejects failed top-level tests, duplicate `pass`/`skip` executions, missing tests, and unexpected extra tests for the target package while cleanly ignoring subtests (`/` in test name) and other packages sharing the JSONL file (such as shard 2 strict output).

### 3. Fail-Closed Aggregation and Release Gate Compatibility (`scripts/check_ci_aggregate.py`)

- `verify_results` requires a non-empty required list and demands literal `"success"` for every declared child job. Missing, empty, `"failure"`, `"cancelled"`, `"skipped"`, `"timed_out"`, and unknown outcomes all fail closed with exit code 1.
- CLI rejects empty, non-object, malformed JSON, and incomplete `CHILD_RESULTS_JSON`.
- `scripts/release_publication_gate.py` defines `CI_JOBS` including `"test (17)"` and `"test (18)"` and checks both `(CI_JOBS | contexts) <= job_names` and `all(job["conclusion"] == "success" for job in jobs)`. Exact check-name compatibility and full child-job enforcement are preserved.

### 4. Log Redaction Test Fix (`apis/middlewares_log_redact_test.go`)

- Eliminates ordering dependence between the two logged requests by collecting 2 entries into a `found` map instead of indexing sequentially by `wanted`.
- Preserves both 5-second timeout waits, the `https://example.com/` referer prefix check, and the `!strings.Contains(url+referer, "secret")` credential redaction assertion on every logged request.
- Adds stricter checks for duplicate log entries, unexpected URLs, and missing expected query parameters (`thumb=10x10`, `state=x`).

## Tests

- `PYTHONPATH=scripts python3 -m unittest scripts/test_ci_optimization.py scripts/test_release_publication_gate.py scripts/test_version_alignment_gate.py scripts/test_agent_certification_gate.py` — **PASS** (112 tests in 0.268s).
- `python3 -c "import yaml, pathlib; ..."` on `.github/workflows/ci.yml` — **PASS** (parsed all 11 jobs cleanly).
- `go test -c -o /dev/null ./apis` — **PASS** (package test binary compiles cleanly).
- Live Python check of `ci_test_shards.py` against `go test -list '^Test' ./apis` (527 tests) and `scripts/ci-apis-timings.json` (522 entries) — **PASS** (exact partition, zero duplicates, zero missing, exact regex fullmatch).
- `go test -count=1 -v -run '^TestActivityLogRedactsCredentialsInURLs$' ./apis` — **NOT RUN** (no disposable PostgreSQL / `RUXBASE_TEST_URL` configured in this read-only review environment).

## Findings

1. **`F-001` (`low`, non-mandatory, open) — Missing explicit exit-code guards inside `set -uo pipefail` blocks in `.github/workflows/ci.yml`:**
   - In `test-std-apis`, `go test -list '^Test' ./apis` and `ci_test_shards.py emit` run without `set -e` or `|| exit 1`. If `emit` errored, an empty `pattern` would cause `go test -run "" ./apis` to execute all tests in both shards (caught later by `verify_jsonl_coverage` as duplicates, unless the build itself failed).
   - In `test-std-other`, `go list ./...` and `go test -count=3 ... | tee checkout-measurements.txt` run without `set -e` or `|| exit 1`. If `go test -count=3` exited non-zero after printing 3 `--- PASS` lines (for example on a teardown/background panic), the grep-count check alone would not catch it.
   - In `test-strict` shard 2, `other_pkgs=$(go list ./apis/... ./tests/... | grep -vx ...)` runs without `set -e` or `|| status=1`; if `go list` exited non-zero, `$other_pkgs` would be empty and `go test` would run `.` instead of `./apis/... ./tests/...`.
   - Follow-up suggestion: guard discovery and `go test -count=3` commands with `|| exit 1` / `|| status=1`.
2. **`F-002` (`info`, non-mandatory, open) — Five newer `./apis` tests absent from `scripts/ci-apis-timings.json`:**
   - `TestRealtimeAtomicCapturePostgreSQLImmediateCrash`, `TestRealtimeAtomicCapturePruneFenceSurvivesCrash`, `TestRealtimeConcurrentTenantFanout`, `TestRealtimeMatchedAuthenticatedFanout`, and `TestRealtimePerfDiagnostic` are absent from the timings file (0 stale entries). Dynamic discovery includes all 5 with `DEFAULT_WEIGHT_SECONDS = 2.0`, so completeness is unaffected. Refreshing timings periodically will keep shards balanced.
3. **`F-003` (`info`, non-mandatory, open) — Matrix-wide `needs` rollup in `test` aggregator:**
   - Because GitHub Actions `needs.<job>.result` aggregates across all matrix entries of each upstream job, `test (17)` and `test (18)` both require all PG17 and PG18 child jobs to succeed. This is strictly conservative (never allows a failing child through).

## Limitations

- No disposable PostgreSQL instance was provided (`RUXBASE_TEST_URL` unset), so runtime execution of `TestActivityLogRedactsCredentialsInURLs`, `test-std-apis`, `test-std-other`, `test-strict`, `test-extra`, `scripts/ci-test.sh`, and `tests/cmd/parity` was not performed locally.
- Live GitHub Actions execution results, branch protection rulesets, and PR #143 remote checks were not queried during this local read-only review.
- Because `scope.critical` is `true`, an independent `secondary` A11 certification record is also required by `scripts/agent_certification_gate.py` before merge.

## Verdict

PASS
