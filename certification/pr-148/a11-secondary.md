# Independent Secondary A11 Certification Report — PR #148 (`sync/pocketbase-v0.44.0`)

- **PR:** `#148` (`chore(upstream): synchronize PocketBase v0.43.3 to v0.44.0`)
- **Role:** `secondary` (Authentication, `tokenKeyChanged`, OAuth2/`Sec-Fetch-Site`, OTP, session revocation, tenant isolation, RLS, realtime correctness, golden snapshots, security & regression risks)
- **Candidate Commit:** `be2a2a1fe6c55dd7644dd63a6b06f3fadb9e3a45`
- **Candidate Tree:** `cde74ac3e14e249d4b6a0932a4770f593df6c01a`
- **Base Commit (`origin/main`):** `0207ae8d276dba7e47f16a27b1ee099cff25b387`
- **Reviewer Session ID:** `9d149d0a-f21e-4662-adfd-d5fd80c3e3e1`
- **Implementer Session ID:** `07c20fc5-431c-4eee-b254-b44501f82907`
- **Checked At (UTC):** `2026-12-30T21:13:37Z`
- **Mode:** Strictly read-only; no files modified.

## Verified Security & Correctness Areas
- **`tokenKeyChanged:true`:** `core/record_model.go:1444-1457` deletes `password`/`tokenKey` and emits boolean `true` only on changed existing auth records unless hidden. `core/collection_validate.go:326` reserves `FieldNameTokenKeyChanged`.
- **OTP save-failure & `ErrRecordChanged` guards:** `apis/record_auth_with_otp.go:110-117` preserves PR #131's `putBack()` / `ErrRecordChanged` -> `400` contract and calls `e.Record.Hide(core.FieldNameTokenKeyChanged)` on non-`ErrRecordChanged` save failure. New test `TestV0440TokenKeyChangedErrRecordChangedOTP` (`apis/record_v0440_regression_test.go:160-235`) cleanly exercises lines 110-114 (HTTP `400`, no `tokenKeyChanged`, `verified` remains `false`, `tokenKey` unchanged).
- **Realtime SSE & delta sync:** `apis/realtime.go:864,1538,1596`, `apis/realtime_cluster.go:263`, and `apis/realtime_sync.go:141` reload fresh DB rows (`originalTokenKey == TokenKey()`), so `tokenKeyChanged` is never emitted on SSE or sync payloads.
- **OAuth2 `Sec-Fetch-Site` & `idleTimer`:** Runs inside `realtimeGetClientLock` after `realtimeRevoked`/`lockedAuth`/`realtimeClosed`; `apis/cluster_forward.go:122,319` preserves `Sec-Fetch-Site` across peer forwarding; `idleTimer` exclusion preserves `maxTimer`, expiry, and revocation. Non-sticky multi-node limitation of `oauth2RedirectConfirmHandler` is accurately documented in `docs/COMPATIBILITY.md` and `CHANGELOG.md`.
- **`toUsername(displayName)`:** O(n) `strings.NewReplacer` + rune loop; safe fallback on duplicates, validation errors, and non-Latin scripts.
- **Golden snapshot integrity:** All 22 changed golden files strictly justified (`14` CSS hash-only updates + `8` single-line `"tokenKeyChanged": true` additions; zero blind regenerations).
- **Delta `5d487029..be2a2a1f`:** Only `apis/record_v0440_regression_test.go` (+77) and removal of `certification/pr-148/` (-447). Zero production, security, or runtime code changes; candidate tree confirmed free of `certification/pr-148/`.

## Tests
- Static/diff security, authorization, realtime, OAuth2, OTP, and golden snapshot audit: pass (read-only).
- Delta verification (`git rev-parse HEAD HEAD^{tree}`, `git merge-base`, `test ! -e certification/pr-148`, `git diff 5d487029..be2a2a1f`): pass (read-only).
- Runtime/DB/CI suites: not run inside this read-only auditor session (coordinator reported 7/7 `TestV0440*` `-race` pass on PG18 and 33/33 completed CI checks pass on `97476066`; exact-head CI remains required).

## Findings
- **Mandatory:** None (0 blocking findings). Reviewer's raw classification was `PASS_WITH_FINDINGS` (non-blocking informational observations only), mapped to `PASS` per `agent_certification_gate.py` binary schema because zero mandatory findings exist.
- **Non-mandatory:**
  - `SEC-148-001` (`CHANGELOG.md:13` locked npm versions): resolved in `6799fba1`.
  - `SEC-148-002` (optional test-depth notes in `apis/record_v0440_regression_test.go`): `idleTimer` margin resolved in `6799fba1`; `ErrRecordChanged` OTP branch now covered deterministically in `be2a2a1f`. Minor optional notes remain open (live concurrent DB write conflict test, HTTP sync endpoint test vs `FindRecordById`, forwarded `POST /api/realtime` test).
  - `SEC-148-003` (pre-existing): `apis/internal/systemui/templates/oauth2RedirectConfirm.html:26` closes `<form>` with `</nav>` (pre-existing at base, no security impact).

## Limitations
- Read-only static/diff audit only; runtime/CI/DB/test execution remains with the coordinator and exact-head GitHub CI.
- `plugins/jsvm/internal/types/generated/types.d.ts` was verified via `types.go`/`binds.go` alignment rather than manual line-by-line review.

## Verdict
PASS
