"""End-to-end user flows for the Selene dashboard, driven by Selenium.

Selene v1 has no user accounts: IAM, sign-up and login are deferred by the
project decisions (see docs/backend/DECISIONS.md and GET /api/v1/security).
So the key flows covered here are the ones the product actually has:

  1. Open the dashboard and see live control-plane health and readiness.
  2. Register a repository and find it in the Repositories list and detail page.
  3. Synchronise a repository mirror and see its pinned commit and refs.
  4. Provision an agent workspace from a pinned commit, inspect it, destroy it.
  5. Navigate every screen from the sidebar and the Ctrl+K command palette.
  6. Error handling: unknown records, unknown routes, and disabled write controls.

The UI is read-only by policy (D24), so writes go through the HTTP API and the
browser verifies what the user sees.
"""

import time

import pytest
from selenium.common.exceptions import NoSuchElementException, StaleElementReferenceException
from selenium.webdriver.common.by import By
from selenium.webdriver.common.keys import Keys
from selenium.webdriver.support import expected_conditions as EC

from conftest import UI

pytestmark = pytest.mark.e2e


def main_text(driver):
    try:
        return driver.find_element(By.TAG_NAME, "main").text
    except (StaleElementReferenceException, NoSuchElementException):
        return ""


def wait_text(wait, text):
    wait.until(lambda d: text in main_text(d), message=f"'{text}' never appeared on the page")


def heading(driver):
    try:
        found = driver.find_elements(By.CSS_SELECTOR, "main h1")
        return found[0].text if found else ""
    except StaleElementReferenceException:  # React re-rendered between find and read
        return ""


# ------------------------------------------------------------ 1. dashboard health


def test_overview_shows_live_health_and_readiness(driver, wait, shot):
    driver.get(UI + "/")
    wait_text(wait, "GET /readyz")
    wait_text(wait, "ready")
    text = main_text(driver)
    assert "GET /healthz" in text
    assert "up" in text
    assert "not_enforced" in text  # security read comes from the live API
    assert driver.title == "Selene"
    shot("overview")


# ------------------------------------------------------------ 2. register a repository


def test_register_repository_appears_in_list_and_details(driver, wait, api, shot, unique):
    name = f"e2e-{unique}"
    remote = f"https://github.com/selene-e2e/{name}.git"
    resp = api.register(name, remote, branch="main")
    assert resp.status_code == 201, resp.text
    repo = resp.json()

    driver.get(UI + "/repositories")
    wait.until(lambda d: heading(d) == "Repositories")
    # The list is paged 20 at a time; walk pages until the new row shows up.
    link = None
    for _ in range(50):
        wait.until(lambda d: "Loading repositories." not in main_text(d))
        found = driver.find_elements(By.LINK_TEXT, name)
        if found:
            link = found[0]
            break
        nxt = driver.find_element(By.XPATH, "//button[normalize-space()='Next']")
        if not nxt.is_enabled():
            break
        nxt.click()
        time.sleep(0.3)
    assert link is not None, f"{name} not listed"
    row = link.find_element(By.XPATH, "./ancestor::tr")
    assert "registered" in row.text
    assert "main" in row.text
    shot("list")

    link.click()
    wait.until(EC.url_contains(f"/repositories/{repo['id']}"))
    wait_text(wait, remote)
    text = main_text(driver)
    assert repo["id"] in text
    assert "registered" in text
    shot("details")


def test_duplicate_registration_is_rejected_and_not_listed_twice(driver, wait, api, unique):
    name = f"dup-{unique}"
    remote = f"https://github.com/selene-e2e/{name}.git"
    assert api.register(name, remote).status_code == 201
    second = api.register(name, remote)
    assert second.status_code == 409
    assert second.json()["error"]["code"] == "repository_already_registered"
    listed = [r for r in api.get("/api/v1/repositories?page_size=100").json()["data"] if r["remote_url"] == remote]
    assert len(listed) <= 1


# ------------------------------------------------------------ 3. sync a mirror


def test_synced_repository_shows_pinned_commit_cache_and_refs(driver, wait, synced_chi, shot):
    driver.get(UI + f"/repositories/{synced_chi['id']}")
    wait_text(wait, synced_chi["cached_commit"])
    text = main_text(driver)
    assert "ready" in text
    assert "refs/heads/master" in text
    assert "Object format" in text and "sha1" in text
    # Measurements the API cannot give must be shown as unavailable, never as zero.
    assert "Hit rate and eviction count are not returned by this API." in text
    shot("synced")


# ------------------------------------------------------------ 4. workspace lifecycle


def test_workspace_provision_inspect_and_destroy(driver, wait, api, synced_chi, shot, unique):
    name = f"ws-{unique}"
    resp = api.post("/api/v1/workspaces", {
        "repository_id": synced_chi["id"],
        "commit_sha": synced_chi["cached_commit"],
        "name": name,
        "agent_label": "e2e-agent",
    })
    assert resp.status_code == 202, resp.text
    ws_id = resp.json()["workspace_id"]
    op = api.wait_operation(resp.json()["operation_id"])
    assert op["status"] == "succeeded", op

    driver.get(UI + "/workspaces")
    wait.until(lambda d: name in main_text(d))
    row = driver.find_element(By.XPATH, f"//tr[.//*[normalize-space()='{name}']]")
    assert "ready" in row.text and "e2e-agent" in row.text
    shot("list")

    driver.get(UI + f"/workspaces/{ws_id}")
    wait_text(wait, "HEAD")
    text = main_text(driver)
    assert text.count(synced_chi["cached_commit"]) >= 2  # base commit and HEAD agree
    assert "ready" in text
    shot("ready")

    destroy = api.delete(f"/api/v1/workspaces/{ws_id}")
    assert destroy.status_code == 202, destroy.text
    api.wait_operation(destroy.json()["operation_id"])
    driver.refresh()
    wait_text(wait, "destroyed")
    shot("destroyed")


# ------------------------------------------------------------ 5. navigation


SIDEBAR = [
    ("Overview", "/"),
    ("Repositories", "/repositories"),
    ("Agent Workspaces", "/workspaces"),
    ("Cache Engine", "/cache"),
    ("Cache Nodes", "/cache/nodes"),
    ("Workloads", "/workloads"),
    ("Benchmarks", "/benchmarks"),
    ("Benchmark Results", "/benchmarks/results"),
    ("Observability", "/observability"),
    ("API & Integrations", "/integrations"),
    ("Security & Access Control", "/security"),
    ("Settings", "/settings"),
]


@pytest.mark.parametrize("label,path", SIDEBAR, ids=[p for _, p in SIDEBAR])
def test_sidebar_navigation(driver, wait, label, path):
    driver.get(UI + "/")
    nav = wait.until(EC.presence_of_element_located((By.CSS_SELECTOR, "nav.sidebar-nav")))
    nav.find_element(By.XPATH, f".//button[normalize-space()='{label}']").click()
    wait.until(lambda d: d.current_url.rstrip("/") == (UI + path).rstrip("/"))
    wait.until(lambda d: heading(d) != "", message=f"{path} rendered no page heading")


def test_command_palette_navigates_to_page(driver, wait, shot):
    driver.get(UI + "/")
    wait.until(EC.presence_of_element_located((By.TAG_NAME, "main")))
    driver.find_element(By.TAG_NAME, "body").send_keys(Keys.CONTROL, "k")
    box = wait.until(EC.visibility_of_element_located((By.CSS_SELECTOR, "input[aria-label='Search sample records']")))
    box.send_keys("Agent Workspaces")
    shot("palette")
    box.send_keys(Keys.ENTER)
    wait.until(EC.url_to_be(UI + "/workspaces"))
    wait.until(lambda d: heading(d) == "Agent Workspaces")


def test_command_palette_closes_on_escape(driver, wait):
    driver.get(UI + "/repositories")
    wait.until(EC.presence_of_element_located((By.TAG_NAME, "main")))
    driver.find_element(By.TAG_NAME, "body").send_keys(Keys.CONTROL, "k")
    wait.until(EC.visibility_of_element_located((By.CSS_SELECTOR, "[role='dialog'][aria-labelledby='command-palette-title']")))
    driver.switch_to.active_element.send_keys(Keys.ESCAPE)
    wait.until(EC.invisibility_of_element_located((By.CSS_SELECTOR, "[aria-labelledby='command-palette-title']")))
    assert driver.current_url == UI + "/repositories"


# ------------------------------------------------------------ 6. negative paths


def test_unknown_repository_shows_not_found(driver, wait, shot):
    driver.get(UI + "/repositories/00000000-0000-4000-8000-000000000000")
    wait_text(wait, "Repository not available")
    assert "not_found" in main_text(driver)
    assert driver.find_element(By.XPATH, "//main//button[normalize-space()='Retry']").is_enabled()
    shot("not_found")


def test_unknown_workspace_shows_not_found(driver, wait):
    driver.get(UI + "/workspaces/not-a-workspace")
    wait_text(wait, "Workspace not available")
    assert "not_found" in main_text(driver)


def test_unknown_route_redirects_to_overview(driver, wait):
    driver.get(UI + "/this/route/does/not/exist")
    wait.until(EC.url_to_be(UI + "/"))


@pytest.mark.parametrize("path,label", [
    ("/repositories", "Add Repository"),
    ("/workspaces", "Create Workspace"),
    ("/workspaces", "Destroy Workspace"),
])
def test_write_controls_stay_disabled(driver, wait, path, label):
    """D24: the UI must not offer operational writes until integration is approved."""
    driver.get(UI + path)
    button = wait.until(EC.presence_of_element_located((By.XPATH, f"//main//button[normalize-space()='{label}']")))
    assert not button.is_enabled()
