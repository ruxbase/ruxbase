# Independent Primary A11 Certification Report — PR #148 (`sync/pocketbase-v0.44.0`)

- **PR:** `#148` (`chore(upstream): synchronize PocketBase v0.43.3 to v0.44.0`)
- **Role:** `primary` (Upstream completeness, PostgreSQL/SQLite/`dbx` independence, version governance, dependency alignment, architecture & PR #131-#149 integrity)
- **Candidate Commit:** `4d51fca9db46142460ae95aa17aad086857137e4`
- **Candidate Tree:** `f49e0e5721ac7438e58100678450dc5c61adc7d1`
- **Base Commit (`origin/main`):** `86768f34575e5b587fc9a04a29b313247e7e8882`
- **Reviewer Session ID:** `4fa0c78a-4bc1-4836-ac69-e2e666905a3b`
- **Implementer Session ID:** `07c20fc5-431c-4eee-b254-b44501f82907`
- **Checked At (UTC):** `2026-12-31T03:55:12Z`
- **Mode:** Strictly read-only; no files modified.

## Verified Delta & Merge Integrity
- Delta `3c6da743..4d51fca9db46142460ae95aa17aad086857137e4`: single-package transitive lockfile bump `node_modules/js-yaml` `4.3.2` -> `4.3.3` (+3/-3 lines in `website/package-lock.json`) with updated `resolved` URL (`js-yaml-4.3.3.tgz`) and `sha512` integrity digest, resolving newly published high-severity advisory `GHSA-2xrw-5p2q-h55j` that blocked `docs-build-candidate`'s required `build` check on `1aad3ec4`.
- `certification/pr-148/` confirmed absent from candidate tree (`git ls-tree HEAD certification/pr-148` empty) so evidence is strictly added on top.
- All prior PR #148 and PR #149 invariants remain intact: 9 upstream commits (`v0.43.3..v0.44.0`), 57 upstream entries, `ui/package-lock.json` exact upstream `v0.44.0` parity, dual JS SDK (`0.29.0` + `0.30.0`), `oauth2RedirectConfirm.html:26` fix, `docs/contracts/reference.json` 57/57, `third_party/dbx`, Option F, and clean zero-conflict PR #149 merge (`86768f34575e5b587fc9a04a29b313247e7e8882`).

## Tests
- `git rev-parse HEAD HEAD^{tree}` (`4d51fca9db46142460ae95aa17aad086857137e4` / `f49e0e5721ac7438e58100678450dc5c61adc7d1`): pass (read-only).
- `git merge-base origin/main HEAD` (`86768f34575e5b587fc9a04a29b313247e7e8882`): pass (read-only).
- `git ls-tree HEAD certification/pr-148` (empty): pass (read-only).
- `git diff --stat 3c6da743..4d51fca9db46142460ae95aa17aad086857137e4` and `git diff 3c6da743..4d51fca9db46142460ae95aa17aad086857137e4 -- website/package-lock.json`: pass (read-only, 1 package bumped).
- Prior read-only checks on unchanged code (`3c6da743`): `go mod tidy -diff`, `version_alignment_gate.py`: pass.
- `npm --prefix website audit`, Go/PG/SDK suites, and exact-head GitHub CI remain handled by GitHub CI.

## Findings
- **Mandatory:** None (`0` blocking findings).
- **Informational (`PRI-148-001`):** `upstream/ledger/v0.43.3-to-v0.44.0.json` records `ruxbase_base_commit: 3169e7fe...` (the original branch point before merging PR #145).

## Limitations
- Strictly read-only delta verification; `npm --prefix website audit`, Go/PG/SDK suites, and CI run on `1aad3ec4` were not executed locally by this auditor.
- Exact-head GitHub CI checks on the PR head commit layered on top of `4d51fca9db46142460ae95aa17aad086857137e4` remain required before merge.

## Verdict
PASS
