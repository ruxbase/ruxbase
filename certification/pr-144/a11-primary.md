# A11 Primary Certification Report: PR #144 (v0.43.6 Post-Publication Closure)

- **Repository:** `ruxbase/ruxbase`
- **Pull Request:** `#144` (`chore(release): record v0.43.6 as published`)
- **Role:** `primary`
- **Scope:** `critical` (`docs/releases/v0.43.6.md` matches `docs/releases/*`)
- **Candidate Commit:** `cba59e09035987c61f11e9596334d2bb1d782744`
- **Candidate Tree:** `b4f5e0ade41bac4b3df5d4c89c2b84a89520d795`
- **Merge-Base:** `3169e7fed9d2b3c6d4f94c19d30f11466502a245`
- **Changed Files:** `docs/releases/v0.43.6.md`, `upstream/pocketbase.json`
- **Reviewer Session:** `c4b48d92-143b-4178-a88f-f612aa776137`
- **Implementer Session:** `c82208b0-e50b-413c-83a0-21f35cea46ff`
- **Invoked At (UTC):** `2026-12-30T20:02:25Z`
- **Mode:** Strictly read-only; no repository files modified, committed, or pushed.

## Findings

No blocking or non-blocking defects were identified in candidate `cba59e09035987c61f11e9596334d2bb1d782744`.

1. **Exact candidate identity and minimal diff (verified):**
   - `git rev-parse HEAD HEAD^{tree}` returned `cba59e09035987c61f11e9596334d2bb1d782744` and `b4f5e0ade41bac4b3df5d4c89c2b84a89520d795`.
   - `git merge-base HEAD 3169e7fed9d2b3c6d4f94c19d30f11466502a245` returned `3169e7fed9d2b3c6d4f94c19d30f11466502a245`.
   - `git status --short --branch` confirmed a clean worktree on `chore/post-publish-v0.43.6`.
   - `git diff --name-only 3169e7fed9d2b3c6d4f94c19d30f11466502a245..cba59e09035987c61f11e9596334d2bb1d782744` returned strictly `docs/releases/v0.43.6.md` and `upstream/pocketbase.json`, matching `gh pr view 144`.
   - PR #144 is `OPEN` targeting `main` (`baseRefOid`: `3169e7fed9d2b3c6d4f94c19d30f11466502a245`, `headRefOid`: `cba59e09035987c61f11e9596334d2bb1d782744`).

2. **Metadata accuracy in `upstream/pocketbase.json` (verified):**
   - The diff modifies strictly two keys:
     - `published_ruxbase_version`: `"v0.43.4"` -> `"v0.43.6"`
     - `release_qualification_status`: `"qualified_for_release"` -> `"published"`
   - `ruxbase_base_version` remains `"v0.43.3"`, `ruxbase_maintenance_revision` remains `3`, `ruxbase_display_version` remains `"v0.43.6"`, and `published_upstream_baseline` remains `"v0.43.3"`.
   - `reserved_unpublished_releases["v0.43.5"]` is untouched (`status: "unpublished_failed_attempt"`, `tag_object: "4c42bffd1584d3132b87094a87ff0f1b680c9764"`, `commit: "01deb312399aee7e9b1364c946f7b4b98d79ac9f"`, `tree: "2abd6eba5afdc815b2bbf76851bfa479c41c7a6b"`, `draft_release_id: 504268411`).
   - All upstream baseline fields (`integrated_version`, `integrated_commit`, `integrated_tree`, `ancestry_baseline_version`, `ancestry_baseline_commit`, `latest_discovered_upstream_version`, `last_reviewed_upstream_version`, `last_certified_upstream_version`, `last_merged_upstream_version`, and `known_tags`) remain untouched.

3. **Release notes accuracy in `docs/releases/v0.43.6.md` (verified):**
   - Adds one bullet line recording the published release URL `https://github.com/ruxbase/ruxbase/releases/tag/v0.43.6` with `(immutable, 34 assets verified)`.
   - Line-by-line review for `draft`, `unpublish`, and `qualif` occurrences confirmed no contradictory draft or unpublished claims remain for `v0.43.6`. The `unpublished` references apply strictly to the preserved `v0.43.5` release attempt (lines 10, 56, and 106). The phrase `(published separately upon owner authorization)` on line 64 refers strictly to security advisories.

4. **Live GitHub release and signed tag integrity (verified via read-only `gh api`):**
   - Release `v0.43.6` (id `504441740`): `html_url` is `https://github.com/ruxbase/ruxbase/releases/tag/v0.43.6`, `draft` is `false`, `prerelease` is `false`, `immutable` is `true`, `published_at` is `2026-12-30T19:53:13Z`, `target_commitish` is `main`, and asset count is exactly `34` (including `checksums.txt`, `checksums.txt.sigstore.json`, `release-provenance.json`, `release-provenance.json.sigstore.json`, and zip+SBOM pairs for server and importer targets).
   - Signed tag `v0.43.6` (tag object `867082c696046d0a0ffb58ce01df3d9c852c50b5`) dereferences to commit `3169e7fed9d2b3c6d4f94c19d30f11466502a245`.
   - Signed tag `v0.43.5` (tag object `4c42bffd1584d3132b87094a87ff0f1b680c9764`) remains preserved untouched, dereferencing to commit `01deb312399aee7e9b1364c946f7b4b98d79ac9f`; draft release `504268411` remains `draft: true`, `immutable: false`, `published_at: null`.

## Tests

All verification commands were executed independently from the read-only worktree against commit `cba59e09035987c61f11e9596334d2bb1d782744`:

- `git rev-parse HEAD HEAD^{tree}` and `git merge-base HEAD 3169e7fed9d2b3c6d4f94c19d30f11466502a245`: pass (`cba59e09035987c61f11e9596334d2bb1d782744`, `b4f5e0ade41bac4b3df5d4c89c2b84a89520d795`, `3169e7fed9d2b3c6d4f94c19d30f11466502a245`).
- `git diff 3169e7fed9d2b3c6d4f94c19d30f11466502a245..cba59e09035987c61f11e9596334d2bb1d782744` and `git diff --name-only`: pass (exactly `docs/releases/v0.43.6.md` and `upstream/pocketbase.json`).
- `gh api` inspection of releases `v0.43.6` and `v0.43.5`, tag objects `v0.43.6` and `v0.43.5`, and PR `#144`: pass (immutable published `v0.43.6` with 34 assets; `v0.43.5` preserved as unpublished draft).
- `python3 scripts/version_alignment_gate.py`: pass (`{"status": "PASS", "runtime_version": "v0.43.6", "upstream_verified": false}`).
- `PYTHONPATH=scripts python3 -m unittest scripts/test_version_alignment_gate.py scripts/test_release_publication_gate.py scripts/test_release_identity.py scripts/test_agent_certification_gate.py`: pass (`Ran 110 tests in 0.136s`, `OK`).

## Limitations

- `python3 scripts/version_alignment_gate.py` ran in local offline mode (`upstream_verified: false`); no live PocketBase upstream release feed check was requested or performed.
- No cryptographic re-verification of the SSH tag signatures or Sigstore bundles was performed locally beyond inspecting the published GitHub Release metadata, asset inventory, and raw git tag objects.
- Because `docs/releases/v0.43.6.md` is a critical path (`docs/releases/*`), a separate independent secondary A11 assessment is required before PR #144 can satisfy `scripts/agent_certification_gate.py`.
- Application runtime tests and database integration suites were not run because this PR changes only release documentation and version metadata JSON (zero Go, SQL, or UI changes).

## Verdict

PASS

Candidate `cba59e09035987c61f11e9596334d2bb1d782744` (tree `b4f5e0ade41bac4b3df5d4c89c2b84a89520d795`, merge-base `3169e7fed9d2b3c6d4f94c19d30f11466502a245`) accurately records the published immutable `v0.43.6` release metadata and 34-asset GitHub Release URL while preserving `v0.43.5` and all upstream baseline fields intact. All inspected release checks and 110 gate unit tests completed cleanly with zero open findings.
