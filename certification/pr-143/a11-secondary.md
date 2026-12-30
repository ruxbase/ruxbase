# A11 Secondary Independent Certification Report -- PR #143

## Scope and Candidate Identity

- **Pull Request:** `#143` (`ci: parallelize and shard PG17/18 suites with fail-closed aggregation`)
- **Role:** `secondary` (independent read-only review; critical scope `.github/*` and `scripts/*`)
- **Candidate Commit:** `6c747f685d358ac6203b79427544c49071605069`
- **Candidate Tree:** `619059554dfc0b5ac291ac0383024bc44f0fd476`
- **Merge Base:** `01deb312399aee7e9b1364c946f7b4b98d79ac9f`
- **Reviewer Session:** `2f2a8a9e-d8cd-4d77-80d9-f85bf14673af`
- **Implementer Session(s):** `c82208b0-e50b-413c-83a0-21f35cea46ff`
- **Invoked At (UTC):** `2026-12-30T18:23:55Z`

All 6 files changed between `01deb312399aee7e9b1364c946f7b4b98d79ac9f` and `6c747f685d358ac6203b79427544c49071605069` were inspected directly (read-only):

1. `.github/workflows/ci.yml` (modified)
2. `apis/middlewares_log_redact_test.go` (modified)
3. `scripts/check_ci_aggregate.py` (added)
4. `scripts/ci-apis-timings.json` (added)
5. `scripts/ci_test_shards.py` (added)
6. `scripts/test_ci_optimization.py` (added)

Protected workflows verified untouched relative to `01deb312399aee7e9b1364c946f7b4b98d79ac9f`:
- `.github/workflows/release.yaml`
- `.github/workflows/release-qualification.yml`
- `.github/workflows/agent-certification.yml`

No production application code, migration, dependency manifest, or release configuration was modified.

## Security, Supply-Chain, and Fail-Closed Analysis

### 1. Concurrency Cancellation Boundaries
`.github/workflows/ci.yml` sets:
- `group: ci-${{ github.event_name == 'pull_request' && format('pr-{0}', github.event.pull_request.number) || format('{0}-{1}-{2}', github.ref, github.sha, github.run_id) }}`
- `cancel-in-progress: ${{ github.event_name == 'pull_request' }}`

Only superseded `pull_request` runs for the same PR number share a group and may be cancelled. `push` runs for `main` and `wave/**` receive a globally unique group containing `ref`, `sha`, and `run_id`, with `cancel-in-progress` evaluating to `false`. `release.yaml` retains `cancel-in-progress: false`, `release-qualification.yml` has no workflow-level cancellation, and `agent-certification.yml` is unchanged.

### 2. Supply-Chain, Action Pinning, Permissions, and Cache Safety
- Every `uses:` action reference in `.github/workflows/ci.yml` is pinned to a full 40-character commit SHA.
- Top-level permissions remain `contents: read` with no job-level permission escalations.
- The `ui` job enables `actions/setup-node` `cache: 'npm'` keyed by `ui/package-lock.json` only; no secrets, credentials, or mutable database state are cached.
- The `release-snapshot` job bind-mounts runner-local `GOMODCACHE` and `GOCACHE` into the digest-pinned `goreleaser/goreleaser:v2.12.7@sha256:a2a47c0dda85f8d40eaaa5b9765bf76c69addb6060666f8a51441410d9b008e9` container and restores ownership of `.builds`, `$gomodcache`, and `$gocache` via `sudo chown -R "$(id -u):$(id -g)"`.
- A regex scan of all added diff lines found zero leaked secrets, tokens, private keys, email addresses, or local filesystem paths.

### 3. Fail-Closed Aggregation and Test Completeness
- Exact required check names `test (17)` and `test (18)` are preserved via the `test` matrix aggregator (`needs: [test-std-apis, test-std-other, test-strict, test-extra]`, `if: always()`).
- `scripts/check_ci_aggregate.py` requires every named child job outcome to equal literally `"success"`. Missing, empty, malformed JSON, `failure`, `cancelled`, `skipped`, `timed_out`, and unknown outcomes all exit non-zero.
- Because `needs.<job>.result` reflects all matrix entries of a child job, any failure in any shard or PostgreSQL version causes both aggregate jobs to fail closed (conservative, no false green).
- No `continue-on-error` directive exists anywhere in `.github/workflows/ci.yml`.
- `scripts/ci_test_shards.py` enforces `TEST_NAME_RE = ^Test[A-Za-z0-9_]+$`, so no regex metacharacters can enter `^(...|...)$`. Real `./apis` discovery yielded 527 top-level tests (no `Example*`, `Fuzz*`, `TestMain`, or non-matching `Test*` names); LPT sharding produced disjoint regexes of 8,941 and 11,889 characters covering all 527 tests exactly once.
- `test-std-apis` + `test-std-other` partition `go list ./...` cleanly (`./apis` vs `grep -vx 'github.com/AbdullahZaher/ruxbase/apis'`). `test-strict` preserves `RUXBASE_RLS_STRICT: 'true'` and runs `./apis` sharded (verified by `ci_test_shards.py verify`) plus `./apis/internal/systemui`, `./apis/mcp`, `./tests`, `./tests/cmd/parity`, `./tests/cmd/testclean`, and `./tests/e2e` on shard 2.
- `check-recovered-panics.sh` runs in every shard job and again on the unified `test-output.jsonl` and `strict-test-output.jsonl` files in the aggregate `test` job. `go run ./tests/cmd/parity -in test-output.jsonl` runs in the aggregate `test` job under `set -euo pipefail`.
- `apis/middlewares_log_redact_test.go` consumes both request logs in any order while preserving redaction checks and adding duplicate/unexpected URL assertions.

## Tests

The following checks were independently executed against the read-only worktree at `6c747f685d358ac6203b79427544c49071605069`:

1. `PYTHONPATH=scripts python3 -m unittest -v scripts/test_ci_optimization.py scripts/test_release_publication_gate.py scripts/test_version_alignment_gate.py scripts/test_agent_certification_gate.py` -> **PASS** (`Ran 112 tests in 0.267s`, `OK`).
2. `git diff --name-status -M 01deb312399aee7e9b1364c946f7b4b98d79ac9f..HEAD` -> **PASS** (exactly 6 expected files; protected workflows untouched).
3. `go test -list '^Test' ./apis` + `scripts/ci_test_shards.py emit` / `verify` (positive and negative controls) -> **PASS** (527 tests partitioned cleanly into 233 + 294 with disjoint anchored regexes; dropping 1 test failed closed with `missing test executions`).
4. `go test -c -o /dev/null ./apis` -> **PASS** (compiles cleanly with the updated `apis/middlewares_log_redact_test.go`).
5. YAML parse, action SHA-pinning check, permissions check, artifact producer/consumer mapping, and diff secret/PII regex scan -> **PASS** (0 unpinned actions, `contents: read` only, 0 secret/PII hits).
6. Full live PostgreSQL 17/18 CI execution and `go test ./apis` runtime execution -> **NOT RUN** in this read-only review environment (no disposable CI PostgreSQL server attached; runtime parity is enforced by GitHub Actions CI on the PR).

## Findings

No critical, high, or medium findings were identified. Four non-mandatory low/info observations are recorded:

- **F-SEC-01 (`low`, non-mandatory, `open`):** In `test-std-apis` and `test-strict` in `.github/workflows/ci.yml`, `set -uo pipefail` is used without `-e` when running `go test -list '^Test' ./apis > apis-tests.txt` and `pattern=$(python3 scripts/ci_test_shards.py emit ...)`. If either command fails, execution continues with an empty `pattern`. This cannot produce a false green (compile errors fail `go test`, and duplicate runs across shards are rejected by `ci_test_shards.py verify` in the aggregate job), but adding `|| exit 1` would fail fast and save runner time.
- **F-SEC-02 (`low`, non-mandatory, `open`):** In `test-std-other`, `go test -count=3 -p 1 -parallel 1 -timeout 5m -v -run '^TestRestrictedIdentityAdmissionPostgreSQL$' ./internal/pgrolecheck | tee checkout-measurements.txt` runs under `set -uo pipefail` without explicitly capturing the exit status; it relies on the subsequent `grep -c` count checks (`== 3`). Checking `|| exit $?` would also guard against an abnormal exit after all three pass lines are printed.
- **F-SEC-03 (`info`, non-mandatory, `open`):** In `release-snapshot`, `sudo chown -R "$(id -u):$(id -g)" .builds "$gomodcache" "$gocache"` runs only when the preceding `docker run` succeeds. On ephemeral GitHub-hosted runners this is harmless; on persistent self-hosted runners a cleanup trap or `if: always()` step would avoid leaving root-owned cache entries after a failed build.
- **F-SEC-04 (`info`, non-mandatory, `open`):** Five `./apis` tests (`TestRealtimeAtomicCapturePostgreSQLImmediateCrash`, `TestRealtimeAtomicCapturePruneFenceSurvivesCrash`, `TestRealtimeConcurrentTenantFanout`, `TestRealtimeMatchedAuthenticatedFanout`, `TestRealtimePerfDiagnostic`) are not yet listed in `scripts/ci-apis-timings.json`. They are still discovered dynamically and assigned `DEFAULT_WEIGHT_SECONDS = 2.0`, so no test is dropped.

## Limitations

- Review was performed strictly read-only against the local worktree at `6c747f685d358ac6203b79427544c49071605069` and base `01deb312399aee7e9b1364c946f7b4b98d79ac9f`.
- Live GitHub Actions execution logs for PG17/18 sharded runs, artifact upload/download across jobs, and runner wall-clock speedups were not executed or verified locally in this session.
- `test-strict` verifies shard coverage for `./apis` via `ci_test_shards.py verify`; the non-`./apis` subpackages run on shard 2 rely on `go test` exit status and `check-recovered-panics.sh`, matching prior behavior.
- Exact underlying model identifier string is not exposed to this subagent environment; recorded truthfully in the JSON provenance block.

## Verdict

PASS

The candidate preserves concurrency isolation, supply-chain pinning, least-privilege permissions, cache safety, exact required check names, strict RLS and PocketBase parity enforcement, and fail-closed aggregation across PostgreSQL 17 and 18 with zero blocking findings.
