"""Fixtures for the Selenium end-to-end suite.

The suite drives a real Chrome against the running Selene stack:
  * Go control plane (default http://127.0.0.1:8080) backed by PostgreSQL 16
  * Vite frontend    (default http://127.0.0.1:5173) proxying /api to the control plane

Override with SELENE_UI_URL / SELENE_API_URL. Set CHROMEDRIVER to a driver path,
otherwise Selenium Manager finds one. Set E2E_HEADED=1 to watch the browser.
"""

import os
import time
import uuid
from pathlib import Path

import pytest
import requests
from selenium import webdriver
from selenium.webdriver.chrome.service import Service
from selenium.webdriver.support.ui import WebDriverWait

UI = os.environ.get("SELENE_UI_URL", "http://127.0.0.1:5173").rstrip("/")
API = os.environ.get("SELENE_API_URL", "http://127.0.0.1:8080").rstrip("/")
SHOTS = Path(__file__).resolve().parents[1] / "reports" / "e2e" / "screenshots"
CHI = "https://github.com/go-chi/chi.git"


def _up(url):
    try:
        return requests.get(url, timeout=3).ok
    except requests.RequestException:
        return False


@pytest.fixture(scope="session", autouse=True)
def stack():
    if not _up(API + "/readyz"):
        pytest.skip(f"Selene control plane is not ready at {API}/readyz")
    if not _up(UI + "/"):
        pytest.skip(f"Selene frontend is not serving at {UI}")


@pytest.fixture(scope="session")
def driver(stack):
    opts = webdriver.ChromeOptions()
    if not os.environ.get("E2E_HEADED"):
        opts.add_argument("--headless=new")
    opts.add_argument("--no-sandbox")
    opts.add_argument("--disable-dev-shm-usage")
    opts.add_argument("--window-size=1440,960")
    service = Service(os.environ["CHROMEDRIVER"]) if os.environ.get("CHROMEDRIVER") else Service()
    drv = webdriver.Chrome(options=opts, service=service)
    drv.implicitly_wait(0)
    yield drv
    drv.quit()


@pytest.fixture
def wait(driver):
    return WebDriverWait(driver, 15)


@pytest.fixture
def shot(driver, request):
    """Call shot("label") to save a screenshot as evidence in reports/e2e/screenshots."""
    SHOTS.mkdir(parents=True, exist_ok=True)

    def take(label):
        path = SHOTS / f"{request.node.name}__{label}.png"
        driver.save_screenshot(str(path))
        return path

    return take


class Api:
    """Thin client used to set up state the read-only UI cannot create itself."""

    def __init__(self, base):
        self.base = base

    def get(self, path, **kw):
        return requests.get(self.base + path, timeout=30, **kw)

    def post(self, path, body=None):
        return requests.post(self.base + path, json=body, timeout=30)

    def delete(self, path):
        return requests.delete(self.base + path, timeout=30)

    def register(self, name, remote, branch="main", provider="github"):
        return self.post("/api/v1/repositories", {
            "name": name, "remote_url": remote, "default_branch": branch, "provider": provider,
        })

    def find_repository(self, remote):
        page = 1
        while True:
            body = self.get(f"/api/v1/repositories?page={page}&page_size=100").json()
            for row in body["data"]:
                if row["remote_url"] == remote:
                    return row
            if page * body["page_size"] >= body["total"]:
                return None
            page += 1

    def wait_operation(self, operation_id, timeout=180):
        deadline = time.time() + timeout
        while time.time() < deadline:
            op = self.get(f"/api/v1/operations/{operation_id}").json()
            if op["status"] not in ("pending", "running"):
                return op
            time.sleep(1)
        raise AssertionError(f"operation {operation_id} did not finish in {timeout}s")


@pytest.fixture(scope="session")
def api():
    return Api(API)


@pytest.fixture(scope="session")
def synced_chi(api):
    """chi registered and mirrored. Reuses the row if an earlier run registered it."""
    resp = api.register("chi", CHI, branch="master")
    if resp.status_code == 201:
        repo = resp.json()
    else:
        assert resp.status_code == 409, resp.text
        repo = api.find_repository(CHI)
    if repo["status"] != "ready":
        start = api.post(f"/api/v1/repositories/{repo['id']}/sync")
        assert start.status_code == 202, start.text
        op = api.wait_operation(start.json()["operation_id"])
        if op["status"] != "succeeded":
            pytest.skip(f"chi mirror sync did not succeed: {op.get('error_code')}")
        repo = api.get(f"/api/v1/repositories/{repo['id']}").json()
    return repo


@pytest.fixture
def unique():
    return uuid.uuid4().hex[:10]
