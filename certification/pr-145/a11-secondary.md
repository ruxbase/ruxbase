# A11 Secondary Certification Report -- PR #145

- Repository: `ruxbase/ruxbase`
- Pull Request: `#145` (CI performance and reliability optimization, clean replacement of PR #143 rebased onto v0.43.6 main)
- Role: `secondary` (independent read-only review)
- Candidate commit: `41172ccf8beed8b10bec21eb1b3516eabb529749`
- Candidate tree: `c954027711d702b303a60978221b0d6fca3fd73a`
- Merge-base: `3169e7fed9d2b3c6d4f94c19d30f11466502a245`
- Implementer session ID: `c82208b0-e50b-413c-83a0-21f35cea46ff`
- Reviewer session ID: `007249f0-15d5-4379-a2e0-1106f7b22929`

## Scope and Inspected Files

This secondary assessment independently audited all six changed files for security, fail-closed status aggregation, dynamic sharding completeness, cache/supply-chain safety, and compatibility with `scripts/release_publication_gate.py`:

1. `.github/workflows/ci.yml`
2. `apis/middlewares_log_redact_test.go`
3. `scripts/check_ci_aggregate.py`
4. `scripts/ci-apis-timings.json`
5. `scripts/ci_test_shards.py`
6. `scripts/test_ci_optimization.py`

Candidate provenance check compared normalized `git show 6c747f685d358ac6203b79427544c49071605069` against `git show 41172ccf8beed8b10bec21eb1b3516eabb529749`. The only differences are commit date and `+3` line-number hunk offsets in `.github/workflows/ci.yml`, confirming a clean cherry-pick onto `v0.43.6` (`3169e7fed9d2b3c6d4f94c19d30f11466502a245`) that preserves `go mod tidy -diff`.

## Findings

### Summary of Security and Integrity Checks

- **Fail-closed aggregation (`scripts/check_ci_aggregate.py`)**: `verify_results` requires exact string equality `outcome == "success"` for every declared mandatory job (`test-std-apis`, `test-std-other`, `test-strict`, `test-extra`). Missing keys, `failure`, `cancelled`, `skipped`, `timed_out`, empty strings, unknown strings, non-string JSON values (`None`, `True`, `1`, arrays, objects), malformed JSON, and empty `CHILD_RESULTS_JSON` all exit non-zero. In `.github/workflows/ci.yml`, `test` declares `needs: [test-std-apis, test-std-other, test-strict, test-extra]` with `if: always()`. Because GitHub Actions reports a matrix job result as non-`success` if any matrix leg fails, is cancelled, or is skipped, no incomplete or unsuccessful child job can produce a green `test (17)` or `test (18)` status.
- **Dynamic sharding completeness (`scripts/ci_test_shards.py`)**: Top-level tests are discovered dynamically via `go test -list '^Test' ./apis` on each shard and again in the aggregate `test` job under `set -euo pipefail`. Live validation against `./apis` confirmed all 527 non-metadata lines matched `^Test[A-Za-z0-9_]+$` and partitioned cleanly into disjoint balanced shards. `build_regex` anchors with `^(...|...)$` and validates every name against `TEST_NAME_RE`, preventing regexp injection or prefix ambiguity. `verify_jsonl_coverage` checks exact coverage (zero failures, zero missing, zero duplicates, zero extras) for both standard and strict `./apis` shard pairs. Newly added `./apis` tests are picked up automatically with `DEFAULT_WEIGHT_SECONDS = 2.0`.
- **Coverage preservation**: `test-std-other` retains all non-`./apis` packages (`go list ./... | grep -vx 'github.com/AbdullahZaher/ruxbase/apis'`), `check-recovered-panics.sh`, M01 combined WAL and prepared readiness assertions, and 3x `TestRestrictedIdentityAdmissionPostgreSQL` trials. `test-strict` retains `RUXBASE_RLS_STRICT: 'true'` across 2 `./apis` shards plus all `./apis/...` and `./tests/...` subpackages on shard 2 (weighted with `--initial-loads 0,94`). `test-extra` retains SSEPool diagnostics, race-enabled replay/provenance/recovery tests, stability smoke test, focused race regression with per-test `jq` pass assertions, physical crash recovery, standby promotion, matched perf/fanout diagnostics, concurrent fanout preflight, no-SQLite check, and binary/importer smoke tests. The aggregate `test` job concatenates `test-output-std-apis-1.jsonl`, `test-output-std-apis-2.jsonl`, and `test-output-std-other.jsonl` and runs `go run ./tests/cmd/parity -in test-output.jsonl`.
- **Cache, concurrency, and supply-chain safety**: The `ui` job enables `actions/setup-node` `cache: 'npm'` keyed on `ui/package-lock.json` for `npm --prefix=./ui ci` (no test verdicts cached). `release-snapshot` mounts host `GOMODCACHE`/`GOCACHE` into the digest-pinned `goreleaser/goreleaser:v2.12.7@sha256:a2a47c...` container and restores ownership afterward; no test verdicts are reused because every test job runs `go test -count=1`. Concurrency cancels only `pull_request` runs and never `main`/`wave/**` pushes; `release.yaml` and `release-qualification.yml` do not enable `cancel-in-progress`. All added action references are pinned by full commit SHA.
- **Publication gate compatibility (`scripts/release_publication_gate.py`)**: All nine `CI_JOBS` check names (`lint`, `ui`, `build`, `dev (ubuntu-latest)`, `dev (windows-latest)`, `release-snapshot`, `sdk`, `test (17)`, `test (18)`) remain intact, and the gate's `all(job["conclusion"] == "success" for job in jobs)` check covers all new child matrix jobs as well.
- **Test reliability fix (`apis/middlewares_log_redact_test.go`)**: Removes order-dependence when reading the two request log entries from `logged` while strictly enforcing no duplicates, no unexpected URLs, no missing expected URLs, preserved referer prefix, and absence of `"secret"`.
- **Timings file (`scripts/ci-apis-timings.json`)**: Contains 522 valid numeric non-negative entries (`min: 0.0`, `max: 66.1`, `sum: 1182.88`).

### Non-Mandatory Findings

- **SEC-CI-001 (low, non-mandatory, open)**: `test-std-apis`, `test-std-other`, and `test-strict` invoke `set -uo pipefail` without `-e`, overriding GitHub Actions' default `bash -e`. As a result: (a) in `test-std-other`, `bash scripts/test-check-recovered-panics.sh` does not capture its exit code into `test_status`; (b) in `test-std-apis` and `test-strict`, a failure in `go test -list '^Test' ./apis` or `scripts/ci_test_shards.py emit` yields an empty `pattern` so `go test -run ""` executes all `./apis` tests on both shards before the aggregate `test` job (`set -euo pipefail`) rejects duplicate/missing coverage; and (c) in `test-strict` shard 2, a failure in `go list ./apis/... ./tests/...` could leave `other_pkgs` empty and run `.` instead of failing fast. This does not bypass fail-closed aggregation for `./apis` or allow broken builds to pass, but adding explicit failure propagation (`|| exit 1` or `|| status=1`) is recommended as a hardening follow-up.
- **SEC-CI-002 (low, non-mandatory, open)**: `verify_jsonl_coverage` skips subtest events containing `/`. This is sound for real `go test -json` output because Go propagates subtest failures to the parent `Test*` event and returns a non-zero process exit code, though checking top-level `Action == "fail"` alongside non-zero shard exit codes remains essential (both are enforced).

## Tests

- `PYTHONPATH=scripts python3 -m unittest scripts/test_ci_optimization.py scripts/test_version_alignment_gate.py scripts/test_release_publication_gate.py scripts/test_release_identity.py scripts/test_agent_certification_gate.py` -> pass (123 tests in 0.281s)
- `python3 -c "import yaml; yaml.safe_load(open('.github/workflows/ci.yml')); print('YAML OK')"` -> pass
- `go mod tidy -diff` -> pass (clean diff)
- Live `go test -list '^Test' ./apis` parsed through `scripts/ci_test_shards.py` (`parse_test_list`, `assign_shards`, `verify_partition`) -> pass (527/527 tests parsed, 0 non-matching)
- Aggregate edge-case check on `check_ci_aggregate.verify_results` with non-string JSON values (`None`, `True`, `1`, `[]`, `{}`, `"SUCCESS"`, `" success"`) -> pass (all rejected)
- Live GitHub Actions execution of the PG17/PG18 matrix jobs, `release-snapshot`, and `ui` workflow runs -> not_run (read-only local review without runner execution)

## Limitations

- This secondary certification is read-only and did not execute PostgreSQL 17/18 integration suites, Docker builds, or live GitHub Actions matrix runs.
- `actions/download-artifact@9000827ccba6bdab643e8b6fd33ac0654aef8333` SHA authenticity against GitHub upstream tag history was not independently queried over the network.
- `scripts/ci_test_shards.py` relies on real `go test -json` semantics for subtest failure propagation (mitigated by mandatory non-zero shard exit checks and `check_ci_aggregate.py`).
- Finding SEC-CI-001 notes fail-fast shell `-e` hardening opportunities in `test-std-apis`, `test-std-other`, and `test-strict` that should be tracked as a follow-up.

## Verdict

PASS

The candidate commit cleanly ports the CI parallelization, dynamic LPT sharding, caching, and fail-closed aggregation changes onto `v0.43.6` main, preserves required `CI_JOBS` names and security/parity/RLS/race coverage, and passes all local governance, unit, YAML, and sharding completeness checks with only low non-mandatory follow-up observations.
