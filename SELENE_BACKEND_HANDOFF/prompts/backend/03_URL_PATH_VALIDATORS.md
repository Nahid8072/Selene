# Prompt 03 — D25–D32 URL/path validator layer (after Security Read PASS)

Implement reusable, isolated Go validators for D25–D32 only. Read the decision register, policy supplement, deployment/security doc, OpenAPI, and historical `URL_PATH_VALIDATOR_IMPLEMENTATION_REPORT.md` as a specification reference—not as proof that code exists now.

Implement:
- Production HTTPS URL syntax and canonicalization, credentials/userinfo rejection, scheme/host/port/query/IP checks, stable errors and redacted messages.
- D27 test-only injected exceptions: fixture-root-contained `file:` URL and exact `http://127.0.0.1:18080` origin. No production allow-list or environment/request switch.
- Redirect-chain validation for at most five hops, revalidating each target; no HTTP client or network call in this gate.
- ID/path containment with canonical roots, symlink checks, exact child containment, no prefix matching, and no directory creation.
- Exact artifact basenames: `config.json`, `workers.jsonl`, `metrics.json`, `summary.json`, `README.md` beneath the allowed benchmark run directory.
- Injectable address classification helper for safe/prohibited addresses. Do not connect DNS or Git in this isolated validator gate.

Tests must cover D25 order, D26 canonical form, all D27 injection restrictions, D28 redirect limit, D30 path traversal/symlink escape/no creation, D31–D32 artifact basenames, IPv4-mapped IPv6 normalization, prohibited address classes, redaction, and existing routes. No POST repository route, production DNS lookup, HTTP request, Git command, migration, or frontend change.

Run Go formatting/tests/vet/build and create `docs/backend/URL_PATH_VALIDATOR_IMPLEMENTATION_REPORT.md`. State clearly that validators do not equal registration DNS enforcement or fetch permission. Stop.
