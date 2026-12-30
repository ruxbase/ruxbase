# Independent Secondary A11 Certification Report — PR #148 (`sync/pocketbase-v0.44.0`)

- **PR:** `#148` (`chore(upstream): synchronize PocketBase v0.43.3 to v0.44.0`)
- **Role:** `secondary` (Authentication, `tokenKeyChanged`, OAuth2/`Sec-Fetch-Site`, OTP, session revocation, tenant isolation, RLS, realtime correctness, golden snapshots, security & regression risks)
- **Candidate Commit:** `5d487029fae795295ea63fc0e16baa4eb233bd53`
- **Candidate Tree:** `bd6b8e68fccdc5fde1b4e5374ddf7161c4b992e2`
- **Base Commit (`origin/main`):** `0207ae8d276dba7e47f16a27b1ee099cff25b387`
- **Reviewer Session ID:** `9d149d0a-f21e-4662-adfd-d5fd80c3e3e1`
- **Implementer Session ID:** `07c20fc5-431c-4eee-b254-b44501f82907`
- **Mode:** Strictly read-only; no files modified.

## Verified Security & Correctness Areas
- **`tokenKeyChanged:true`:** `core/record_model.go:1444-1457` deletes `password`/`tokenKey` and emits boolean `true` only on changed existing auth records unless hidden. `core/collection_validate.go:326` reserves `FieldNameTokenKeyChanged`.
- **OTP save-failure guard:** `apis/record_auth_with_otp.go:115-117` calls `e.Record.Hide(core.FieldNameTokenKeyChanged)` on non-`ErrRecordChanged` save failure without altering PR #131's `putBack()` / `ErrRecordChanged` -> `400` contract.
- **Realtime SSE & delta sync:** `apis/realtime.go:864,1538,1596`, `apis/realtime_cluster.go:263`, and `apis/realtime_sync.go:141` reload fresh DB rows (`originalTokenKey == TokenKey()`), so `tokenKeyChanged` is never emitted on SSE or sync payloads.
- **OAuth2 `Sec-Fetch-Site` & `idleTimer`:** Runs inside `realtimeGetClientLock` after `realtimeRevoked`/`lockedAuth`/`realtimeClosed`; `apis/cluster_forward.go:122,319` preserves `Sec-Fetch-Site` across peer forwarding; `idleTimer` exclusion preserves `maxTimer`, expiry, and revocation. Non-sticky multi-node limitation of `oauth2RedirectConfirmHandler` is accurately documented in `docs/COMPATIBILITY.md` and `CHANGELOG.md`.
- **`toUsername(displayName)`:** O(n) `strings.NewReplacer` + rune loop; safe fallback on duplicates, validation errors, and non-Latin scripts.
- **Golden snapshot integrity:** All 22 changed golden files strictly justified (`14` CSS hash-only updates + `8` single-line `"tokenKeyChanged": true` additions; `0` blind regenerations).
- **Delta `6799fba1..29e2dc5c`:** `superusers_auth.json` (`email` PATCH rotates `tokenKey`) and `ai-retrieval-questions.json:58` (`v0.44.0`) verified accurate.

## Tests
- Static/diff security, authorization, realtime, OAuth2, OTP, and golden snapshot audit: pass (read-only).
- Runtime/DB/CI suites: not run inside this read-only auditor session (handled by coordinator and exact-head GitHub CI).

## Findings
- **Mandatory:** None. (Reviewer's raw classification was non-blocking pass with minor informational observations only; mapped to `PASS` per `agent_certification_gate.py` schema because zero mandatory findings exist.)
- **Non-mandatory:**
  - `SEC-148-001` (`CHANGELOG.md:13` locked npm versions): **resolved** in `6799fba1`.
  - `SEC-148-002` (timing margin in `TestV0440OAuth2IdleTimerNotReset`): **resolved** in `6799fba1`; minor optional test-depth notes remain open (reload vs HTTP sync test, forwarded `POST /api/realtime` test, `ErrRecordChanged` OTP assertion in new test file).
  - `SEC-148-003` (pre-existing): `apis/internal/systemui/templates/oauth2RedirectConfirm.html:26` closes `<form>` with `</nav>` (pre-existing at `d794b29c`, no security impact).

## Limitations
- Read-only static/diff audit only; runtime/CI/DB/test execution remains with the coordinator.
- `plugins/jsvm/internal/types/generated/types.d.ts` was verified via `types.go`/`binds.go` alignment rather than manual line-by-line review.

## Verdict
PASS
