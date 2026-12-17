# Selene test suites

Everything lives here. Results from the last run are saved in `reports/`.

| Suite | Tool | Location | Report |
|---|---|---|---|
| Unit, Go backend | `go test -cover` | `internal/**/_test.go` (Go requires tests beside the code) | `reports/unit/go-test.txt`, `go-coverage.txt`, `go-coverage.html` |
| Unit, Python benchmark harness | pytest + pytest-cov | `unit/test_harness.py` | `reports/unit/pytest-report.html`, `pytest.txt`, `python-coverage-html/` |
| End-to-end | pytest + Selenium (Chrome) | `e2e/test_flows.py` | `reports/e2e/e2e-report.html`, `e2e.txt`, `screenshots/` |
| API | Postman collection, run with newman | `api/selene.postman_collection.json` | `reports/api/newman-report.html`, `newman.txt`, `newman-junit.xml` |

## Why pytest does not cover the Go code

The control plane is written in Go, and pytest cannot unit-test Go functions.
So backend unit tests use Go's own test framework, with coverage from
`go test -cover`. pytest runs the Python parts: the benchmark harness unit
tests and the Selenium end-to-end suite. New Go unit tests for the benchmark
configuration parser and paging are in `internal/registry/configuration_test.go`.

## What the E2E suite covers

Selene v1 has no user accounts: IAM, sign-up and login are deferred by the
project decisions, and `GET /api/v1/security` reports `iam: deferred`. So the
E2E suite covers the flows the product actually has:

1. Dashboard shows live health, readiness and security state.
2. Register a repository, then find it in the Repositories list and open its detail page.
3. Synchronise a mirror (github.com/go-chi/chi) and see its pinned commit, cache and refs.
4. Provision a workspace from a pinned commit, inspect it, destroy it.
5. Navigate every screen from the sidebar and from the Ctrl+K command palette.
6. Negative paths: unknown repository and workspace, unknown route, write controls kept disabled (D24).

The UI is read-only by policy, so the tests create data through the HTTP API
and use the browser to check what a user sees.

## Running

Prerequisites: Go, Python 3.11+, Node 20+, Google Chrome, PostgreSQL 16, Git, and network access to github.com.

```bash
# 1. PostgreSQL 16 with a database named selene
createdb selene

# 2. Control plane (from the repository root)
export SELENE_DATABASE_URL='postgres://postgres@127.0.0.1:5432/selene?sslmode=disable'
export SELENE_DATA_DIR=/tmp/selene-data     # native Linux filesystem
go run ./cmd/selene &                       # serves http://127.0.0.1:8080

# 3. Frontend
npm ci && npx vite --host 127.0.0.1 --port 5173 &

# 4. Test tools
python -m pip install -r tests/requirements.txt
npm install -g newman newman-reporter-htmlextra

# 5. Everything, reports written to tests/reports/
SELENE_TEST_DATABASE_URL="$SELENE_DATABASE_URL" tests/run_all.sh
```

Single suites:

```bash
cd tests
python -m pytest unit --cov --cov-config=.coveragerc     # Python unit tests
python -m pytest e2e -v                                   # Selenium (E2E_HEADED=1 to watch)
newman run api/selene.postman_collection.json -e api/selene.local.postman_environment.json
```

Without `SELENE_TEST_DATABASE_URL` the Go PostgreSQL integration tests are
skipped, not passed. The Go tests migrate the database they are given, and it
must be named `selene`. Selenium Manager downloads a matching chromedriver;
set `CHROMEDRIVER=/path/to/chromedriver` to use your own.

The Postman collection can also be imported into the Postman app together with
`api/selene.local.postman_environment.json`. Run the folders in order, since later
folders use ids saved by earlier ones.
