#!/usr/bin/env python3
"""Git benchmark harness. It does not open a database."""

import json
import os
import subprocess
import tempfile
import threading
import time
import urllib.request
from datetime import datetime, timezone


def wall() -> str:
    return datetime.now(timezone.utc).isoformat(timespec="microseconds").replace("+00:00", "Z")


def run(args: list[str]) -> None:
    subprocess.run(args, check=True, env={**os.environ, "GIT_TERMINAL_PROMPT": "0"})


def run_barrier(concurrency: int, work):
    """Run work(i) in concurrency threads released together.

    Returns worker results, batch duration in nanoseconds, and preparation
    nanoseconds. Batch duration starts when the barrier releases and ends at
    the last worker return. It is not the sum of worker durations.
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
                "duration_ns": 0,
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
                "duration_ns": 0,
            }
        ended[index] = time.perf_counter_ns()

    threads = [threading.Thread(target=run_one, args=(i,), name=f"selene-bench-{i}") for i in range(concurrency)]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join()
    if release["ns"] is None:
        return results, 0, 0
    return results, max(ended) - release["ns"], 0


def one_worker(remote: str, sha: str, arm: str, index: int, work: str) -> dict:
    start_wall = wall()
    started = time.perf_counter_ns()
    try:
        cmd = ["git", "clone", "--no-checkout"]
        if arm == "optimized_git":
            cmd.append("--filter=blob:none")
        cmd.extend([remote, work])
        run(cmd)
        if arm == "optimized_git":
            promisor = subprocess.check_output(["git", "-C", work, "config", "--get", "remote.origin.promisor"], text=True).strip()
            filt = subprocess.check_output(["git", "-C", work, "config", "--get", "remote.origin.partialclonefilter"], text=True).strip()
            missing = subprocess.check_output(["git", "-C", work, "rev-list", "--objects", "--missing=print", sha], text=True)
            if promisor != "true" or filt != "blob:none" or "?" not in missing:
                return finish(index, "failed", "filter_ignored", start_wall, started)
        run(["git", "-C", work, "checkout", "--detach", sha])
        return finish(index, "succeeded", "", start_wall, started)
    except subprocess.CalledProcessError:
        return finish(index, "failed", "git_failed", start_wall, started)


def finish(index: int, status: str, error: str, start_wall: str, started: int) -> dict:
    row = {
        "worker_index": index,
        "status": status,
        "start": start_wall,
        "end": wall(),
        "duration_ns": time.perf_counter_ns() - started,
    }
    if error:
        row["error_code"] = error
    return row


def run_git_batch(remote: str, sha: str, arm: str, concurrency: int) -> tuple[list[dict], int, int]:
    prep_started = time.perf_counter_ns()
    dirs = [tempfile.mkdtemp(prefix="selene-bench-") for _ in range(concurrency)]
    prep_ns = time.perf_counter_ns() - prep_started
    results, batch_ns, _ = run_barrier(
        concurrency,
        lambda index: one_worker(remote, sha, arm, index, dirs[index]),
    )
    return results, batch_ns, prep_ns


def main() -> None:
    fd = os.environ.get("SELENE_BENCH_FD")
    if fd:
        os.read(int(fd), 1)
    plan = json.load(open(os.environ["SELENE_BENCH_PLAN"], encoding="utf-8"))
    token = os.environ["SELENE_BENCH_TOKEN"]
    run_id = os.environ["SELENE_BENCH_RUN"]
    base = os.environ.get("SELENE_BENCH_URL", "http://127.0.0.1:8080")
    if not base.startswith("http"):
        base = "http://" + base
    for batch in plan["batches"]:
        workers, batch_ns, prep_ns = run_git_batch(plan["remote"], plan["sha"], batch["arm"], batch["concurrency"])
        body = json.dumps({
            "arm": batch["arm"],
            "cache_state": batch["cache_state"],
            "concurrency": batch["concurrency"],
            "repetition": batch["repetition"],
            "batch_duration_ns": batch_ns,
            "batch_prepare_ns": prep_ns,
            "workers": workers,
        }).encode()
        req = urllib.request.Request(
            base.rstrip("/") + "/api/v1/benchmarks/" + run_id + "/trials",
            data=body,
            method="POST",
            headers={"X-Selene-Bench-Token": token, "Content-Type": "application/json"},
        )
        urllib.request.urlopen(req)


if __name__ == "__main__":
    main()
