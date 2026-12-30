# Independent Primary A11 Certification Report — PR #148 (`sync/pocketbase-v0.44.0`)

- **PR:** `#148` (`chore(upstream): synchronize PocketBase v0.43.3 to v0.44.0`)
- **Role:** `primary` (Upstream completeness, PostgreSQL/SQLite/`dbx` independence, version governance, architecture & PR #131-#146 integrity)
- **Candidate Commit:** `be2a2a1fe6c55dd7644dd63a6b06f3fadb9e3a45`
- **Candidate Tree:** `cde74ac3e14e249d4b6a0932a4770f593df6c01a`
- **Base Commit (`origin/main`):** `0207ae8d276dba7e47f16a27b1ee099cff25b387`
- **Reviewer Session ID:** `4fa0c78a-4bc1-4836-ac69-e2e666905a3b`
- **Implementer Session ID:** `07c20fc5-431c-4eee-b254-b44501f82907`
- **Checked At (UTC):** `2026-12-30T21:13:36Z`
- **Mode:** Strictly read-only; no files modified.

## Findings & Resolution History
- Initial audit on `e6e6baf7` flagged 3 mandatory CI blockers (`THIRD-PARTY-LICENSES/`, `scripts/test_version_alignment_gate.py`, `scripts/test_upstream_monitor.py`) and 2 non-mandatory doc items (`CHANGELOG.md:13`, `UPSTREAM.md`). All 5 were resolved cleanly in `6799fba1`.
- CI-fix delta `6799fba1..29e2dc5c` (`superusers_auth.json` and `docs/benchmarks/ai-retrieval-questions.json:58`) verified genuine and aligned with `docs/COMPATIBILITY.md:29`.
- Clean merge of `origin/main` (`0207ae8d`, PR #146) into `5d487029` preserved `v0.44.0` candidate fields, `reserved_unpublished_releases.v0.43.5`, and adopted `published_ruxbase_version: "v0.43.6"`.
- Delta `5d487029..be2a2a1f` cleanly removed `certification/pr-148/` from the candidate tree (`git ls-tree HEAD certification/pr-148` empty) so evidence is strictly added on top of the candidate, and added `TestV0440TokenKeyChangedErrRecordChangedOTP` to `apis/record_v0440_regression_test.go` (+77 lines; covers `errors.Is(err, core.ErrRecordChanged)` at `apis/record_auth_with_otp.go:110-114`).
- `docs/contracts/reference.json`: all 57/57 evidence blob SHAs match.
- Residual informational notes (`PRI-148-001`): `upstream/ledger/v0.43.3-to-v0.44.0.json` records `ruxbase_base_commit: 3169e7fe...` (`v0.43.6`, the actual branch point `2170392d^1`), prior to merging PR #145 (`d794b29c`). `TestV0440TokenKeyChangedErrRecordChangedOTP` injects `core.ErrRecordChanged` deterministically via `OnRecordValidate` rather than a live concurrent DB race.

## Verified Areas
- All 9 upstream commits (`v0.43.3..v0.44.0`) and 57 changed files accounted for in both `upstream/ledger/v0.43.3-to-v0.44.0.json` and cumulative `upstream/ledger/v0.40.6-to-v0.44.0.json`.
- Zero SQLite patterns (`./scripts/check-sql-patterns.sh`), zero schema migrations, `third_party/dbx` replacement intact (`go.mod:67`), `modernc.org/sqlite` confined to `cmd/ruxbase-import`.
- Zero diff in `apis/realtime_cluster.go` (Option F), `core/rls*.go`, `core/cluster/`, `migrations/`, `.github/workflows/ci.yml`, `scripts/ci_test_shards.py`, `scripts/check_ci_aggregate.py`.
- `UPSTREAM.lock.json`, `upstream/pocketbase.json`, `UPSTREAM.md`, `CHANGELOG.md`, `ui/.env` dynamic `PB_VERSION`, `ui/dist` (`ruxbase v0.44.0-dev`), and `THIRD-PARTY-LICENSES/` are aligned.

## Tests
- `git rev-parse HEAD HEAD^{tree}` (`be2a2a1fe6c55dd7644dd63a6b06f3fadb9e3a45` / `cde74ac3e14e249d4b6a0932a4770f593df6c01a`): pass (read-only).
- `git merge-base HEAD origin/main` (`0207ae8d276dba7e47f16a27b1ee099cff25b387`): pass (read-only).
- `git diff 5d487029..be2a2a1f --stat` and `git ls-tree HEAD certification/pr-148` (empty): pass (read-only).
- `python3 scripts/version_alignment_gate.py`: pass (`runtime_version: v0.44.0-dev`, offline).
- `go mod tidy -diff` (from prior audit, unchanged since): pass.
- `docs/contracts/reference.json` SHA check (57/57, unchanged since): pass.
- Go/`-race`/PG17/PG18/e2e/SDK suites, `make lint`, online `--verify-upstream`, and exact-head GitHub CI were not executed inside this read-only auditor session and remain handled by the coordinator and GitHub CI.

## Limitations
- Strictly read-only audit; Go/PG17/PG18/make lint/make test-accept/e2e/SDK suites and online `--verify-upstream` were not executed locally by this auditor.
- Exact-head GitHub CI remains required before owner merge.

## Verdict
PASS
