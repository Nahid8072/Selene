# Prompt 02 — Security Read gate (after Milestone 1 PASS)

Implement only `GET /api/v1/security`, using the exact `SecurityStatus` in `docs/backend/openapi.yaml` and D13. This gate is separate from Milestone 1 and requires its PASS report first.

Response is a fixed read-only document with exactly seven fields:
- `enforcement: "not_enforced"`
- `iam: "deferred"`
- `api_keys: "deferred"`
- `enterprise_credentials: "deferred"`
- `email: "deferred"`
- `webhooks: "deferred"`
- `correlation_id`

Echo a valid `X-Correlation-ID` under the existing rule, otherwise generate one, and set the response header. Do not read credentials, environment secrets, or PostgreSQL for this static response. Do not add authentication, API keys, roles, middleware, or any other route. Do not modify frontend files.

Add exact-field and correlation tests, prove credentials are not used, preserve `/healthz` and `/readyz`, run Go checks, create `docs/backend/SECURITY_READ_IMPLEMENTATION_REPORT.md`, and stop.
