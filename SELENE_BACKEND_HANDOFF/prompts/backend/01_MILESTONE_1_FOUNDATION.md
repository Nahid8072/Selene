# Prompt 01 — Rebuild Selene Milestone 1 backend foundation

This is the first implementation milestone after the source-loss recovery. The project owner authorizes only Milestone 1 in this prompt.

## Read first

Read `PROJECT_CONTEXT.md`, `AGENTS.md`, `docs/backend/DECISIONS.md`, `docs/backend/DATABASE_SCHEMA_AND_INVARIANTS.md`, `docs/backend/DEPLOYMENT_AND_SECURITY.md`, `docs/backend/STATE_MACHINES_AND_RECOVERY.md`, `docs/backend/MILESTONE_1_READINESS.md`, and relevant Foundation Pack sections. Inspect the existing repo and preserve all frontend files.

## Scope

1. Establish the Go module and minimal project structure for one Go control-plane process.
2. Implement PostgreSQL 16 connection/configuration and refuse any other PostgreSQL major version. Do not silently use SQLite or a different PostgreSQL major.
3. Add the initial migration for exactly the ten approved tables in the schema document: `repositories`, `cache_entries`, `cache_leases`, `workspaces`, `operations`, `operation_events`, `datasets`, `benchmark_configurations`, `benchmark_runs`, `benchmark_trials`. Include all documented constraints, indexes, public views, and deferred failed-workspace lease constraint behavior. No `workloads` or `jobs` tables.
4. Run one Go process bound to `127.0.0.1` only; a non-loopback bind must fail startup.
5. Implement only `GET /healthz` and `GET /readyz`:
   - `/healthz` is process liveness and must not use PostgreSQL as its liveness check.
   - `/readyz` performs a real PostgreSQL ping and verifies expected schema version; return 503 when unavailable/not migrated and 200 only when ready.
6. Keep API and PostgreSQL loopback-only. Do not expose secrets or filesystem paths.

## Must not implement in this milestone

No `GET /api/v1/security`, repository list/create/sync, DNS, Git fetch/clone, workspaces, cache operations, benchmark routes, metrics, workloads/jobs, IAM, API keys, or frontend changes. No confirm control may be enabled.

## Data safety

Do not run migrations against a pre-existing user database without explicit confirmation. Use a new isolated development database named `selene` or an explicitly isolated test database; inspect target DB identity before any migration. Never drop or truncate user data. If PostgreSQL 16 is not available from the selected Linux distribution/package source, stop and report; do not install another major version.

## Tests and exit gate

Test schema migration on an isolated PostgreSQL 16 instance, including table count, public-view path omission, ID/status constraints, indexes, and failed-workspace lease cleanup triggers. Test loopback bind rejection. Test `/healthz` with DB unavailable and `/readyz` with DB unavailable/available. Add regression tests.

Run `gofmt`, `go test ./...`, `go vet ./...`, `go build ./...`, and report exact results. Do not claim skipped integration tests passed.

Create `docs/backend/MILESTONE_1_IMPLEMENTATION_REPORT.md` with files changed, migration/schema evidence, route evidence, test/build/vet results, database safety evidence, and remaining limitations. Stop. Do not start Security Read.
