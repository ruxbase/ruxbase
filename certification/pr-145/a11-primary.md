# A11 Primary Certification Report - PR #145

## Scope and Candidate Provenance

- Repository: `ruxbase/ruxbase`
- Pull Request: `#145` (CI performance and reliability optimization, clean replacement of PR #143 rebased onto `v0.43.6` `main`)
- Role: `primary` (critical scope; requires separate secondary independent assessment)
- Candidate commit: `41172ccf8beed8b10bec21eb1b3516eabb529749`
- Candidate tree: `c954027711d702b303a60978221b0d6fca3fd73a`
- Merge-base: `3169e7fed9d2b3c6d4f94c19d30f11466502a245`
- Prior PR #143 code commit compared: `6c747f685d358ac6203b79427544c49071605069`
- Candidate commit timestamp: `2026-12-30T20:03:52Z` (`2026-12-30 23:03:52 +0300`)
- Review session ID: `2f2d3cfa-692d-4888-9bfa-419ba209f0ce`
- Implementer session ID: `c82208b0-e50b-413c-83a0-21f35cea46ff`
- Mode: read-only review (zero edits to repository or worktree)
- Changed files inspected (6):
  - `.github/workflows/ci.yml`
  - `apis/middlewares_log_redact_test.go`
  - `scripts/check_ci_aggregate.py`
  - `scripts/ci-apis-timings.json`
  - `scripts/ci_test_shards.py`
  - `scripts/test_ci_optimization.py`

## Findings

1. **Exact patch equivalence with PR #143 and `v0.43.6` safeguard preservation (verified)**:
   - `git show 6c747f68 | git patch-id --stable` and `git show 41172ccf | git patch-id --stable` both produce identical patch ID `5de48e9f7c00a751fb2f1303216b73b1e5522961`.
   - `git diff 6c747f68..41172ccf8beed8b10bec21eb1b3516eabb529749 -- .github/workflows/ci.yml scripts/check_ci_aggregate.py scripts/ci_test_shards.py scripts/ci-apis-timings.json scripts/test_ci_optimization.py apis/middlewares_log_redact_test.go` shows only the `v0.43.6` addition in `build`: step `Verify tidy Go module metadata` running `go mod tidy -diff`.
   - All `v0.43.6` release files and safeguards (`release.yaml`, `version_alignment_gate.py`, `release_publication_gate.py`, `upstream/pocketbase.json`, `docs/releases/v0.43.6.md`, `go.sum`, `ui/dist/`) are untouched by PR #145.

2. **Workflow integrity, required check names, and fail-closed aggregation (verified)**:
   - All required check names are preserved: `lint`, `ui`, `build`, `dev (ubuntu-latest)`, `dev (windows-latest)`, `release-snapshot`, `sdk`, `test (17)`, and `test (18)`.
   - `lint`, `build`, `dev`, and `sdk` job definitions are structurally identical to merge-base `3169e7fed9d2b3c6d4f94c19d30f11466502a245`.
   - `build` retains `Verify tidy Go module metadata` (`go mod tidy -diff`).
   - `ui` adds npm caching keyed on `ui/package-lock.json` via `actions/setup-node` without altering build or version-alignment commands.
   - `release-snapshot` mounts host `GOMODCACHE` and `GOCACHE` into the digest-pinned GoReleaser container and restores ownership afterwards without skipping binary, license, SQLite-free, or inventory checks.
   - `concurrency:` cancels superseded runs exclusively when `github.event_name == 'pull_request'`; `main` and `wave/**` push runs receive unique groups with `cancel-in-progress: false`.
   - Zero occurrences of `continue-on-error` exist anywhere in `.github/workflows/ci.yml`.
   - `test` (`name: test (${{ matrix.postgres }})`, `if: always()`) requires `needs: [test-std-apis, test-std-other, test-strict, test-extra]` and runs `scripts/check_ci_aggregate.py` verifying every child job result is literally `"success"`; missing, empty, skipped, cancelled, failed, or malformed outcomes exit non-zero.
   - Complete suite coverage is preserved:
     - `test-std-apis` (2 LPT shards per PG17/PG18) runs dynamically discovered `./apis` tests via `scripts/ci_test_shards.py`.
     - `test-std-other` (per PG17/PG18) runs `go list ./... | grep -vx 'github.com/AbdullahZaher/ruxbase/apis'`, panic-checker self-test, M01 combined WAL and prepared readiness checks, and 3 serial `TestRestrictedIdentityAdmissionPostgreSQL` trials.
     - `test-strict` (2 LPT shards per PG17/PG18 with `RUXBASE_RLS_STRICT: 'true'`) shards `./apis` with `--initial-loads 0,94` and runs remaining `./apis/... ./tests/...` packages on shard 2.
     - `test-extra` (per PG17/PG18) preserves all 13 recovery, race, stability smoke, matched perf, matched fanout, concurrent fanout preflight, leftover DB, no-SQLite, and binary/importer smoke steps identically to base.
     - `test` downloads all 6 shard artifacts, runs `scripts/ci_test_shards.py verify` for both standard and strict `./apis` JSONL outputs, concatenates `test-output.jsonl` and `strict-test-output.jsonl`, runs `check-recovered-panics.sh` on both, and runs `go run ./tests/cmd/parity -in test-output.jsonl`.
   - Every parallel test job runs on an isolated runner with its own disposable `ruxbase_ci` PostgreSQL container (`wal_level=logical`); no mutable databases are shared across jobs.

3. **Security and assertion integrity of `apis/middlewares_log_redact_test.go` (verified)**:
   - The change removes an ordering assumption between two buffered request log entries while keeping every security check intact: both logged entries must retain `https://example.com/` referer prefix, neither `url` nor `referer` may contain `"secret"`, unexpected URLs are rejected, duplicate matches are rejected, and both `"thumb=10x10"` and `"state=x"` must be observed exactly once. No assertion is weakened and no security regression is masked.

4. **Non-blocking informational observations**:
   - `F-INFO-01` (severity `info`, mandatory `false`, status `open`): The `test` aggregator `needs:` checks matrix-wide results across PG17 and PG18 rather than per-major-version, which is strictly fail-closed (a PG17 issue also blocks `test (18)` and vice versa) while slightly reducing per-version badge specificity.
   - `F-INFO-02` (severity `info`, mandatory `false`, status `open`): `scripts/ci-apis-timings.json` holds 522 historical timing keys (all valid `Test*` names, values `0.0` to `66.1`, total `1182.88s`). Newer tests not present in the JSON file are still dynamically discovered via `go test -list '^Test' ./apis` and assigned `DEFAULT_WEIGHT_SECONDS = 2.0`.
   - `F-INFO-03` (severity `info`, mandatory `false`, status `open`): `scripts/ci_test_shards.py` `verify_jsonl_coverage` validates top-level test `pass`/`skip`/`fail` actions and ignores subtest lines for partition accounting; subtest failures are still caught by Go's top-level test failure emission and shard job exit status checks.

## Tests

- `PYTHONPATH=scripts python3 -m unittest scripts/test_ci_optimization.py scripts/test_version_alignment_gate.py scripts/test_release_publication_gate.py scripts/test_release_identity.py scripts/test_agent_certification_gate.py` -> PASS (`Ran 123 tests in 0.371s`, `OK`)
- `python3 -c "import yaml; yaml.safe_load(open('.github/workflows/ci.yml')); print('YAML_OK')"` -> PASS (`YAML_OK`)
- `go mod tidy -diff` -> PASS (exit code 0, empty diff)
- `python3 scripts/ci_test_shards.py emit --shards 2 --index 1|2` against live `go test -list '^Test' ./apis` -> PASS (528 output lines listed; shard 1 regex length 8942 bytes, shard 2 regex length 11890 bytes)
- `go test -v -count=1 ./apis -run 'TestLogRedact|TestActivityLogRedactsCredentialsInURLs'` -> NOT_RUN (requires disposable PostgreSQL via `RUXBASE_TEST_URL`; local run exited immediately at `middlewares_log_redact_test.go:19: missing RUXBASE_TEST_URL env variable`)
- Full GitHub Actions PG17/PG18 matrix execution, GoReleaser snapshot container run, and JS SDK integration run -> NOT_RUN locally (no disposable PostgreSQL/Docker CI matrix in this read-only review environment; verified structurally against workflow YAML and base commit).

## Limitations

- This primary review operated strictly read-only without a disposable PostgreSQL 17/18 instance, so database-backed Go tests including `TestActivityLogRedactsCredentialsInURLs` and full CI sharded execution were not run locally.
- Live GitHub Actions runtime behavior (actual wall-clock speedup, cache hit rates, artifact upload/download latency, and GoReleaser container cache ownership behavior) can only be confirmed by the PR's GitHub Actions workflow run.
- Because PR #145 touches critical paths (`.github/*`, `scripts/*`), a separate independent secondary A11 assessment is required in addition to this primary report.

## Verdict

PASS

Candidate commit `41172ccf8beed8b10bec21eb1b3516eabb529749` (tree `c954027711d702b303a60978221b0d6fca3fd73a`) preserves PR #143's exact patch content (identical stable patch-id `5de48e9f7c00a751fb2f1303216b73b1e5522961`), keeps all `v0.43.6` release and `go mod tidy -diff` safeguards intact, maintains every required check name with strict aggregation and full suite coverage, and preserves every security assertion in `apis/middlewares_log_redact_test.go`. All executed offline verification suites completed cleanly.
