# A11 Primary Independent Review - Ruxbase PR #151

- **PR**: #151 (`release/v0.44.0` release preparation, post-merge sync with PR #150)
- **Role**: primary (A11, independent, read-only)
- **Session ID**: `5a76bbf0-1e85-4a36-ac72-5a18afe1bc87`
- **Implementer Session IDs**: `07c20fc5-431c-4eee-b254-b44501f82907`, `c82208b0-e50b-413c-83a0-21f35cea46ff`
- **Candidate Commit**: `413ceef332a351ed19bfd900e84958a2bc6e3f1a`
- **Candidate Tree**: `6c5d91c497a2af96e4dfb4b64f12760e87c57ac2`
- **Base / Merge-Base**: `364622d35431385ca22d4aba9e2d04cd27725247` (`origin/main`, PR #150 merge)
- **Scope**: critical (`docs/releases/v0.44.0.md` matches `docs/releases/*`)

## Scope and Candidate Purity

Inspection of `git diff --name-status 364622d35431385ca22d4aba9e2d04cd27725247..413ceef332a351ed19bfd900e84958a2bc6e3f1a` confirmed exactly 14 file entries (9 diff rows, 5 renames in `ui/dist/assets/`):

1. `CHANGELOG.md` (modified)
2. `docs/releases/v0.44.0.md` (added)
3. `ui/dist/assets/index-Bf0IdzA9.js` -> `ui/dist/assets/index-Cj2ejcgB.js` (renamed, R099)
4. `ui/dist/assets/pageConfirmEmailChange-DEFz5G4M.js` -> `ui/dist/assets/pageConfirmEmailChange-DzGEsIJq.js` (renamed, R097)
5. `ui/dist/assets/pageConfirmPasswordReset-nnZFDTVP.js` -> `ui/dist/assets/pageConfirmPasswordReset-BDZbtCV3.js` (renamed, R097)
6. `ui/dist/assets/pageConfirmVerification-BcPw4AGs.js` -> `ui/dist/assets/pageConfirmVerification-DO2tg7H-.js` (renamed, R096)
7. `ui/dist/assets/pageInstaller-BJHzGPiQ.js` -> `ui/dist/assets/pageInstaller-HZuCZ0a_.js` (renamed, R098)
8. `ui/dist/index.html` (modified)
9. `upstream/pocketbase.json` (modified)

Total diffstat: `9 files changed, 87 insertions(+), 17 deletions(-)`.
`git ls-tree -r --name-only 6c5d91c497a2af96e4dfb4b64f12760e87c57ac2 -- certification/pr-151/` returned zero entries, confirming the candidate tree does not contain `certification/pr-151/`.

Zero Go source, test, workflow (`.github/`), script (`scripts/`), migration (`migrations/`), `go.mod`, `go.sum`, or `website/` files differ from merge-base `364622d35431385ca22d4aba9e2d04cd27725247`. Confirmed directly:

- `website/package-lock.json` retains `node_modules/js-yaml` at version `4.3.3`.
- All PR #150 files (`core/record_relation_armed_test.go`, `tests/e2e/realtime_frontier_multinode_test.go`, `certification/pr-150/*`) are preserved untouched relative to `364622d35431385ca22d4aba9e2d04cd27725247`.
- `git diff 364622d35431385ca22d4aba9e2d04cd27725247..413ceef332a351ed19bfd900e84958a2bc6e3f1a -- tests/ apis/ core/ .github/ scripts/ migrations/ website/` returned empty.

## Technical Review

### 1. `upstream/pocketbase.json`

All release-qualification transitions are exact and consistent with `UPSTREAM.lock.json` (`reference_version: "v0.44.0"`, `reference_commit: "150266e5f3e444a47b2e979ac430dd85dbbdc733"`, `reference_tree: "2231ae85560bc0666a979ee45fd8943b814ac79d"`):

- `ruxbase_base_version`: `"v0.44.0"`
- `ruxbase_maintenance_revision`: `0`
- `ruxbase_display_version`: `"v0.44.0"`
- `published_ruxbase_version`: `"v0.43.6"` (unchanged; not prematurely advanced)
- `integration_status`: `"in_progress"` -> `"idle"`
- `in_progress_target`: `"v0.44.0"` -> `null`
- `current_synchronization_target`: `"v0.44.0"` -> `null`
- `last_certified_upstream_version`: `"v0.43.3"` -> `"v0.44.0"`
- `last_merged_upstream_version`: `"v0.43.3"` -> `"v0.44.0"`
- `release_qualification_status`: `"candidate_pending_human_approval"` -> `"qualified_for_release"`
- `reserved_unpublished_releases.v0.43.5` (signed tag `4c42bffd1584d3132b87094a87ff0f1b680c9764`) remains preserved intact.

### 2. Rebuilt Dashboard (`ui/dist/`)

Byte-level normalization checks verified that the rebuilt dashboard strictly reflects `ui/vite.config.js` dropping the `-dev` suffix once `release_qualification_status` became `"qualified_for_release"`:

- `ui/dist/index.html` updates only the module script reference from `./assets/index-Bf0IdzA9.js` to `./assets/index-Cj2ejcgB.js`.
- `ui/dist/assets/index-Cj2ejcgB.js` (delta `-4` bytes) matches `index-Bf0IdzA9.js` identically after replacing `ruxbase v0.44.0-dev` with `ruxbase v0.44.0` and updating the 4 lazy-loaded chunk filenames.
- All 4 lazy-loaded chunks (`pageConfirmEmailChange`, `pageConfirmPasswordReset`, `pageConfirmVerification`, `pageInstaller`) are byte-identical to their base counterparts after replacing `Bf0IdzA9` with `Cj2ejcgB`.

### 3. `docs/releases/v0.44.0.md` and `CHANGELOG.md`

Every key factual claim and referenced repository path was cross-checked against the worktree:

- PR #148 merge commit `06c7c9029a76d91eb77b75cd49dcbaf5a35bdcc3` (tree `9b412848535e02956e6356a3b44389baa345a013`) and PR #150 merge commit `364622d35431385ca22d4aba9e2d04cd27725247` (tree `66fa04d1e8fb51babf88f789f1b405316d69c1c8`) match local git metadata.
- PR #150 is accurately characterized as test-harness only with zero production changes, and cited PR #150 CI summary figures (`32/32` PR checks, `9/9` post-merge `main` workflows) are preserved accurately.
- `TestRelationArmedModifierReplayDuringDelete` is accurately described as resolved as a test synchronization/timing defect (`referenceWaitTx = 1 * time.Second` confirmed in `core/record_references.go:29`).
- Historical `TestRealtime_DatabaseInterruptionLosesNoCommittedRow` (`52846507219`) remains explicitly classified as `INSUFFICIENT_EVIDENCE` with zero claim of root-cause fix.
- Historical `TestRelationCommitGivesUp` (`52899013196` attempt 1, `773.944ms`) is accurately documented as `INSUFFICIENT_EVIDENCE` with zero confirmed production defect; `isLockTimeout` and `isBlockingOthers` exist in `core/record_references_check.go`, and `TestRelationCommitGivesUp` exists in `core/record_relation_commit_test.go:298`.
- Backup instructions accurately direct operators to `POST /api/backups`, the admin dashboard UI, or `deploy/single-vps/backup.sh` (verified present; no `backup` CLI subcommand exists in `cmd/`).
- Zero schema migrations between `v0.43.6` and `v0.44.0` confirmed; `tokenKeyChanged` reservation in `core/field.go:27` confirmed; `oauth2RedirectConfirm.html:26` closing `</form>` tag confirmed; `ruxbase_app` table-level `UPDATE` privilege note on `public._realtime_events` (`capture_expires_at`) and unpublished `v0.43.5` note are preserved.
- All 21 file/directory paths checked in `docs/releases/v0.44.0.md` exist in the worktree, and `docs/contracts/reference.json` contains `57` evidence entries.
- Explicit disclaimer states that preparing release metadata does not authorize publication, tag creation, or deployment.

## Findings

- **A11-PR151-V2-001** (`info`, non-mandatory, `open`): Branch history between `364622d3` and `413ceef3` contains an earlier certification commit (`bba6f56b`) whose `certification/pr-151/` files were removed by merge commit `413ceef3`. Because `413ceef3` is not limited to `certification/pr-151/`, `scripts/agent_certification_gate.py` selects `413ceef3` as the candidate, and candidate tree `6c5d91c497a2af96e4dfb4b64f12760e87c57ac2` contains zero `certification/pr-151/` entries. No blocker for re-certification.
- **A11-PR151-V2-002** (`info`, non-mandatory, `open`): Historical `upstream/ledger/v0.43.3-to-v0.44.0.json` records `ruxbase_base_commit: 3169e7fed9d2b3c6d4f94c19d30f11466502a245` (the branch point prior to merging PR #145). Already transparently documented in `docs/releases/v0.44.0.md` under Known Limitations (`PRI-148-001`).
- **A11-PR151-V2-003** (`info`, non-mandatory, `open`): Historical CI incidents for `TestRealtime_DatabaseInterruptionLosesNoCommittedRow` (`52846507219`) and `TestRelationCommitGivesUp` (`52899013196` attempt 1) remain transparently recorded as `INSUFFICIENT_EVIDENCE` without overclaiming root-cause resolution.

No critical, high, medium, or mandatory findings were identified.

## Tests

Executed read-only in `/Users/abdullahzaher/.gemini/antigravity/brain/07c20fc5-431c-4eee-b254-b44501f82907/scratch/wt-rel-v0440`:

- `go mod tidy -diff` -> PASS
- `go mod verify` -> PASS (`all modules verified`)
- `python3 scripts/version_alignment_gate.py` -> PASS (`{"status": "PASS", "runtime_version": "v0.44.0", "upstream_verified": false}`)
- `python3 scripts/version_alignment_gate.py --snapshot-version` -> PASS (`0.44.0-snapshot`)
- `PYTHONPATH=scripts python3 -m unittest test_version_alignment_gate test_upstream_monitor` -> PASS (`Ran 49 tests in 0.129s`, OK)
- `python3 -m unittest discover -s scripts -p 'test_release*.py'` -> PASS (`Ran 78 tests in 0.066s`, OK)
- `git diff --check 364622d35431385ca22d4aba9e2d04cd27725247..413ceef332a351ed19bfd900e84958a2bc6e3f1a` -> PASS
- Online `version_alignment_gate.py --verify-upstream` -> NOT RUN (offline/read-only subagent session; no network verification executed)
- Live PostgreSQL 17 and PostgreSQL 18 integration and e2e tests -> NOT RUN (no disposable PostgreSQL server configured in this read-only subagent session; verified via CI)
- `release-qualification.yml` dispatch on `main` -> NOT RUN (post-merge workflow outside this read-only PR review)

## Limitations

- Online `version_alignment_gate.py --verify-upstream` was not executed inside this read-only subagent session; `upstream_verified` returned `false` in offline mode.
- Live PostgreSQL 17 and PostgreSQL 18 integration/e2e test suites were not executed inside this read-only subagent session because no disposable `RUXBASE_TEST_URL` database is configured here.
- `release-qualification.yml` on `main` and GitHub Actions workflow status checks (including the cited PR #148 `36/36`, PR #150 `32/32` PR and `9/9` post-merge `main` counts, and historical run logs `52846507219` / `52899013196`) were not independently queried over the network (`gh` commands prohibited in this review); verification covers repository state, committed artifacts, and local offline checks.
- No `ui/` rebuild was executed in this read-only session; `ui/dist/` was verified by normalized byte-level diff against merge-base `364622d35431385ca22d4aba9e2d04cd27725247`.

## Verdict

PASS

Candidate commit `413ceef332a351ed19bfd900e84958a2bc6e3f1a` (tree `6c5d91c497a2af96e4dfb4b64f12760e87c57ac2`) cleanly prepares Ruxbase `v0.44.0` release metadata, release notes, changelog, and rebuilt dashboard assets on top of PR #150 (`364622d35431385ca22d4aba9e2d04cd27725247`). Scope is strictly limited to the 14 reviewed release-preparation file entries with zero changes to Go source, tests, workflows, migrations, or `website/`, and `certification/pr-151/` is absent from the candidate tree. All local release-alignment, module-integrity, and diff checks succeeded with zero mandatory findings.
