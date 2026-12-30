# Independent Primary A11 Certification Report — PR #148 (`sync/pocketbase-v0.44.0`)

- **PR:** `#148` (`chore(upstream): synchronize PocketBase v0.43.3 to v0.44.0`)
- **Role:** `primary` (Upstream completeness, PostgreSQL/SQLite/`dbx` independence, version governance, architecture & PR #131–#145 integrity)
- **Candidate Commit:** `5d487029fae795295ea63fc0e16baa4eb233bd53`
- **Candidate Tree:** `bd6b8e68fccdc5fde1b4e5374ddf7161c4b992e2`
- **Base Commit (`origin/main`):** `0207ae8d276dba7e47f16a27b1ee099cff25b387`
- **Reviewer Session ID:** `4fa0c78a-4bc1-4836-ac69-e2e666905a3b`
- **Implementer Session ID:** `07c20fc5-431c-4eee-b254-b44501f82907`
- **Mode:** Strictly read-only; no files modified.

## Findings & Resolution History
- Initial audit on `e6e6baf7` flagged 3 mandatory CI blockers (`THIRD-PARTY-LICENSES/`, `scripts/test_version_alignment_gate.py`, `scripts/test_upstream_monitor.py`) and 2 non-mandatory doc items (`CHANGELOG.md:13`, `UPSTREAM.md`). All 5 were resolved cleanly in `6799fba1` (`PASS`).
- Final 2-file CI-fix delta `6799fba1..29e2dc5c`:
  1. `tests/golden/api/apis/TestRecordCrudSuperuserUpdate/superusers_auth.json`: verified genuine (`apis/record_crud_superuser_test.go:268-316` updates superuser email, rotating `tokenKey` and emitting `tokenKeyChanged: true`).
  2. `docs/benchmarks/ai-retrieval-questions.json:58`: updated `"PocketBase v0.43.3 REST API"` to `"PocketBase v0.44.0 REST API"`, matching `docs/COMPATIBILITY.md:29`.
- `docs/contracts/reference.json`: all 57/57 evidence blob SHAs match.
- Residual informational note: `upstream/ledger/v0.43.3-to-v0.44.0.json` records `ruxbase_base_commit: 3169e7fe...` (`v0.43.6`, the actual branch point `2170392d^1`), prior to the clean merge of PR #145 (`d794b29c`).

## Verified Areas
- All 9 upstream commits (`v0.43.3..v0.44.0`) and 57 changed files accounted for in both `upstream/ledger/v0.43.3-to-v0.44.0.json` and cumulative `upstream/ledger/v0.40.6-to-v0.44.0.json`.
- Zero SQLite patterns (`./scripts/check-sql-patterns.sh`), zero schema migrations, `third_party/dbx` replacement intact (`go.mod:67`), `modernc.org/sqlite` confined to `cmd/ruxbase-import`.
- Zero diff in `apis/realtime_cluster.go` (Option F), `core/rls*.go`, `core/cluster/`, `migrations/`, `.github/workflows/ci.yml`, `scripts/ci_test_shards.py`, `scripts/check_ci_aggregate.py`.
- `upstream/pocketbase.json` preserves `reserved_unpublished_releases.v0.43.5`, adopts `published_ruxbase_version: "v0.43.6"` (from merged PR #146), `integration_status: "in_progress"`, `release_qualification_status: "candidate_pending_human_approval"`.
- `UPSTREAM.lock.json`, `UPSTREAM.md`, `CHANGELOG.md`, `ui/.env` dynamic `PB_VERSION`, `ui/dist` (`ruxbase v0.44.0-dev`), and `THIRD-PARTY-LICENSES/` are aligned.

## Checks Executed (Read-Only)
- `git rev-parse HEAD HEAD^{tree}`: PASS
- `python3 scripts/version_alignment_gate.py`: PASS (`runtime_version: v0.44.0-dev`, offline)
- `go mod tidy -diff`: PASS
- `docs/contracts/reference.json` SHA check: PASS (`57/57`)
- `python3 -m unittest discover -s scripts -p 'test_*.py'` (on `6799fba1`): `466/469` PASS (only 3 pre-existing macOS `missing timeout` failures in `test_audit10_vps_runner.py`, unrelated).

## Limitations
- Go/PG17/PG18 runtime tests, `make test-accept`, `make lint`, `tests/e2e/...`, JS SDK suite, and online `version_alignment_gate.py --verify-upstream` were not executed locally by this auditor; exact-head GitHub CI remains required.

## Verdict
**PASS**
