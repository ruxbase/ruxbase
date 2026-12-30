# A11 Secondary Independent Certification Report — PR #142

- **Pull Request:** #142 (`chore(release): recover v0.43.6, tidy go.sum, reserve unpublished v0.43.5`)
- **Role:** Secondary independent read-only reviewer (critical security/integrity/release scope)
- **Candidate Commit:** `1d2196de646e00df1e25a120914331e1afdfe9ca`
- **Candidate Tree:** `5c15e4faab09599a1c13eda225f0f43638e493cb`
- **Merge Base (`main`):** `01deb312399aee7e9b1364c946f7b4b98d79ac9f`
- **Review Timestamp (UTC):** `2026-12-30T17:55:18Z`
- **Session ID:** `a1f2a7e0-3eb5-4a17-822a-e657d6af7058`

## Scope and Independence

This secondary review independently evaluated the exact candidate commit `1d2196de646e00df1e25a120914331e1afdfe9ca` (tree `5c15e4faab09599a1c13eda225f0f43638e493cb`) against merge base `01deb312399aee7e9b1364c946f7b4b98d79ac9f` in a strictly read-only posture. No repository files were edited, committed, pushed, merged, tagged, or published. This session did not participate in implementing the candidate (`implementer_session_ids`: `c82208b0-e50b-413c-83a0-21f35cea46ff`).

All 18 diff entries (23 distinct file paths including the 5 rename-source `ui/dist/assets/*` filenames) were inspected:

- `.github/workflows/ci.yml`
- `.github/workflows/release.yaml`
- `CHANGELOG.md`
- `docs/architecture/decisions/ADR-UPSTREAM-VERSION-ALIGNMENT.md`
- `docs/releases/v0.43.5.md`
- `docs/releases/v0.43.6.md`
- `go.sum`
- `scripts/release_publication_gate.py`
- `scripts/test_release_publication_gate.py`
- `scripts/test_version_alignment_gate.py`
- `scripts/version_alignment_gate.py`
- `ui/dist/assets/index-B62_FP_3.js` (renamed to `ui/dist/assets/index-NrmL0Ugm.js`)
- `ui/dist/assets/pageConfirmEmailChange-Bb4tJAJ2.js` (renamed to `ui/dist/assets/pageConfirmEmailChange-BLW3RCQp.js`)
- `ui/dist/assets/pageConfirmPasswordReset-YU_sWdnL.js` (renamed to `ui/dist/assets/pageConfirmPasswordReset-BztCjaim.js`)
- `ui/dist/assets/pageConfirmVerification-bc7BwoWu.js` (renamed to `ui/dist/assets/pageConfirmVerification-BsBAKwOy.js`)
- `ui/dist/assets/pageInstaller-CTuEc6aR.js` (renamed to `ui/dist/assets/pageInstaller-D-Iszgf6.js`)
- `ui/dist/index.html`
- `upstream/pocketbase.json`

## Security and Integrity Review

### 1. `reserved_unpublished_releases` Governance & Bypass Analysis

Reviewed `scripts/version_alignment_gate.py`, `scripts/release_publication_gate.py`, `upstream/pocketbase.json`, `docs/architecture/decisions/ADR-UPSTREAM-VERSION-ALIGNMENT.md`, and their unit tests:

- **No version skipping:** On the active `major.minor` line, `version_alignment_gate.py` computes `base_floor` across `base`, `published`, `discovered`, and `known_tags`, then enforces that reserved patches above `base_floor` form an exact contiguous integer range `[base_floor + 1, ..., base_floor + k]` and requires the next maintenance release to occupy `floor + 1`. Arbitrary gaps are rejected.
- **No published-status spoofing or `known_tags` pollution:** Reserved entries cannot duplicate `known_tags`, `historical_pre_policy_tags`, or `published_ruxbase_version`, and cannot be selected for publication (`display not in reserved`). `release_publication_gate.py` continues to compute `last_published` strictly from non-draft, non-prerelease immutable aligned GitHub releases and explicitly rejects any non-draft GitHub release matching a reserved tag.
- **Signed-tag verification preserved:** At publication preflight, `release_publication_gate.py` requires every entry in `reserved_unpublished_releases` to remain an annotated tag ref (`type == "tag"`) matching `tag_object`, resolving to `commit`, with GitHub signature verification returning `verified == true`.
- **Schema strictness:** Rejects non-object containers, non-`vX.Y.Z` tags, invalid statuses, missing or malformed 40-hex SHAs (`tag_object`, `commit`, `tree`), invalid `failed_run_url` (pinned to `https://github.com/ruxbase/ruxbase/actions/runs/<digits>`), non-positive or boolean `draft_release_id`, and blank `reason`.
- **Live GitHub API reconciliation for `v0.43.5`:** Independently verified via `gh api`:
  - `refs/tags/v0.43.5` -> annotated tag object `4c42bffd1584d3132b87094a87ff0f1b680c9764`
  - Tag signature `verification.verified`: `true` (`reason: "valid"`, SSH signature)
  - Target commit: `01deb312399aee7e9b1364c946f7b4b98d79ac9f`
  - Target commit tree: `2abd6eba5afdc815b2bbf76851bfa479c41c7a6b`
  - Failed workflow run: `https://github.com/ruxbase/ruxbase/actions/runs/52799847556` (`status: "completed"`, `conclusion: "failure"`)
  - Draft release: `id: 504268411`, `tag_name: "v0.43.5"`, `draft: true`, `published_at: null`
  All values match `upstream/pocketbase.json` verbatim.

### 2. Privacy, Secrets, and Data-Leakage Audit

Scanned all non-bundle added lines across the PR diff for credentials, tokens, private keys, local filesystem paths, internal/LAN IP addresses, and sensitive unpublished draft content. Zero secrets, tokens, internal paths, LAN IPs, or unpublished sensitive material were found in any changed file.

### 3. Go Module Metadata Integrity (`go.sum` and CI/Release Guards)

- Confirmed `go.mod` is completely unchanged (`0` lines modified).
- Confirmed `go.sum` removes exactly 4 stale lines: `ganigeorgiev.com/pocketbase/dbx v1.14.0` (both checksum and `/go.mod` lines, superseded by `replace ganigeorgiev.com/pocketbase/dbx => ./third_party/dbx` in `go.mod`), plus unused zip-archive `h1:` lines for `github.com/go-sql-driver/mysql v1.4.1` and `google.golang.org/appengine v1.6.5` (their `/go.mod` entries remain intact).
- Confirmed `go mod tidy -diff` exits `0` with no output on Go `1.27.0`.
- Confirmed `.github/workflows/ci.yml` adds `go mod tidy -diff` in `build` and `.github/workflows/release.yaml` adds `go mod tidy -diff` plus a clean tracked-worktree assertion before draft creation.

### 4. Release Notes, Backup Instructions, and Dashboard Bundle Verification

- **Backup instructions (`SEC-141-001` resolved):** Verified `apis/backup.go` registers `POST /api/backups` (superuser-gated), `ui/src/router.js` registers `#/settings/backups` (superuser-only), `deploy/single-vps/backup.sh` exists and calls the API with off-host copy and checksum checks, and no `backup` CLI subcommand exists under `cmd/` or `examples/base/`. Both `docs/releases/v0.43.5.md` and `docs/releases/v0.43.6.md` accurately state these mechanisms.
- **Operating envelope accuracy:** `docs/releases/v0.43.6.md` explicitly scopes qualification to the bounded single-node Linux `amd64` / PostgreSQL 18 / NVMe envelope, preserves prior overload failures and the minor post-run summary gap, notes `v0.44.0` is not integrated, and makes no claim of unrestricted or multi-instance production readiness. Verified zero `.go` or `go.mod` differences between `d6b4755b4cf4c099393be91627b4403e0158a773` and candidate `1d2196de646e00df1e25a120914331e1afdfe9ca`. All referenced repository paths exist.
- **Dashboard bundle (`ui/dist/`):** Normalized comparison of all 5 renamed JS chunks against `01deb312399aee7e9b1364c946f7b4b98d79ac9f` shows:
  - 4 page chunks (`pageConfirmEmailChange`, `pageConfirmPasswordReset`, `pageConfirmVerification`, `pageInstaller`) are byte-for-byte identical after normalizing chunk hashes.
  - `index-B62_FP_3.js` -> `index-NrmL0Ugm.js` (665,710 bytes each) differs in exactly 1 character: ``label:`ruxbase v0.43.5` `` -> ``label:`ruxbase v0.43.6` ``.
  - `ui/dist/index.html` updates only the module script reference to `./assets/index-NrmL0Ugm.js`.

## Tests Executed

| Command | Outcome | Notes |
| --- | --- | --- |
| `PYTHONPATH=scripts python3 -m unittest scripts/test_version_alignment_gate.py scripts/test_release_publication_gate.py scripts/test_release_identity.py scripts/test_agent_certification_gate.py` | pass | 110 tests ran in 0.158s, OK |
| `python3 scripts/version_alignment_gate.py` | pass | `{"status": "PASS", "runtime_version": "v0.43.6", "upstream_verified": false}` |
| `go mod tidy -diff` | pass | exit 0, empty diff (`go1.27.0 darwin/arm64`) |
| `gh api` live verification of `v0.43.5` ref/tag/commit/release/run and PR #142 metadata | pass | Exact match with `upstream/pocketbase.json` and candidate state |
| Full Go / PostgreSQL 17 & 18 CI suite and `release-qualification.yml` | not_run | Read-only secondary review; zero `.go` or `go.mod` changes since `d6b4755b`; covered by canonical GitHub Actions workflows |
| `python3 scripts/version_alignment_gate.py --verify-upstream` | not_run | Not required for this secondary metadata/security check; verified locally without network upstream fetch |

## Findings

- **`SEC-142-INFO-001` (info, non-mandatory, open):** `scripts/release_publication_gate.py` validates `tag_object`, `commit`, and `verification.verified` for each `reserved_unpublished_releases` entry against GitHub API, and rejects any published release matching the reserved tag, but does not cross-check the recorded `tree` field against `git/commits/{commit}.tree.sha` or validate `draft_release_id`/`failed_run_url` via GitHub API. Defense-in-depth enhancement only; all recorded `v0.43.5` values were independently verified to match live GitHub API.
- **`SEC-142-INFO-002` (info, non-mandatory, open):** `scripts/version_alignment_gate.py` enforces patch contiguity for `reserved_unpublished_releases` only on the active `major.minor` line and does not require `rentry["base_version"]` to appear in `known_tags`. Not exploitable at publication time because `release_publication_gate.py` requires a live verified signed annotated GitHub tag object matching the recorded `tag_object` and `commit`.

No critical, high, medium, or mandatory findings remain open.

## Limitations

- This secondary review operated strictly read-only on the local worktree and read-only GitHub API metadata; it did not execute GoReleaser, PostgreSQL 17/18 integration suites, dashboard rebuilds from scratch, or `release-qualification.yml`.
- Upstream PocketBase live-range verification (`--verify-upstream`) was not re-executed during this secondary pass.
- Runtime qualification results cited in `docs/releases/v0.43.6.md` rely on unchanged Go code relative to `d6b4755b4cf4c099393be91627b4403e0158a773`, which was verified via `git diff --stat -- '*.go' 'go.mod'` (empty).
- Final publication still requires separate post-merge CI, `release-qualification.yml`, primary A11 review, passing `agent-certification` status check, and explicit owner authorization.

## Verdict

PASS

PR #142 is approved from the secondary independent security, integrity, and release-governance perspective for exact candidate commit `1d2196de646e00df1e25a120914331e1afdfe9ca` (tree `5c15e4faab09599a1c13eda225f0f43638e493cb`). Both recorded observations are informational and non-mandatory.
