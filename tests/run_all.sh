#!/usr/bin/env bash
# Runs every Selene test suite and writes the results to tests/reports/.
#
#   tests/reports/unit/  Go unit tests + coverage, pytest unit tests + coverage
#   tests/reports/e2e/   Selenium HTML report, JUnit XML, screenshots
#   tests/reports/api/   Newman (Postman) HTML report, JUnit XML, CLI log
#
# Needs: Go, Python 3.11+, Chrome, Node (newman), and for e2e/api the running
# stack described in tests/README.md. SELENE_TEST_DATABASE_URL turns on the Go
# PostgreSQL integration tests; without it they are skipped, not passed.
set -uo pipefail
cd "$(dirname "$0")"
ROOT=..
R=reports
mkdir -p $R/unit $R/e2e $R/api
status=0

echo "== Go unit tests (go test -cover)"
( cd $ROOT && go test -p 1 -count=1 -coverprofile=tests/$R/unit/go-coverage.out ./... ) 2>&1 | tee $R/unit/go-test.txt
[ "${PIPESTATUS[0]}" -eq 0 ] || status=1
( cd $ROOT && go tool cover -func=tests/$R/unit/go-coverage.out ) > $R/unit/go-coverage.txt
( cd $ROOT && go tool cover -html=tests/$R/unit/go-coverage.out -o tests/$R/unit/go-coverage.html )
tail -1 $R/unit/go-coverage.txt

echo "== Python unit tests (pytest + coverage)"
python -m pytest unit $ROOT/tools/benchmark_harness/test_launch.py \
  --cov --cov-config=.coveragerc \
  --cov-report=term-missing --cov-report=html:$R/unit/python-coverage-html --cov-report=xml:$R/unit/python-coverage.xml \
  --junitxml=$R/unit/pytest-junit.xml --html=$R/unit/pytest-report.html --self-contained-html \
  2>&1 | tee $R/unit/pytest.txt
[ "${PIPESTATUS[0]}" -eq 0 ] || status=1
rm -f $R/unit/python-coverage-html/.gitignore   # coverage.py adds one; keep the report committable

echo "== E2E tests (pytest + Selenium)"
python -m pytest e2e -v \
  --junitxml=$R/e2e/e2e-junit.xml --html=$R/e2e/e2e-report.html --self-contained-html \
  2>&1 | tee $R/e2e/e2e.txt
[ "${PIPESTATUS[0]}" -eq 0 ] || status=1

echo "== API tests (Postman collection via newman)"
newman run api/selene.postman_collection.json -e api/selene.local.postman_environment.json \
  --reporters cli,junit,htmlextra \
  --reporter-junit-export $R/api/newman-junit.xml \
  --reporter-htmlextra-export $R/api/newman-report.html \
  2>&1 | tee $R/api/newman.txt
[ "${PIPESTATUS[0]}" -eq 0 ] || status=1

exit $status
