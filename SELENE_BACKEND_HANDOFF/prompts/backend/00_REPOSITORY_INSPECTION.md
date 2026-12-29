# Prompt 00 — Selene repository inspection (read-only)

Inspect the existing local Selene repository before implementation. The frontend has been pushed by the project owner; preserve it exactly.

Read `PROJECT_CONTEXT.md`, `AGENTS.md`, the current backend docs, and the Foundation Pack. Inspect the repository tree, current Git branch/status/remotes, frontend package files, and whether any Go module, migrations, backend tests, or PostgreSQL configuration already exist.

Do not create, edit, delete, initialize, format, install, migrate, or commit anything. In particular, do not recreate the frontend and do not initialize a replacement repository if Git already exists.

Report:
1. Current repository root and Git status/remotes (redact credentials).
2. Frontend entry points and current build scripts.
3. Whether any backend source exists; list exact files if so.
4. Whether docs are present and any conflicts/duplicates.
5. Required environment prerequisites for PostgreSQL 16 and Go.
6. The smallest safe next step: Milestone 1 foundation only.

Stop after the report.
