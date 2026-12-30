# A11 Primary Certification Review — Ruxbase PR #141 (`chore(release): prepare v0.43.5`)

- **Role:** Primary independent read-only A11 certification reviewer
- **PR:** #141 (`chore(release): prepare v0.43.5`)
- **Branch:** `release/v0.43.5`
- **Candidate Commit:** `ec5f533cd0aa58befb2e78c7687fe71c09c276b6`
- **Candidate Tree:** `90d5711cab7250889271734b79449a8aeb6d516e`
- **Base Commit (`origin/main`):** `d6b4755b4cf4c099393be91627b4403e0158a773`
- **Reviewer Session ID:** `0770df78-efcf-46bd-8d83-53d931e97469`
- **Model:** Antigravity (Google DeepMind; exact model variant not exposed to runtime)
- **Independence:** `participated_in_implementation: false`, `read_only: true` (no source edits, no pushes; output written solely under `/Users/abdullahzaher/Downloads/Ruxbase-PR141-a11/`)
- **Verdict:** **PASS** (0 mandatory/blocking findings; 5 informational non-blocking notes)

## 1. Candidate Identity & Diff Scope

Verified directly in `/Users/abdullahzaher/ruxbase/.claude/worktrees/agent-afa93ff9b28c185d8`:

- `git rev-parse HEAD HEAD^{tree} origin/main` matched:
  - `HEAD`: `ec5f533cd0aa58befb2e78c7687fe71c09c276b6`
  - `HEAD^{tree}`: `90d5711cab7250889271734b79449a8aeb6d516e`
  - `origin/main`: `d6b4755b4cf4c099393be91627b4403e0158a773`
- Clean working tree on `release/v0.43.5...origin/release/v0.43.5`.
- `git diff --name-status origin/main..HEAD` touches exactly 9 files (121 insertions, 10 deletions):
  - `M CHANGELOG.md`
  - `A docs/releases/v0.43.5.md`
  - `R099 ui/dist/assets/index-ZLKSIWii.js` -> `ui/dist/assets/index-B62_FP_3.js`
  - `R097 ui/dist/assets/pageConfirmEmailChange-D1AGUVBL.js` -> `ui/dist/assets/pageConfirmEmailChange-Bb4tJAJ2.js`
  - `R097 ui/dist/assets/pageConfirmPasswordReset-CDTEbYh7.js` -> `ui/dist/assets/pageConfirmPasswordReset-YU_sWdnL.js`
  - `R096 ui/dist/assets/pageConfirmVerification-BkXr12nC.js` -> `ui/dist/assets/pageConfirmVerification-bc7BwoWu.js`
  - `R098 ui/dist/assets/pageInstaller-CKYQoffN.js` -> `ui/dist/assets/pageInstaller-CTuEc6aR.js`
  - `M ui/dist/index.html`
  - `M upstream/pocketbase.json`
- Zero Go, SQL, migration, workflow, script, governance, or `ui/src` changes.

**Result:** PASS.

## 2. `upstream/pocketbase.json` Integrity

Verified via `git diff origin/main..HEAD -- upstream/pocketbase.json` and full file read. Only three fields changed:

| Field | Before (`origin/main`) | After (`HEAD`) |
| --- | --- | --- |
| `ruxbase_maintenance_revision` | `1` | `2` |
| `ruxbase_display_version` | `"v0.43.4"` | `"v0.43.5"` |
| `release_qualification_status` | `"published"` | `"qualified_for_release"` |

Preserved unchanged:
- `ruxbase_base_version`: `"v0.43.3"`
- `integrated_version`: `"v0.43.3"`
- `integrated_commit`: `"4149fda8c52905f09fdfc8e8265aa56c3f057016"`
- `integrated_tree`: `"009548e093772d9913597301199c860de4ca0cb6"`
- `published_ruxbase_version`: `"v0.43.4"`
- `published_upstream_baseline`: `"v0.43.3"`
- `latest_discovered_upstream_version`: `"v0.43.3"`
- `last_reviewed_upstream_version`: `"v0.43.3"`
- `last_certified_upstream_version`: `"v0.43.3"`
- `last_merged_upstream_version`: `"v0.43.3"`
- `integration_status`: `"idle"`

Upstream baseline is not prematurely advanced.

**Result:** PASS.

## 3. Rebuilt Dashboard (`ui/dist/*`)

- `ui/dist/assets/index-B62_FP_3.js` contains exact string `ruxbase v0.43.5` (count: 1) and zero occurrences of `v0.43.4`.
- Byte-level normalized diff vs `origin/main`:
  - `index-B62_FP_3.js` is 100% byte-identical to `origin/main:ui/dist/assets/index-ZLKSIWii.js` after replacing `ruxbase v0.43.4` -> `ruxbase v0.43.5` and the 4 renamed lazy-chunk filenames (`pageConfirmEmailChange`, `pageConfirmPasswordReset`, `pageConfirmVerification`, `pageInstaller`).
  - All 4 renamed `page*.js` chunks are 100% byte-identical after replacing `index-ZLKSIWii.js` -> `index-B62_FP_3.js`.
  - `ui/dist/index.html` only updates the `<script type="module">` reference from `./assets/index-ZLKSIWii.js` to `./assets/index-B62_FP_3.js`.

**Result:** PASS.

## 4. `docs/releases/v0.43.5.md` Template & Accuracy Audit

- **Section 5 template compliance (`docs/releases/RELEASE-PROCESS.md`):** All header fields (`Ruxbase Release Version`, `Ruxbase Base Version`, `Ruxbase Maintenance Revision`, `Qualified PocketBase Upstream Baseline` with 40-hex commit/tree, `Ancestor Baseline` with 40-hex commit, `Commit Provenance Ledger`) and all six required sections (`Inherited Upstream Improvements & Fixes`, `Adapted PostgreSQL, RLS & Architecture Changes`, `Ruxbase-Specific Fixes (Runtime, Security, Maintenance)`, `Schema, Migration & Compatibility Notes`, `Verification & Certification Evidence`, `Known Limitations & Non-Goals`) are present in order.
- **Bounded operating envelope:** Explicitly bounded to single Linux `amd64` instance, `500 RPS` mixed HTTP (`70%` read, `20%` update, `5%` create, `5%` delete), `24` authenticated SSE subscribers, `30` minutes (`900,000` measured requests; `30 * 60 * 500 = 900,000`), `4` shared physical CPU cores, `8 GiB` combined RAM (`2 GiB` app / `6 GiB` PostgreSQL), durable local NVMe SSD, `DefaultDataMaxOpenConns = 20` (confirmed at `core/base.go:45`), PostgreSQL 18 perf / PostgreSQL 17 & 18 correctness. Out-of-scope claims are explicitly excluded.
- **Historical failures preserved:**
  - `1,751.47 RPS` `B14 constant` failure on `37072203` (`1,677` client-side `-2` delete-queue exhaustions, `0` HTTP 4xx/5xx, `2 s` write-wait ceiling, `84.5%` undelivered events).
  - `1,000 RPS` overload (`27.93 ms` realtime P95 > `25 ms` target) and recovery at `500 RPS` on `d6b4755b`.
  - Primary 30-minute post-run Python `NameError` DB row-count / `pgTempFiles` / `app.log` gap on `01-primary-500rps-30m`.
  - Original C8 `B12`/`B14` failures on `dc73b0ad` and HDD/Contabo VPS admission failures.
- **Observer privilege requirement:** Explicitly documents table-level `UPDATE` requirement on `public._realtime_events` (both under `Schema, Migration & Compatibility Notes` with `has_table_privilege` verification SQL in the upgrade steps, and in the `Operator Readiness Checklist`).
- **Upstream `v0.44.0` deferral:** Explicitly notes PocketBase `v0.44.0` (published `2026-12-29`) is not integrated in `v0.43.5`.
- **No unrestricted production claims:** The only occurrence of `unrestricted`, `unlimited`, or `production readiness` is the explicit disclaimer on line 12.
- **Sensitive-data / private-draft scan:** Zero CVSS vectors, PoCs, unpublished advisory text, LAN IPs (`10.*`, `192.168.*`, `172.16–31.*`), serial numbers, private keys, or tokens detected.
- **Repo-verifiable references:** Confirmed existence of `migrations/1763300000_ruxbase_storage_owner_index.go` (sole new migration since `v0.43.4` / `bccd8c5d`; zero migrations since `37072203`), `docs/public/operations/single-vps.md`, `deploy/single-vps`, `scripts/check-orphaned-relations.sql`, `upstream/ledger/v0.40.6-to-v0.43.3.json`, `certification/pr-140`, `docs/releases/v0.43.4.md`, `docs/COMPATIBILITY.md`, `docs/REALTIME.md`, `scripts/release_publication_gate.py`, and `connectEvent.MaxTimeout = 30 * time.Minute` (`apis/realtime.go:105`).

**Result:** PASS.

## 5. `CHANGELOG.md` Audit

`git diff origin/main..HEAD -- CHANGELOG.md` inserts exactly 4 lines: `No unreleased changes.`, a blank line, `## v0.43.5`, and a blank line. All existing entries under the former `## Unreleased` heading are preserved verbatim without deletion or distortion.

**Result:** PASS.

## 6. Automated Gates Executed

| Command | Exit | Result |
| --- | --- | --- |
| `python3 scripts/version_alignment_gate.py` | 0 | `{"status": "PASS", "runtime_version": "v0.43.5", "upstream_verified": false}` |
| `python3 scripts/version_alignment_gate.py --snapshot-version` | 0 | `0.43.5-snapshot` |
| `PYTHONPATH=scripts python3 -m unittest scripts/test_version_alignment_gate.py scripts/test_release_publication_gate.py scripts/test_release_identity.py` | 0 | `Ran 68 tests in 0.078s` — `OK` |

## 7. Findings

Zero mandatory or blocking findings. Informational notes:

- **PRI-141-001 (info, non-blocking, open):** `docs/releases/v0.43.5.md:59` groups `(PR #123–#130)` under operations/restore hardening; PR #128 in that range was `fix/realtime-recovery` (detailed in `CHANGELOG.md`, omitted from the short bullet label). PRs #123–#126 are likewise summarized at high level in `docs/releases/v0.43.5.md` and detailed in `CHANGELOG.md`. Accurate overall; no misleading claim.
- **PRI-141-002 (info, non-blocking, open):** `CHANGELOG.md:5` uses heading `## v0.43.5` while `CHANGELOG.md:154` uses `## Ruxbase v0.43.4` (minor formatting inconsistency; harmless).
- **PRI-141-003 (info, non-blocking, open):** Off-repo artifacts cited in `docs/releases/v0.43.5.md` (binary SHA-256 `ec947fb447e940991579924c46544347fb903ea3d154ca57659688fb9a1b4cdd`, post-merge CI run `52750893028`, exact LPQ latency/memory/disk-probe figures, and upstream `v0.44.0` release date `2026-12-29`) were not independently re-measured or fetched from this read-only local review. `scripts/release_publication_gate.py` enforces exact post-merge CI and `release-qualification.yml` verification against the eventual merge commit.
- **PRI-141-004 (info, non-blocking, open):** `upstream/pocketbase.json` keeps `latest_discovered_upstream_version: "v0.43.3"` while `docs/releases/v0.43.5.md` notes upstream PocketBase `v0.44.0` (`2026-12-29`). Acceptable for maintenance release prep so upstream discovery state changes are not mixed into the release-prep PR.
- **PRI-141-005 (info, non-blocking, open):** `docs/releases/v0.43.5.md` uses `https://github.com/ruxbase/ruxbase/blob/v0.43.5/...` for repo links and `go get github.com/AbdullahZaher/ruxbase@v0.43.5` for Go module pin (confirmed `go.mod` module path is `github.com/AbdullahZaher/ruxbase`). Matches `docs/releases/v0.43.4.md` verbatim.

## 8. Limitations

- `scripts/version_alignment_gate.py --verify-upstream` was not executed (no network check performed in this review).
- No Go build/tests, dashboard rebuild (`npm run build`), or PostgreSQL tests were run because zero Go, SQL, migration, workflow, script, or `ui/src` files changed and `ui/dist/*` changes were verified byte-for-byte against `origin/main` modulo version string and chunk hashes.
- External CI runs, GitHub Release settings, signed artifacts, and private LPQ raw logs were outside local worktree access.
- `scope.critical=true`; an independent secondary A11 certification record should accompany this primary review per release-preparation policy.
- Exact underlying model variant string is not exposed to runtime metadata and is recorded truthfully without guessing.

## Verdict

PASS
