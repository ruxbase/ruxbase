# Independent Secondary A11 Certification Report — PR #148 (`sync/pocketbase-v0.44.0`)

- **PR:** `#148` (`chore(upstream): synchronize PocketBase v0.43.3 to v0.44.0`)
- **Role:** `secondary` (Authentication, `tokenKeyChanged`, OAuth2/`Sec-Fetch-Site`, OTP, session revocation, tenant isolation, RLS, realtime correctness, dual JS SDK `0.29.0`/`0.30.0`, golden snapshots, security & regression risks)
- **Candidate Commit:** `3b6307e6c105d7718bdf515241d424811747ef73`
- **Candidate Tree:** `921ddd9af707ed9f620cc2f5ab14ff549cc62da6`
- **Base Commit (`origin/main`):** `0207ae8d276dba7e47f16a27b1ee099cff25b387`
- **Reviewer Session ID:** `9d149d0a-f21e-4662-adfd-d5fd80c3e3e1`
- **Implementer Session ID:** `07c20fc5-431c-4eee-b254-b44501f82907`
- **Checked At (UTC):** `2026-12-30T21:32:12Z`
- **Mode:** Strictly read-only; no files modified.

## Verified Security & Correctness Areas
- **Delta `be2a2a1f..3b6307e6`:** 29 files changed (+857/-262); zero production Go code changes (only `oauth2RedirectConfirm.html` template fix, tests, SDK `0.30.0` suite, `ui/package-lock.json` + rebuilt `ui/dist`, docs, contract hash, and ledger).
- **`SEC-148-003` closed (`oauth2RedirectConfirm.html`):** Confirmed `</nav>` -> `</form>` at line 26; `ExpectedContent` checks `</form>` and `NotExpectedContent` checks `</nav>` in both redirect-confirmation test cases (`apis/record_auth_with_oauth2_redirect_test.go:385,390,448,452`).
- **`SEC-148-002` closed (`apis/record_v0440_regression_test.go` + `apis/cluster_forward_v0440_test.go`):**
  - `TestV0440TokenKeyChangedConcurrentDBConflictOTP`: real concurrent DB commit (email change + `RefreshTokenKey()`) between record load/arming and OTP `Save()`; verifies HTTP `400`, no `tokenKeyChanged`, `verified` remains `false`, concurrent email and `tokenKey` preserved.
  - `TestV0440TokenKeyChangedNotInRealtimeSyncHTTP`: hits real `GET /api/realtime/sync` (initial + delta `?since=`) and asserts `tokenKeyChanged`, `tokenKey`, and `password` are absent from every returned record while confirming the updated user is present and the saving instance emitted `tokenKeyChanged:true`.
  - `TestV0440ForwardedRealtimeSecFetchSite` + `ExecuteForwardedRequestForTest`: marshals `forwardedRequest` and dispatches via `executeForwardedRequest` across all 5 `Sec-Fetch-Site` cases (`cross-site`->`true`, `none`->`true`, `same-origin`->`false`, `same-site`->`false`, `""`->`false`).
- **Dual JS SDK (`0.29.0` + `0.30.0`):** `tests/sdk/js/` (`0.29.0`) is completely untouched. `tests/sdk/js-030/` pins exact `"pocketbase": "0.30.0"` and `"eventsource": "5.1.3"`, asserts installed SDK version `=== "0.30.0"`, cleans up created resources, and covers `tokenPayload`, non-credential updates, user password rotation, superuser email rotation, stale-token `401` rejection, `getOne`/`getList`/SSE omission of `tokenKeyChanged` and `tokenKey`, CRUD, realtime, and health. `scripts/sdk-test.sh` runs both suites preserving non-zero exit status from either.
- **UI lockfile & branding:** `ui/package-lock.json` versions (`pocketbase 0.30.0`, `vite 8.4.6`, `rolldown 1.6.0`, `postcss 8.5.35`) match `CHANGELOG.md`, `docs/COMPATIBILITY.md`, and `upstream/ledger/v0.43.3-to-v0.44.0.json`; `ui/dist/index.html:7` preserves `<title>ruxbase</title>` and built bundle `ui/dist/assets/index-Bf0IdzA9.js` contains `0.44.0`.
- **Candidate hygiene:** `certification/pr-148/` confirmed absent from candidate tree (`CERT_PR148_PRESENT=0`).

## Tests
- Static/diff security, authorization, realtime, OAuth2, OTP, dual JS SDK, and template audit: pass (read-only).
- Candidate identity verification (`git rev-parse`, `git merge-base`, `test ! -e certification/pr-148`, `git diff --stat`): pass (read-only).
- Runtime Go `-race`, PostgreSQL 17/18, dual SDK runtime, and `npm audit` executions were not re-run inside this read-only auditor session and remain coordinator/CI-verified evidence.

## Findings
- **Mandatory:** None (`0` blocking findings, `0` open findings).
- **`SEC-148-001` (`CHANGELOG.md` / `ui/package-lock.json`):** resolved.
- **`SEC-148-002` (security test-depth gaps):** resolved.
- **`SEC-148-003` (`oauth2RedirectConfirm.html:26` mismatched closing tag):** resolved.
- **Informational note:** `apis/cluster_forward_v0440_test.go:4` uses `encoding/json` (v1) instead of `encoding/json/v2` (`cluster_forward.go:6`); wire output is identical for `forwardedRequest`'s fields (`string`, `http.Header`, `[]byte`, `int64`).

## Limitations
- Strictly read-only static/diff audit; Go `-race`, PostgreSQL, dual SDK runtime, and `npm audit` executions remain coordinator/CI-verified evidence.

## Verdict
PASS
