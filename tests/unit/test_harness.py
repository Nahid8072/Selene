"""Unit tests for the Python benchmark harness (tools/benchmark_harness/harness.py).

The harness launches concurrent Git workers behind a barrier, times the batch,
and posts each trial to the Go control plane. These tests cover each function
without a database and without network access: Git runs against a local
repository in a temporary directory, and the control plane is a stub HTTP
server bound to 127.0.0.1.
"""

import json
import re
import shutil
import subprocess
import threading
import time
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

import pytest

import harness

GIT = shutil.which("git")
needs_git = pytest.mark.skipif(GIT is None, reason="git is not installed")


# ---------------------------------------------------------------- fixtures


@pytest.fixture(scope="module")
def origin(tmp_path_factory):
    """A small local repository with two commits; returns (url, head_sha, first_sha)."""
    if GIT is None:
        pytest.skip("git is not installed")
    root = tmp_path_factory.mktemp("origin")
    env = ["-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false"]

    def git(*args):
        return subprocess.check_output(["git", "-C", str(root), *env, *args], text=True).strip()

    subprocess.check_call(["git", "init", "-q", "-b", "main", str(root)])
    (root / "a.txt").write_text("first\n")
    git("add", "a.txt")
    git("commit", "-q", "-m", "first")
    first = git("rev-parse", "HEAD")
    (root / "b.txt").write_text("second\n" * 50)
    git("add", "b.txt")
    git("commit", "-q", "-m", "second")
    head = git("rev-parse", "HEAD")
    # Partial clone over file:// needs the server side to allow filters.
    git("config", "uploadpack.allowFilter", "true")
    git("config", "uploadpack.allowAnySHA1InWant", "true")
    return "file://" + str(root), head, first


class _Recorder(BaseHTTPRequestHandler):
    requests: list = []

    def do_POST(self):  # noqa: N802 (http.server naming)
        length = int(self.headers.get("Content-Length", "0"))
        body = self.rfile.read(length)
        type(self).requests.append(
            {"path": self.path, "headers": dict(self.headers), "body": json.loads(body)}
        )
        self.send_response(201)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(b"{}")

    def log_message(self, *args):
        pass


@pytest.fixture
def control_plane():
    _Recorder.requests = []
    server = HTTPServer(("127.0.0.1", 0), _Recorder)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    yield f"127.0.0.1:{server.server_port}", _Recorder.requests
    server.shutdown()
    server.server_close()


# ---------------------------------------------------------------- wall()


def test_wall_is_utc_iso8601_with_microseconds():
    stamp = harness.wall()
    assert re.fullmatch(r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{6}Z", stamp), stamp


def test_wall_is_monotonic_enough():
    first = harness.wall()
    time.sleep(0.002)
    assert harness.wall() > first


# ---------------------------------------------------------------- finish()


def test_finish_success_row_has_no_error_code():
    started = time.perf_counter_ns()
    row = harness.finish(3, "succeeded", "", "2026-01-01T00:00:00.000000Z", started)
    assert row["worker_index"] == 3
    assert row["status"] == "succeeded"
    assert row["start"] == "2026-01-01T00:00:00.000000Z"
    assert "error_code" not in row
    assert row["duration_ns"] >= 0


def test_finish_failure_row_carries_error_code():
    row = harness.finish(0, "failed", "git_failed", harness.wall(), time.perf_counter_ns())
    assert row["status"] == "failed"
    assert row["error_code"] == "git_failed"


# ---------------------------------------------------------------- run_barrier()


def test_run_barrier_returns_one_result_per_worker_in_order():
    results, batch_ns, prep_ns = harness.run_barrier(4, lambda i: {"worker_index": i, "status": "succeeded"})
    assert [r["worker_index"] for r in results] == [0, 1, 2, 3]
    assert batch_ns >= 0
    assert prep_ns == 0


@pytest.mark.parametrize("concurrency", [2, 5, 10])
def test_run_barrier_workers_overlap(concurrency):
    """Batch time is close to one worker's time, not the sum of all of them."""
    results, batch_ns, _ = harness.run_barrier(concurrency, lambda i: (time.sleep(0.1), {"i": i})[1])
    assert len(results) == concurrency
    assert batch_ns / 1e9 < 0.1 * concurrency * 0.6


def test_run_barrier_maps_worker_exception_to_git_failed():
    def work(index):
        if index == 1:
            raise RuntimeError("boom")
        return {"worker_index": index, "status": "succeeded"}

    results, _, _ = harness.run_barrier(3, work)
    assert results[0]["status"] == "succeeded"
    assert results[2]["status"] == "succeeded"
    assert results[1] == {
        "worker_index": 1,
        "status": "failed",
        "error_code": "git_failed",
        "start": results[1]["start"],
        "end": results[1]["end"],
        "duration_ns": 0,
    }


def test_run_barrier_broken_barrier_marks_all_failed(monkeypatch):
    class BrokenBarrier:
        def __init__(self, parties):
            pass

        def wait(self, timeout=None):
            raise harness.threading.BrokenBarrierError

    monkeypatch.setattr(harness.threading, "Barrier", BrokenBarrier)
    results, batch_ns, prep_ns = harness.run_barrier(3, lambda i: pytest.fail("work must not run"))
    assert all(r["status"] == "failed" and r["error_code"] == "git_failed" for r in results)
    assert (batch_ns, prep_ns) == (0, 0)


# ---------------------------------------------------------------- run()


@needs_git
def test_run_raises_on_failing_command():
    with pytest.raises(subprocess.CalledProcessError):
        harness.run(["git", "definitely-not-a-subcommand"])


def test_run_disables_terminal_prompt(monkeypatch):
    seen = {}

    def fake_run(args, check, env):
        seen.update(args=args, check=check, env=env)

    monkeypatch.setattr(harness.subprocess, "run", fake_run)
    harness.run(["git", "status"])
    assert seen["check"] is True
    assert seen["env"]["GIT_TERMINAL_PROMPT"] == "0"


# ---------------------------------------------------------------- one_worker()


@needs_git
def test_one_worker_standard_git_checks_out_pinned_sha(origin, tmp_path):
    remote, head, first = origin
    work = tmp_path / "w"
    row = harness.one_worker(remote, first, "standard_git", 7, str(work))
    assert row["status"] == "succeeded", row
    assert row["worker_index"] == 7
    got = subprocess.check_output(["git", "-C", str(work), "rev-parse", "HEAD"], text=True).strip()
    assert got == first
    assert not (work / "b.txt").exists()


@needs_git
def test_one_worker_optimized_git_uses_blobless_partial_clone(origin, tmp_path):
    remote, head, _ = origin
    work = tmp_path / "w"
    row = harness.one_worker(remote, head, "optimized_git", 0, str(work))
    assert row["status"] == "succeeded", row
    cfg = subprocess.check_output(["git", "-C", str(work), "config", "--get", "remote.origin.partialclonefilter"], text=True)
    assert cfg.strip() == "blob:none"


@needs_git
def test_one_worker_reports_filter_ignored_when_server_sends_all_blobs(tmp_path, monkeypatch):
    """If every object arrives the filter was not honoured; the worker must fail."""
    real = harness.subprocess.check_output

    def fake(args, text=True):
        if "rev-list" in args:
            return "deadbeef\n"  # no '?' => nothing missing
        if "remote.origin.promisor" in args:
            return "true\n"
        if "remote.origin.partialclonefilter" in args:
            return "blob:none\n"
        return real(args, text=text)

    monkeypatch.setattr(harness, "run", lambda args: None)
    monkeypatch.setattr(harness.subprocess, "check_output", fake)
    row = harness.one_worker("file:///unused", "a" * 40, "optimized_git", 2, str(tmp_path / "w"))
    assert row["status"] == "failed"
    assert row["error_code"] == "filter_ignored"


@needs_git
def test_one_worker_unknown_remote_is_git_failed(tmp_path):
    row = harness.one_worker("file://" + str(tmp_path / "missing"), "a" * 40, "standard_git", 0, str(tmp_path / "w"))
    assert row["status"] == "failed"
    assert row["error_code"] == "git_failed"


@needs_git
def test_one_worker_unknown_sha_is_git_failed(origin, tmp_path):
    remote, _, _ = origin
    row = harness.one_worker(remote, "f" * 40, "standard_git", 0, str(tmp_path / "w"))
    assert row["error_code"] == "git_failed"


# ---------------------------------------------------------------- run_git_batch()


@needs_git
def test_run_git_batch_runs_every_worker(origin):
    remote, head, _ = origin
    workers, batch_ns, prep_ns = harness.run_git_batch(remote, head, "standard_git", 3)
    assert [w["worker_index"] for w in workers] == [0, 1, 2]
    assert all(w["status"] == "succeeded" for w in workers)
    assert batch_ns > 0
    assert prep_ns >= 0


# ---------------------------------------------------------------- main()


def _plan(tmp_path, remote, sha, batches):
    path = tmp_path / "plan.json"
    path.write_text(json.dumps({"remote": remote, "sha": sha, "batches": batches}))
    return path


def test_main_posts_one_trial_per_batch(tmp_path, monkeypatch, control_plane):
    base, received = control_plane
    fake_workers = [{"worker_index": 0, "status": "succeeded", "start": "s", "end": "e", "duration_ns": 5}]
    monkeypatch.setattr(harness, "run_git_batch", lambda remote, sha, arm, conc: (fake_workers, 123, 4))
    plan = _plan(tmp_path, "file:///r", "a" * 40, [
        {"arm": "selene", "cache_state": "warm", "concurrency": 1, "repetition": 1},
        {"arm": "standard_git", "cache_state": "cold", "concurrency": 1, "repetition": 2},
    ])
    monkeypatch.setenv("SELENE_BENCH_PLAN", str(plan))
    monkeypatch.setenv("SELENE_BENCH_TOKEN", "tok-123")
    monkeypatch.setenv("SELENE_BENCH_RUN", "run-abc")
    monkeypatch.setenv("SELENE_BENCH_URL", base)  # no scheme: main must add http://
    monkeypatch.delenv("SELENE_BENCH_FD", raising=False)

    harness.main()

    assert len(received) == 2
    first = received[0]
    assert first["path"] == "/api/v1/benchmarks/run-abc/trials"
    assert first["headers"]["X-Selene-Bench-Token"] == "tok-123"
    assert first["body"] == {
        "arm": "selene",
        "cache_state": "warm",
        "concurrency": 1,
        "repetition": 1,
        "batch_duration_ns": 123,
        "batch_prepare_ns": 4,
        "workers": fake_workers,
    }
    assert received[1]["body"]["arm"] == "standard_git"


def test_main_waits_on_start_fd(tmp_path, monkeypatch, control_plane):
    import os

    base, received = control_plane
    read_fd, write_fd = os.pipe()
    os.write(write_fd, b"x")
    monkeypatch.setattr(harness, "run_git_batch", lambda *a: ([], 0, 0))
    monkeypatch.setenv("SELENE_BENCH_PLAN", str(_plan(tmp_path, "r", "s", [])))
    monkeypatch.setenv("SELENE_BENCH_TOKEN", "t")
    monkeypatch.setenv("SELENE_BENCH_RUN", "r")
    monkeypatch.setenv("SELENE_BENCH_URL", "http://" + base)
    monkeypatch.setenv("SELENE_BENCH_FD", str(read_fd))
    harness.main()
    assert received == []
    os.close(read_fd)
    os.close(write_fd)


def test_main_requires_plan_token_and_run(monkeypatch):
    for key in ("SELENE_BENCH_PLAN", "SELENE_BENCH_TOKEN", "SELENE_BENCH_RUN", "SELENE_BENCH_FD"):
        monkeypatch.delenv(key, raising=False)
    with pytest.raises(KeyError):
        harness.main()
