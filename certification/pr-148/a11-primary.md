# Independent Primary A11 Certification Report — PR #148 (`sync/pocketbase-v0.44.0`)

- **PR:** `#148` (`chore(upstream): synchronize PocketBase v0.43.3 to v0.44.0`)
- **Role:** `primary` (Upstream completeness, PostgreSQL/SQLite/`dbx` independence, version governance, dependency alignment, architecture & PR #131-#146 integrity)
- **Candidate Commit:** `5b85a3af5d96c4b815b4c9222d6439f890fe9613`
- **Candidate Tree:** `6ae7ea332013828c6c5960b028f3df1a4dd862b6`
- **Base Commit (`origin/main`):** `0207ae8d276dba7e47f16a27b1ee099cff25b387`
- **Reviewer Session ID:** `4fa0c78a-4bc1-4836-ac69-e2e666905a3b`
- **Implementer Session ID:** `07c20fc5-431c-4eee-b254-b44501f82907`
- **Checked At (UTC):** `2026-12-30T21:47:19Z`
- **Mode:** Strictly read-only; no files modified.

## Verified Hardening & Delta Summary
- All 9 upstream commits (`v0.43.3..v0.44.0`) and 57 upstream entries accounted for in `upstream/ledger/v0.43.3-to-v0.44.0.json` and cumulative `upstream/ledger/v0.40.6-to-v0.44.0.json`.
- `ui/package-lock.json` aligned identically to upstream PocketBase `v0.44.0` (`only_wt=0, only_pb=0, ver_diffs=0`: `pocketbase 0.30.0`, `vite 8.4.6`, `rolldown 1.6.0`, `postcss 8.5.35`); `ui/dist/` rebuilt preserving `ruxbase v0.44.0-dev`.
- `scripts/sdk-test.sh` runs both `tests/sdk/js` (`0.29.0`, zero diff vs `0207ae8d`) and `tests/sdk/js-030` (`pocketbase: "0.30.0"`).
- `apis/internal/systemui/templates/oauth2RedirectConfirm.html:26` fixed (`</nav>` -> `</form>`), guarded by test assertions, recorded in `upstream/ledger/v0.43.3-to-v0.44.0.json`, `docs/COMPATIBILITY.md`, and `CHANGELOG.md`.
- `docs/contracts/reference.json`: `checked=57, mismatches=0`.
- Zero SQLite patterns (`./scripts/check-sql-patterns.sh`), zero schema migrations, `third_party/dbx` replacement intact (`go.mod:67`), zero diff in Option F (`apis/realtime_cluster.go`), `core/rls*.go`, `core/cluster/`, and `.github/workflows/ci.yml`.
- Delta `3b6307e6..5b85a3af`: single-line `unconvert` cleanup in `apis/record_v0440_regression_test.go:466` (`int64((5 * time.Second).Milliseconds())` -> `(5 * time.Second).Milliseconds()`, semantically identical) and removal of `certification/pr-148/` (`CERT_PRESENT=0`).

## Tests
- `git rev-parse HEAD HEAD^{tree}` (`5b85a3af5d96c4b815b4c9222d6439f890fe9613` / `6ae7ea332013828c6c5960b028f3df1a4dd862b6`): pass (read-only).
- `git merge-base origin/main HEAD` (`0207ae8d276dba7e47f16a27b1ee099cff25b387`): pass (read-only).
- `git ls-tree HEAD certification/pr-148` (empty): pass (read-only).
- `git diff 3b6307e6..5b85a3af -- apis/record_v0440_regression_test.go`: pass (read-only, 1 line changed).
- Prior read-only checks on unchanged code (`3b6307e6`): `go mod tidy -diff`, `version_alignment_gate.py`, `check-sql-patterns.sh`, `reference.json` (`57/57`), `ui/package-lock.json` parity (`0` diffs): pass.
- `golangci-lint`, Go/PG/SDK runtime tests, and exact-head GitHub CI were not run locally inside this read-only auditor session and remain handled by GitHub CI.

## Findings
- **Mandatory:** None (`0` blocking findings).
- **Informational (`PRI-148-001`):** `upstream/ledger/v0.43.3-to-v0.44.0.json` records `ruxbase_base_commit: 3169e7fe...` (the original branch point before merging PR #145).

## Limitations
- Strictly read-only audit; `golangci-lint`, `npm audit`, Go/PG17/PG18/e2e/SDK runtime suites, and `version_alignment_gate.py --verify-upstream` were not executed locally by this auditor.
- Exact-head GitHub CI checks on the PR head commit layered on top of `5b85a3af5d96c4b815b4c9222d6439f890fe9613` remain required before owner merge.

## Verdict
PASS
