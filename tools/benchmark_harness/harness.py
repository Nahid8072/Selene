#!/usr/bin/env python3
"""Git benchmark harness. It does not open a database."""

import json
import shutil
import signal
import os
import subprocess
import tempfile
import threading
import time
import urllib.request
from datetime import datetime, timezone

from manifest import verify_workspace

# Match the existing 15-minute network phase ceiling; no retries.
GIT_TIMEOUT = 15 * 60
HTTP_TIMEOUT = 30
cleanup_deferred = threading.Event()


def wall() -> str:
    return datetime.now(timezone.utc).isoformat(timespec="microseconds").replace("+00:00", "Z")


def run(args: list[str], capture=False) -> str:
    # Keep descendants in the Go-managed group with its inherited cookie.
    # A temporary output file avoids communicate() hanging on an orphan's pipe.
    if cleanup_deferred.is_set():
        raise subprocess.TimeoutExpired(args, GIT_TIMEOUT)
    with tempfile.TemporaryFile() as output:
        child = subprocess.Popen(args, stdout=output, stderr=subprocess.DEVNULL,
                                 env={**os.environ, "GIT_TERMINAL_PROMPT": "0"})
        deadline = time.monotonic() + GIT_TIMEOUT
        while True:
            remaining = deadline - time.monotonic()
            if remaining <= 0 or cleanup_deferred.is_set():
                cleanup_deferred.set()
                child.kill()  # Direct, unreaped child, never a saved PID/PGID.
                try:
                    child.wait(timeout=2)
                except subprocess.TimeoutExpired:
                    os._exit(1)  # Go retains the identity and reconciles the group.
                raise subprocess.TimeoutExpired(args, GIT_TIMEOUT)
            try:
                child.wait(timeout=min(remaining, 0.1))
                break
            except subprocess.TimeoutExpired:
                continue
        if child.returncode:
            raise subprocess.CalledProcessError(child.returncode, args)
        if capture:
            output.seek(0)
            return output.read().decode("utf-8")
    return ""


def run_barrier(concurrency: int, work):
    """Run work(i) in concurrency threads released together.

    Returns worker results, batch duration in nanoseconds, and preparation
    nanoseconds. Batch duration starts when the barrier releases and ends at
    the last provisioning completion, excluding verification and cleanup.
    It is not the sum of worker durations.
    """
    barrier = threading.Barrier(concurrency)
    results = [None] * concurrency
    ended = [None] * concurrency
    release = {"ns": None}
    lock = threading.Lock()

    def run_one(index: int) -> None:
        try:
            barrier.wait(timeout=120)
        except threading.BrokenBarrierError:
            now = wall()
            results[index] = {
                "worker_index": index,
                "status": "failed",
                "error_code": "git_failed",
                "start": now,
                "end": now,
                "duration_ns": None,
            }
            ended[index] = time.perf_counter_ns()
            return
        with lock:
            if release["ns"] is None:
                release["ns"] = time.perf_counter_ns()
        try:
            results[index] = work(index)
        except Exception:
            now = wall()
            results[index] = {
                "worker_index": index,
                "status": "failed",
                "error_code": "git_failed",
                "start": now,
                "end": now,
                "duration_ns": None,
            }
        ended[index] = results[index].pop("_provision_end_ns", time.perf_counter_ns())

    threads = [threading.Thread(target=run_one, args=(i,), name=f"selene-bench-{i}") for i in range(concurrency)]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join()
    if release["ns"] is None:
        return results, 0, 0
    return results, max(ended) - release["ns"], 0


def one_worker(remote: str, sha: str, arm: str, index: int, work: str, manifest: dict) -> dict:
    start_wall = wall()
    started = time.perf_counter_ns()
    try:
        cmd = ["git", "clone", "--no-checkout"]
        if arm == "optimized_git":
            cmd.append("--filter=blob:none")
        cmd.extend([remote, work])
        run(cmd)
        if arm == "optimized_git":
            promisor = run(["git", "-C", work, "config", "--get", "remote.origin.promisor"], capture=True).strip()
            filt = run(["git", "-C", work, "config", "--get", "remote.origin.partialclonefilter"], capture=True).strip()
            missing = run(["git", "-C", work, "rev-list", "--objects", "--missing=print", sha], capture=True)
            if promisor != "true" or filt != "blob:none" or "?" not in missing:
                return verified_result(work, manifest, finish(index, "failed", "filter_ignored", start_wall, started))
        run(["git", "-C", work, "checkout", "--detach", sha])
        return verified_result(work, manifest, finish(index, "succeeded", "", start_wall, started))
    except subprocess.TimeoutExpired:
        return finish(index, "failed", "git_timeout", start_wall, started)
    except (subprocess.CalledProcessError, OSError):
        return verified_result(work, manifest, finish(index, "failed", "git_failed", start_wall, started))


def verified_result(work, manifest, row):
    try:
        verify_workspace(work, manifest)
    except (OSError, ValueError, KeyError, TypeError):
        if row["status"] == "succeeded":
            row["status"], row["error_code"] = "failed", "content_mismatch"
    return row


def finish(index: int, status: str, error: str, start_wall: str, started: int) -> dict:
    ended = time.perf_counter_ns()
    row = {
        "_provision_end_ns": ended,
        "worker_index": index,
        "status": status,
        "start": start_wall,
        "end": wall(),
        "duration_ns": ended - started,
    }
    if error:
        row["error_code"] = error
    return row


def run_git_batch(remote: str, sha: str, arm: str, concurrency: int,
                  manifest: dict, clone_root: str) -> tuple[list[dict], int, int]:
    prep_started = time.perf_counter_ns()
    # Only this private batch directory is cleaned, using fd-safe rmtree.
    if not shutil.rmtree.avoids_symlink_attacks:
        raise RuntimeError("safe_cleanup_unavailable")
    root_fd = os.open(clone_root, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    batch_root = None
    try:
        batch_root = tempfile.mkdtemp(prefix="batch-", dir=f"/proc/{os.getpid()}/fd/{root_fd}")
        dirs = [os.path.join(batch_root, str(i)) for i in range(concurrency)]
        for directory in dirs:
            os.mkdir(directory, 0o700)
        prep_ns = time.perf_counter_ns() - prep_started
        results, batch_ns, _ = run_barrier(
            concurrency,
            lambda index: one_worker(remote, sha, arm, index, dirs[index], manifest),
        )
        return results, batch_ns, prep_ns
    finally:
        # Timeout descendants may still write. Go cleans this directory only
        # after its cookie/start-time/pidfd supervisor confirms group exit.
        try:
            if batch_root is not None and not cleanup_deferred.is_set():
                shutil.rmtree(os.path.basename(batch_root), dir_fd=root_fd)
        finally:
            os.close(root_fd)


def stage_result(runtime: str, body: bytes) -> None:
    fd, name = tempfile.mkstemp(prefix=".result-", dir=runtime)
    try:
        with os.fdopen(fd, "wb") as stream:
            stream.write(body)
            stream.flush()
            os.fsync(stream.fileno())
        os.replace(name, os.path.join(runtime, "pending-result.json"))
        directory = os.open(runtime, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
        try:
            os.fsync(directory)
        finally:
            os.close(directory)
    finally:
        if os.path.exists(name):
            os.unlink(name)


def submit_result(base: str, run_id: str, token: str, body: bytes) -> None:
    req = urllib.request.Request(
        base.rstrip("/") + "/api/v1/benchmarks/" + run_id + "/trials",
        data=body, method="POST",
        headers={"X-Selene-Bench-Token": token, "Content-Type": "application/json"},
    )
    # urlopen's timeout bounds socket operations; the timer also bounds a peer
    # that keeps sending partial headers. Submission runs on the main thread.
    def expired(_signum, _frame):
        raise TimeoutError("result_submission_timeout")
    previous = signal.signal(signal.SIGALRM, expired)
    signal.setitimer(signal.ITIMER_REAL, HTTP_TIMEOUT)
    try:
        with urllib.request.urlopen(req, timeout=HTTP_TIMEOUT) as response:
            if response.status != 201:
                raise RuntimeError("result_submission_failed")
    finally:
        signal.setitimer(signal.ITIMER_REAL, 0)
        signal.signal(signal.SIGALRM, previous)


def main() -> None:
    fd = os.environ.get("SELENE_BENCH_FD")
    if fd:
        gate = int(fd)
        try:
            ready_fd = os.environ.get("SELENE_BENCH_READY_FD")
            if ready_fd:
                ready = int(ready_fd)
                try:
                    os.write(ready, b"\x01")
                finally:
                    os.close(ready)
            if os.read(gate, 1) != b"\x01":
                raise SystemExit(1)
        finally:
            os.close(gate)
    runtime = os.path.dirname(os.environ["SELENE_BENCH_PLAN"])
    with open(os.environ["SELENE_BENCH_PLAN"], encoding="utf-8") as stream:
        plan = json.load(stream)
    with open(os.environ["SELENE_BENCH_MANIFEST"], encoding="utf-8") as stream:
        manifest = json.load(stream)
    clone_root = os.path.join(runtime, "clones")
    os.mkdir(clone_root, 0o700)
    token = os.environ["SELENE_BENCH_TOKEN"]
    run_id = os.environ["SELENE_BENCH_RUN"]
    base = os.environ.get("SELENE_BENCH_URL", "http://127.0.0.1:8080")
    if not base.startswith("http"):
        base = "http://" + base
    for batch in plan["batches"]:
        workers, batch_ns, prep_ns = run_git_batch(plan["remote"], plan["sha"], batch["arm"], batch["concurrency"], manifest, clone_root)
        body = json.dumps({
            "arm": batch["arm"],
            "cache_state": batch["cache_state"],
            "concurrency": batch["concurrency"],
            "repetition": batch["repetition"],
            "batch_duration_ns": batch_ns,
            "batch_prepare_ns": prep_ns,
            "workers": workers,
        }).encode()
        stage_result(runtime, body)
        submit_result(base, run_id, token, body)
        if cleanup_deferred.is_set():
            return  # Hand surviving descendants to the Go supervisor now.


if __name__ == "__main__":
    try:
        main()
    except Exception:
        raise SystemExit("benchmark_harness_failed") from None
