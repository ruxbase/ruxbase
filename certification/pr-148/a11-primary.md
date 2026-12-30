# Independent Primary A11 Certification Report — PR #148 (`sync/pocketbase-v0.44.0`)

- **PR:** `#148` (`chore(upstream): synchronize PocketBase v0.43.3 to v0.44.0`)
- **Role:** `primary` (Upstream completeness, PostgreSQL/SQLite/`dbx` independence, version governance, dependency alignment, architecture & PR #131-#146 integrity)
- **Candidate Commit:** `3b6307e6c105d7718bdf515241d424811747ef73`
- **Candidate Tree:** `921ddd9af707ed9f620cc2f5ab14ff549cc62da6`
- **Base Commit (`origin/main`):** `0207ae8d276dba7e47f16a27b1ee099cff25b387`
- **Reviewer Session ID:** `4fa0c78a-4bc1-4836-ac69-e2e666905a3b`
- **Implementer Session ID:** `07c20fc5-431c-4eee-b254-b44501f82907`
- **Checked At (UTC):** `2026-12-30T21:32:14Z`
- **Mode:** Strictly read-only; no files modified.

## Verified Hardening & Upstream Completeness
- All 9 upstream commits (`v0.43.3..v0.44.0`) and 57 upstream entries accounted for in `upstream/ledger/v0.43.3-to-v0.44.0.json` and cumulative `upstream/ledger/v0.40.6-to-v0.44.0.json`.
- `ui/package-lock.json` compared directly against upstream PocketBase `v0.44.0` (`150266e5f3e444a47b2e979ac430dd85dbbdc733`): `only_wt=0, only_pb=0, ver_diffs=0` (`pocketbase 0.30.0`, `vite 8.4.6`, `rolldown 1.6.0`, `postcss 8.5.35`).
- `ui/dist/` rebuilt cleanly: `ui/dist/assets/index-Bf0IdzA9.js` contains `ruxbase v0.44.0-dev`; `ui/dist/assets/index-C-HlVIzC.css` unchanged.
- `scripts/sdk-test.sh` runs both `tests/sdk/js` (`0.29.0`, zero diff vs `0207ae8d`) and `tests/sdk/js-030` (`pocketbase: "0.30.0"`).
- `apis/internal/systemui/templates/oauth2RedirectConfirm.html:26` fixed (`</nav>` -> `</form>`), guarded by `ExpectedContent`/`NotExpectedContent` assertions in `apis/record_auth_with_oauth2_redirect_test.go`; `git grep "</nav>" -- tests/golden/` returned 0 matches; recorded as intentional Ruxbase compatibility correction in `upstream/ledger/v0.43.3-to-v0.44.0.json`, `docs/COMPATIBILITY.md`, and `CHANGELOG.md`.
- `docs/contracts/reference.json`: `checked=57, mismatches=0` (including updated `docs/COMPATIBILITY.md` -> `977f60c39d735f7600b43cc892aa7f3d17f9fd13`).
- `certification/pr-148/` confirmed absent from candidate tree (`git ls-tree HEAD certification/pr-148` empty).
- Zero SQLite patterns (`./scripts/check-sql-patterns.sh`), zero schema migrations, `third_party/dbx` replacement intact (`go.mod:67`), zero diff in Option F (`apis/realtime_cluster.go`), `core/rls*.go`, `core/cluster/`, and `.github/workflows/ci.yml`.
- Presence of `TestV0440TokenKeyChangedConcurrentDBConflictOTP`, `TestV0440TokenKeyChangedNotInRealtimeSyncHTTP`, and `TestV0440ForwardedRealtimeSecFetchSite` (plus test-only helper `apis/cluster_forward_v0440_test.go`) confirmed.

## Tests
- `git rev-parse HEAD HEAD^{tree}` (`3b6307e6c105d7718bdf515241d424811747ef73` / `921ddd9af707ed9f620cc2f5ab14ff549cc62da6`): pass (read-only).
- `git merge-base origin/main HEAD` (`0207ae8d276dba7e47f16a27b1ee099cff25b387`): pass (read-only).
- `git ls-tree HEAD certification/pr-148` (empty): pass (read-only).
- `go mod tidy -diff`: pass (exit 0).
- `python3 scripts/version_alignment_gate.py`: pass (`runtime_version: v0.44.0-dev`, offline).
- `./scripts/check-sql-patterns.sh`: pass (`no SQLite only SQL found`).
- `docs/contracts/reference.json` SHA check (`57/57`): pass.
- `ui/package-lock.json` diff vs upstream `v0.44.0` (`0` diffs): pass.
- Go/PG17/PG18/e2e/SDK runtime suites, `npm audit`, and online `--verify-upstream` were not executed inside this read-only auditor session and remain handled by the coordinator and exact-head GitHub CI.

## Findings
- **Mandatory:** None (`0` blocking findings).
- **Informational (`PRI-148-001`):** `upstream/ledger/v0.43.3-to-v0.44.0.json` records `ruxbase_base_commit: 3169e7fe...` (the original branch point before merging PR #145).

## Limitations
- Strictly read-only audit; `npm audit`, Go/PG17/PG18/e2e/SDK runtime suites (`scripts/sdk-test.sh`), and `version_alignment_gate.py --verify-upstream` were not executed locally by this auditor.
- Exact-head GitHub CI checks on the PR head commit layered on top of `3b6307e6c105d7718bdf515241d424811747ef73` remain required before owner merge.

## Verdict
PASS
