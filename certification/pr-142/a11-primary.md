# A11 Primary Independent Certification Report — Ruxbase PR #142

- **Pull Request:** `#142` (`chore(release): recover v0.43.6, tidy go.sum, reserve unpublished v0.43.5`)
- **Role:** Primary independent read-only certification reviewer (`A11`)
- **Candidate Commit:** `1d2196de646e00df1e25a120914331e1afdfe9ca`
- **Candidate Tree:** `5c15e4faab09599a1c13eda225f0f43638e493cb`
- **Merge Base (`origin/main`):** `01deb312399aee7e9b1364c946f7b4b98d79ac9f`
- **Branch:** `release/v0.43.6` (clean working tree before and after inspection)
- **Reviewer Session ID:** `1b5312a1-bdb8-4a66-bf93-65eff88335c2`
- **Implementer Session ID:** `c82208b0-e50b-413c-83a0-21f35cea46ff`
- **Scope:** Critical (`true`) — modifies `.github/workflows/*`, `scripts/*`, `docs/releases/*`, and `go.sum`

## Scope and Candidate Verification

Verified directly in read-only worktree `/Users/abdullahzaher/ruxbase/.claude/worktrees/agent-afa93ff9b28c185d8`:

- `HEAD` matches `1d2196de646e00df1e25a120914331e1afdfe9ca`.
- `HEAD^{tree}` matches `5c15e4faab09599a1c13eda225f0f43638e493cb`.
- `origin/main` and the parent of `HEAD` both match `01deb312399aee7e9b1364c946f7b4b98d79ac9f`.
- Working tree is clean (`## release/v0.43.6...origin/release/v0.43.6`, no modified or untracked files before or after running checks).
- Candidate commit timestamp is `2026-12-30T20:53:34+03:00` (`2026-12-30T17:53:34Z`).
- `git diff --name-status -M 01deb312399aee7e9b1364c946f7b4b98d79ac9f..1d2196de646e00df1e25a120914331e1afdfe9ca` contains 18 entries covering 23 unique file paths including all 5 rename-source `ui/dist/assets/*` filenames. All 23 paths were inspected.

## Review Summary

### 1. Version Alignment Gate (`scripts/version_alignment_gate.py` & tests)

- Fail-closed schema validation for `reserved_unpublished_releases` rejects non-dict values, malformed tags, `ARCHIVE_TAGS`, entries overlapping `known_tags` or `published_ruxbase_version`, wrong `status` (requires `"unpublished_failed_attempt"`), invalid `base_version` (must be strictly lower on the same `major.minor` line), non-40-hex `tag_object`/`commit`/`tree`, non-canonical `failed_run_url`, invalid `draft_release_id` (using `type(draft_id) is int and draft_id > 0` so booleans are rejected), and blank `reason`.
- Rejects preparing or releasing any tag listed in `reserved_unpublished_releases`.
- Contiguity requirement checks `reserved_patches == list(range(base_floor + 1, base_floor + 1 + len(reserved_patches)))` on the baseline `major.minor` line and requires the next maintenance release to take `floor + 1`, preventing arbitrary patch skipping while preserving clean progression for future minor lines.
- Unit tests cover advancing to the next patch above a reserved tag, rejecting publication of a reserved tag, rejecting non-contiguous skips, and rejecting reuse of published/upstream tags and malformed `failed_run_url`/`tag_object` values.

### 2. Release Publication Gate (`scripts/release_publication_gate.py` & tests)

- Checks that no published (non-draft) GitHub Release exists for any reserved unpublished tag, while intentionally leaving any pre-existing draft untouched.
- Uses exact ref matching (`item["ref"] == f"refs/tags/{rtag}"`) against `git/matching-refs/tags/{rtag}` to prevent prefix collisions, requires an annotated `tag` object matching `rentry["tag_object"]`, and verifies `rsigned["tag"] == rtag`, `rsigned["object"]["type"] == "commit"`, `rsigned["object"]["sha"] == rentry["commit"]`, and `rsigned["verification"]["verified"] is True`.
- Unit test verifies draft allowed, published rejected, and unsigned reserved tag rejected.

### 3. Dependency Integrity & Workflows (`go.sum`, `ci.yml`, `release.yaml`)

- `go.sum` diff removes exactly 4 stale lines left by PR #137 (`replace ganigeorgiev.com/pocketbase/dbx => ./third_party/dbx` in `go.mod` line 67): `ganigeorgiev.com/pocketbase/dbx v1.14.0` (zip + go.mod), `github.com/go-sql-driver/mysql v1.4.1` (zip), and `google.golang.org/appengine v1.6.5` (zip). Zero lines added; zero `go.mod` changes; zero dependency upgrades.
- `.goreleaser.yaml` line 9 confirms the `before.hooks` step runs `go mod tidy`, matching the documented root cause of `release.yaml` run `52799847556`.
- `go mod tidy -diff` exits with status `0`.
- `git diff --stat d6b4755b4cf4c099393be91627b4403e0158a773..1d2196de646e00df1e25a120914331e1afdfe9ca -- '*.go' 'go.mod' 'go.sum'` confirms zero Go runtime code changes since `d6b4755b` (only the 4-line `go.sum` deletion).
- `.github/workflows/ci.yml` adds `go mod tidy -diff` in the `build` job immediately after `Build and vet`.
- `.github/workflows/release.yaml` adds a pre-draft step (`go mod tidy -diff` and `test -z "$(git status --porcelain --untracked-files=no)"`) gated on `steps.state.outputs.mode == 'publish'`, while preserving the post-build clean-worktree guard at line 177.

### 4. Manifest, ADR, Changelog, Release Notes, and Dashboard Assets

- Local git verification of `refs/tags/v0.43.5` matches `upstream/pocketbase.json` exactly:
  - `tag_object`: `4c42bffd1584d3132b87094a87ff0f1b680c9764`
  - `commit`: `01deb312399aee7e9b1364c946f7b4b98d79ac9f`
  - `tree`: `2abd6eba5afdc815b2bbf76851bfa479c41c7a6b`
  - `git verify-tag v0.43.5`: good ED25519 signature (`SHA256:yxljtkcLpH0QNIFS094F29QJqBmQB7MBLWUsXtw0V30`).
- `upstream/pocketbase.json` advances `ruxbase_maintenance_revision` from `2` to `3` and `ruxbase_display_version` from `v0.43.5` to `v0.43.6`, keeps `published_ruxbase_version` at `v0.43.4` and `ruxbase_base_version`/`integrated_version` at `v0.43.3`, and does not add `v0.43.5` to `known_tags`.
- `docs/architecture/decisions/ADR-UPSTREAM-VERSION-ALIGNMENT.md` (§2.3) accurately documents the reserved unpublished release tag policy and the `v0.43.5` recovery record.
- `CHANGELOG.md` marks `v0.43.5` as `(unpublished)` and adds the `v0.43.6` recovery entry.
- `docs/releases/v0.43.5.md` adds an unpublished banner and fixes `SEC-141-001` backup instructions. `docs/releases/v0.43.6.md` documents the `v0.43.6` release, envelope, reused `d6b4755b` evidence, and fixed backup instructions (`POST /api/backups`, admin dashboard **Settings -> Backups** UI, and `deploy/single-vps/backup.sh`; verified `deploy/single-vps/backup.sh` exists).
- Single-pass normalized comparison across all 6 changed `ui/dist` files (`index-B62_FP_3.js` -> `index-NrmL0Ugm.js`, `pageConfirmEmailChange-Bb4tJAJ2.js` -> `pageConfirmEmailChange-BLW3RCQp.js`, `pageConfirmPasswordReset-YU_sWdnL.js` -> `pageConfirmPasswordReset-BztCjaim.js`, `pageConfirmVerification-bc7BwoWu.js` -> `pageConfirmVerification-BsBAKwOy.js`, `pageInstaller-CTuEc6aR.js` -> `pageInstaller-D-Iszgf6.js`, and `ui/dist/index.html`) confirms exact byte-length equality and `normalized_equal=True` for all 6 pairs. Only `v0.43.5` -> `v0.43.6` and the corresponding Vite chunk hash references changed; zero occurrences of `0.43.5` remain in `ui/dist`, and `v0.43.6` appears once.

## Tests

- `PYTHONPATH=scripts python3 -m unittest scripts/test_version_alignment_gate.py scripts/test_release_publication_gate.py scripts/test_release_identity.py scripts/test_agent_certification_gate.py`: **PASS** (`Ran 110 tests in 0.158s`, `OK`).
- `python3 scripts/version_alignment_gate.py`: **PASS** (`{"status": "PASS", "runtime_version": "v0.43.6", "upstream_verified": false}`).
- `go mod tidy -diff`: **PASS** (exit `0`, empty diff).
- Single-pass normalized `ui/dist` byte comparison script: **PASS** (`ALL_NORMALIZED_EQUAL=True` across all 6 files).
- `git verify-tag v0.43.5` and `git rev-parse` identity checks: **PASS** (exact match on `tag_object`, `commit`, `tree`, and valid ED25519 signature).
- Not run locally: `python3 scripts/version_alignment_gate.py --verify-upstream`, `release_publication_gate.py` against live GitHub API, full Go/PostgreSQL test suite, binary builds (`ruxbase`/`ruxbase-import`), and `npm run build` (covered by CI and post-merge qualification workflows; no Go or UI source code changed in this PR).

## Findings

1. **`A11-142-001` (info, non-mandatory, open):** `scripts/release_publication_gate.py` checks `tag_object`, `commit`, `verification.verified == True`, and absence of a non-draft GitHub Release for each entry in `reserved_unpublished_releases`, but does not additionally query `git/commits/{commit}` to verify `rentry["tree"]` or verify `draft_release_id` against GitHub API. Local git inspection confirmed `refs/tags/v0.43.5^{tree}` equals `2abd6eba5afdc815b2bbf76851bfa479c41c7a6b`.
2. **`A11-142-002` (info, non-mandatory, open):** `scripts/version_alignment_gate.py` validates every required field in `reserved_unpublished_releases` fail-closed, but does not reject unrecognized extra keys inside a reserved entry or check `semver(rtag) > semver(published)` (the contiguity check already enforces entries above `base_floor`, and `v0.43.5` is strictly above `published_ruxbase_version` `v0.43.4`).
3. **`A11-142-003` (info, non-mandatory, open):** `docs/releases/v0.43.5.md` retains historical `v0.43.5` references in its body (such as `go get ...@v0.43.5`), which is appropriate as an immutable record of the failed tag and is clearly superseded by the unpublished banner at the top of the file. `SEC-141-001` backup guidance is corrected in both `v0.43.5.md` and `v0.43.6.md`.

## Limitations

- Read-only inspection without live GitHub API access; remote draft release `504268411`, failed run `52799847556`, and remote tag-protection/immutability settings were not independently queried online and must be verified by `release_publication_gate.py` at publication preflight.
- `version_alignment_gate.py --verify-upstream`, `ruxbase`/`ruxbase-import` binary identity validation, `go test ./...`, PostgreSQL integration tests, and `ui` rebuild were not executed locally (no runtime Go or `ui/src` changes in PR #142; enforced by CI).
- Exact internal model variant string is not exposed in this subagent runtime environment; provenance records this truthfully.
- This primary certification does not substitute for the required independent secondary A11 certification on critical scope or owner publication authorization.

## Verdict
PASS
