# Independent Secondary A11 Certification Report — PR #151 (`release/v0.44.0`)

- **PR:** `#151` (`chore(release): prepare v0.44.0`)
- **Role:** `secondary` (Security/integrity scope, runtime non-mutation verification, release-note accuracy, backup/privilege/sticky-session/hold disclosures, `ui/dist` bundle diff check)
- **Candidate Commit:** `8ad44ee89bcaca324bd8ab4552bb6199ff261ff6`
- **Candidate Tree:** `fbde0ab45e30c49f374c610e60cbdfe454e81153`
- **Base Commit (`origin/main`, merged PR #148):** `06c7c9029a76d91eb77b75cd49dcbaf5a35bdcc3`
- **Reviewer Session ID:** `9d149d0a-f21e-4662-adfd-d5fd80c3e3e1`
- **Implementer Session ID:** `07c20fc5-431c-4eee-b254-b44501f82907`
- **Checked At (UTC):** `2026-12-31T04:10:02Z`
- **Mode:** Strictly read-only; no files modified.

## Verified Security & Release Integrity
- `git diff --no-renames --stat 06c7c902..8ad44ee89bcaca324bd8ab4552bb6199ff261ff6`: 14 files (+171/-105) strictly limited to `CHANGELOG.md`, `docs/releases/v0.44.0.md`, `upstream/pocketbase.json`, `ui/dist/index.html`, and 5 replaced JS chunks. **Zero runtime Go, SQL, RLS, auth, OAuth2, realtime, CI, or dependency modifications.**
- Normalized diff check across all 5 renamed `ui/dist/assets/*.js` chunks (`index`, `pageConfirmEmailChange`, `pageConfirmPasswordReset`, `pageConfirmVerification`, `pageInstaller`): strictly `EXACT_ONLY_VERSION_AND_HASH_CHANGE` (`v0.44.0-dev` -> `v0.44.0` and updated chunk filenames only). `ui/dist/index.html` only swaps `./assets/index-Bf0IdzA9.js` -> `./assets/index-Cj2ejcgB.js`.
- `upstream/pocketbase.json`: keeps `published_ruxbase_version: "v0.43.6"` and `published_upstream_baseline: "v0.43.3"` (not prematurely marked published), clears `in_progress_target`/`current_synchronization_target`, sets `integration_status: "idle"`, `last_certified_upstream_version: "v0.44.0"`, `last_merged_upstream_version: "v0.44.0"`, `release_qualification_status: "qualified_for_release"`, and preserves `reserved_unpublished_releases.v0.43.5` (`tag_object: 4c42bffd1584d3132b87094a87ff0f1b680c9764`).
- `CHANGELOG.md` cleanly transitions `## Unreleased` -> `## v0.44.0 (prepared, unpublished)` and records `js-yaml 4.3.3` and PR #145/#146/#149.
- `docs/releases/v0.44.0.md` (all 64 lines inspected) accurately discloses `tokenKeyChanged` reserved field, `ruxbase_app` `UPDATE` privilege on `public._realtime_events`, multi-node sticky-session requirement for `POST /api/oauth2-redirect/confirm`, supported backup methods (verified `deploy/single-vps/backup.sh`, no fake CLI subcommand), zero overstated performance claims, publication hold for concurrent investigation (`TestRelationArmedModifierReplayDuringDelete`, `TestRealtime_DatabaseInterruptionLosesNoCommittedRow`), preserved unpublished `v0.43.5` tag, and clear non-authorization disclaimer.

## Tests
- `git rev-parse HEAD HEAD^{tree}` (`8ad44ee89bcaca324bd8ab4552bb6199ff261ff6` / `fbde0ab45e30c49f374c610e60cbdfe454e81153`): pass (read-only).
- `git merge-base origin/main HEAD` (`06c7c9029a76d91eb77b75cd49dcbaf5a35bdcc3`): pass (read-only).
- `git diff --no-renames --stat 06c7c902..8ad44ee89bcaca324bd8ab4552bb6199ff261ff6`: pass (read-only).
- Normalized `ui/dist/assets/*.js` diff verification: pass (`EXACT_ONLY_VERSION_AND_HASH_CHANGE`).
- `upstream/pocketbase.json`, `CHANGELOG.md`, and `docs/releases/v0.44.0.md` audit: pass (read-only).
- PR #148 CI results, `docs/contracts/reference.json`, `go mod tidy -diff`, and `release-qualification.yml` were not re-executed in this read-only subagent session.

## Findings
- **Mandatory:** None (`0` blocking findings, `0` open non-mandatory findings).

## Limitations
- Strictly read-only git/file/bundle audit; PR #148 CI results, `reference.json`, `go mod tidy -diff`, and `release-qualification.yml` were not re-executed inside this auditor session.

## Verdict
PASS
