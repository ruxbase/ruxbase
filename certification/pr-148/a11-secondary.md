# Independent Secondary A11 Certification Report — PR #148 (`sync/pocketbase-v0.44.0`)

- **PR:** `#148` (`chore(upstream): synchronize PocketBase v0.43.3 to v0.44.0`)
- **Role:** `secondary` (Authentication, `tokenKeyChanged`, OAuth2/`Sec-Fetch-Site`, OTP, session revocation, tenant isolation, RLS, realtime correctness, dual JS SDK `0.29.0`/`0.30.0`, golden snapshots, security & regression risks)
- **Candidate Commit:** `5b85a3af5d96c4b815b4c9222d6439f890fe9613`
- **Candidate Tree:** `6ae7ea332013828c6c5960b028f3df1a4dd862b6`
- **Base Commit (`origin/main`):** `0207ae8d276dba7e47f16a27b1ee099cff25b387`
- **Reviewer Session ID:** `9d149d0a-f21e-4662-adfd-d5fd80c3e3e1`
- **Implementer Session ID:** `07c20fc5-431c-4eee-b254-b44501f82907`
- **Checked At (UTC):** `2026-12-30T21:47:19Z`
- **Mode:** Strictly read-only; no files modified.

## Verified Security & Correctness Areas
- **Delta `3b6307e6..5b85a3af`:** 1 file changed (+1/-1) in `apis/record_v0440_regression_test.go:466` removing redundant `int64(...)` conversion around `(5 * time.Second).Milliseconds()` (already `int64`) to satisfy `golangci-lint` `unconvert`. Zero production, security, or runtime code changes.
- **`SEC-148-003` closed (`oauth2RedirectConfirm.html`):** Confirmed `</nav>` -> `</form>` at line 26 with `ExpectedContent`/`NotExpectedContent` assertions in `apis/record_auth_with_oauth2_redirect_test.go`.
- **`SEC-148-002` closed (`apis/record_v0440_regression_test.go` + `apis/cluster_forward_v0440_test.go`):**
  - `TestV0440TokenKeyChangedConcurrentDBConflictOTP`: real concurrent DB commit (email change + `RefreshTokenKey()`) between record load/arming and OTP `Save()`.
  - `TestV0440TokenKeyChangedNotInRealtimeSyncHTTP`: hits real `GET /api/realtime/sync` (initial + delta `?since=`).
  - `TestV0440ForwardedRealtimeSecFetchSite` + `ExecuteForwardedRequestForTest`: marshals `forwardedRequest` and dispatches via `executeForwardedRequest` across all 5 `Sec-Fetch-Site` cases.
- **Dual JS SDK (`0.29.0` + `0.30.0`):** `tests/sdk/js/` (`0.29.0`) untouched; `tests/sdk/js-030/` pins exact `"pocketbase": "0.30.0"` covering `tokenKeyChanged`, `tokenPayload`, CRUD, realtime, and health. `scripts/sdk-test.sh` runs both suites.
- **Candidate hygiene:** `certification/pr-148/` confirmed absent from candidate tree (`CERT_PR148_PRESENT=0`).

## Tests
- Delta verification (`git rev-parse`, `git merge-base`, `test ! -e certification/pr-148`, `git diff 3b6307e6..5b85a3af`): pass (read-only).
- Prior static/diff security audit on unchanged code (`3b6307e6`): pass (read-only).
- Runtime Go `-race`, PostgreSQL 17/18, dual SDK runtime, `golangci-lint`, and CI outcomes remain coordinator/CI-verified evidence.

## Findings
- **Mandatory:** None (`0` blocking findings, `0` open findings).
- **`SEC-148-001` (`CHANGELOG.md` / `ui/package-lock.json`):** resolved.
- **`SEC-148-002` (security test-depth gaps):** resolved.
- **`SEC-148-003` (`oauth2RedirectConfirm.html:26` mismatched closing tag):** resolved.
- **Informational note:** `apis/cluster_forward_v0440_test.go:4` uses `encoding/json` (v1) instead of `encoding/json/v2` (`cluster_forward.go:6`); wire output is identical for `forwardedRequest`'s fields.

## Limitations
- Strictly read-only static/diff audit; Go `-race`, PostgreSQL, dual SDK runtime, `golangci-lint`, and CI outcomes remain coordinator/CI-verified evidence.

## Verdict
PASS
