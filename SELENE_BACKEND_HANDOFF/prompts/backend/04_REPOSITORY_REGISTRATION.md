# Prompt 04 — Implement `POST /api/v1/repositories` (D22–D44)

This gate may start only after Milestone 1, Security Read, and D25–D32 validator gates have passed in this current checkout. Read all current contracts first. Historical reports do not prove source exists.

Implement only `POST /api/v1/repositories` with the exact D22–D44 contract.

## D44 first-failure-wins order

1. Parse JSON. Empty/malformed/non-object/duplicate property → `400 invalid_request_body`.
2. Credential keys (`access_token`, `credential`, `authorization`) → `400 credentials_not_accepted`.
3. Unknown keys → `400 unknown_field`. Only exact, case-sensitive `name`, `remote_url`, `provider`, `default_branch` allowed. Client `id` rejected.
4. Wrong field type or explicit null/non-string provider → `400 invalid_request_body`; unsupported provider string → `400 invalid_provider`.
5. Name D37 → `400 invalid_repository_name`.
6. Default branch D37 → `400 invalid_default_branch`.
7. Remote URL D25/D26, preserving D25 internal first-match order.
8. Storage D42 before DNS. Missing/unsafe `SELENE_DATA_DIR` → `500 storage_path_unavailable`; containment breach remains `path_rejected`. Registration creates no directory.
9. DNS D35/D38. Hostnames use a child of `r.Context()` with a 5-second maximum; earlier parent cancellation/deadline wins; no retry/cache. IP literal skips lookup. Prohibited answer including any bad member in a mixed answer → `400 remote_address_rejected`; NXDOMAIN/no usable address → `400 remote_unresolvable`; timeout/cancel/temporary/unsafe-to-prove → `503 dns_resolution_failed`.
10. Atomic transaction: repository row, empty cache entry, `repository_registered` event with its own UUIDv4 and `{}` attributes. `201` only after commit. Only `repositories_remote_url_key` maps to `409 repository_already_registered`; every other DB/transaction failure maps to `500 not_persisted`. All three rows roll back together.

## Other accepted details

- Repository ID is server-generated canonical lowercase hyphenated UUIDv4.
- Omitted provider exact-host inference: github.com → github; gitlab.com → gitlab; otherwise other. Never infer self_hosted. Explicit valid provider is preserved.
- D36 duplicate comparison is based on sanitized URL; no preliminary duplicate query. Unique constraint is the race safeguard.
- D37 name trim/1–128 Unicode code points/no Unicode control chars. Branch uses `git check-ref-format` short ref rules, no rewriting and no remote branch lookup.
- D42 stores absolute `<SELENE_DATA_DIR>/repos/<uuid>.git` path. Root must exist and be safe; `repos/` can be absent. No directories, mirrors, clones, or Git operations during registration.
- Do not claim registration-time DNS or a second lookup solves DNS rebinding. Actual Git fetch pinning/restricted destination is future mandatory work.

## Required tests

Test every D44 stage and pairwise precedence cases; exact status/code mappings; provider inference; independent UUIDs; normalized duplicate handling and concurrent insert; storage containment and symlink behavior; fake resolver with parent cancellation/deadline and five-second cap; mixed DNS answers; three-row rollback on each insert failure; and no writes before all stages pass. No live public DNS in tests. Use isolated PostgreSQL 16 test DB only.

Do not implement sync, Git fetch, workspaces, cache actions, benchmarks, or frontend changes. Run `gofmt`, full tests, `go vet`, build. Create `docs/backend/REPOSITORY_REGISTRATION_IMPLEMENTATION_REPORT.md`; report exact evidence and limitations. Stop.
