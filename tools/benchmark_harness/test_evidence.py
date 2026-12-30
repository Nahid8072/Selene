import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time
import unittest
from unittest.mock import patch

import harness
from manifest import verify_workspace


def entry(path, mode, data):
    return {"path": path, "mode": mode, "sha256": hashlib.sha256(data).hexdigest()}


class ManifestTest(unittest.TestCase):
    def test_exact_tree_modes_content_and_links(self):
        for mutation in ("valid", "missing", "extra", "extra_dir", "content", "exec",
                         "nonexec", "target", "link_as_file", "file_as_link",
                         "traversal", "escape", "unsupported", "duplicate", "root_link"):
            with self.subTest(mutation=mutation), tempfile.TemporaryDirectory() as root, tempfile.TemporaryDirectory() as outside:
                p = Path(root)
                (p / "dir").mkdir()
                (p / "dir/a").write_bytes(b"a")
                (p / "exe").write_bytes(b"e")
                (p / "exe").chmod(0o755)
                (p / "link").symlink_to("dir/a")
                man = {"files": [entry("dir/a", "100644", b"a"), entry("exe", "100755", b"e"), entry("link", "120000", b"dir/a")]}
                if mutation == "missing": (p / "exe").unlink()
                if mutation == "extra": (p / "extra").touch()
                if mutation == "extra_dir": (p / "extra").mkdir()
                if mutation == "content": (p / "exe").write_bytes(b"bad")
                if mutation == "exec": (p / "exe").chmod(0o644)
                if mutation == "nonexec": (p / "dir/a").chmod(0o755)
                if mutation == "target":
                    (p / "link").unlink()
                    (p / "link").symlink_to("exe")
                if mutation == "link_as_file": man["files"][2]["mode"] = "100644"
                if mutation == "file_as_link": man["files"][0]["mode"] = "120000"
                if mutation == "traversal":
                    (p / "dir/a").unlink()
                    (p / "dir").rmdir()
                    (Path(outside) / "a").write_bytes(b"a")
                    (p / "dir").symlink_to(outside)
                if mutation == "escape": man["files"][0]["path"] = "../a"
                if mutation == "unsupported": man["files"][0]["mode"] = "160000"
                if mutation == "duplicate": man["files"].append(man["files"][0])
                if mutation == "root_link":
                    link = Path(outside) / "root"
                    link.symlink_to(p)
                    root = str(link)
                if mutation == "valid":
                    verify_workspace(root, man)
                else:
                    with self.assertRaises((ValueError, OSError)):
                        verify_workspace(root, man)


class HarnessEvidenceTest(unittest.TestCase):
    def setUp(self):
        harness.cleanup_deferred.clear()

    def tearDown(self):
        harness.cleanup_deferred.clear()

    def test_real_local_clone_is_verified_and_removed(self):
        with tempfile.TemporaryDirectory() as source, tempfile.TemporaryDirectory() as clones:
            def git(*args):
                return subprocess.check_output(["git", "-C", source, *args], timeout=30, stderr=subprocess.DEVNULL).decode().strip()
            git("init", "-q")
            (Path(source) / "a").write_bytes(b"pinned")
            git("add", ".")
            git("-c", "user.name=test", "-c", "user.email=test@localhost", "commit", "-qm", "pin")
            sha = git("rev-parse", "HEAD")
            rows, _, _ = harness.run_git_batch(source, sha, "standard_git", 1,
                                              {"files": [entry("a", "100644", b"pinned")]}, clones)
            self.assertEqual(rows[0]["status"], "succeeded")
            self.assertEqual(list(Path(clones).iterdir()), [])

    def test_clone_checkout_verification_failures_and_cleanup(self):
        for failure in ("clone", "checkout", "manifest", "none"):
            with self.subTest(failure=failure), tempfile.TemporaryDirectory() as root:
                def command(args, capture=False):
                    if args[1] == "clone":
                        Path(args[-1]).mkdir(exist_ok=True)
                        (Path(args[-1]) / "a").write_bytes(b"a")
                    if (failure == "clone" and args[1] == "clone"
                            or failure == "checkout" and "checkout" in args):
                        raise subprocess.CalledProcessError(1, args)
                    return ""
                man = {"files": [entry("a", "100644", b"wrong" if failure == "manifest" else b"a")]}
                with patch.object(harness, "run", side_effect=command):
                    rows, _, _ = harness.run_git_batch("fixture", "a"*40, "standard_git", 2, man, root)
                self.assertEqual(list(Path(root).iterdir()), [])
                self.assertTrue(all(r["status"] == ("succeeded" if failure == "none" else "failed") for r in rows))
                if failure == "manifest":
                    self.assertTrue(all(r["error_code"] == "content_mismatch" for r in rows))

    def test_verification_excluded_from_worker_and_batch_duration(self):
        with tempfile.TemporaryDirectory() as root:
            def slow_verify(*args):
                time.sleep(0.15)
            with patch.object(harness, "run", return_value=""), patch.object(harness, "verify_workspace", side_effect=slow_verify):
                started = time.perf_counter_ns()
                rows, duration, _ = harness.run_git_batch("fixture", "a"*40, "standard_git", 1, {"files": []}, root)
                elapsed = time.perf_counter_ns() - started
            self.assertGreater(elapsed - duration, 100_000_000)
            self.assertGreater(elapsed - rows[0]["duration_ns"], 100_000_000)

    def test_subprocess_timeout_defers_cleanup_to_supervisor(self):
        with tempfile.TemporaryDirectory() as root:
            with patch.object(harness, "GIT_TIMEOUT", 0.05):
                with self.assertRaises(subprocess.TimeoutExpired):
                    harness.run([sys.executable, "-c", "import time; time.sleep(10)"])
            self.assertTrue(harness.cleanup_deferred.is_set())
            with patch.object(harness, "run", side_effect=subprocess.TimeoutExpired("git", 0.05)):
                rows, _, _ = harness.run_git_batch("fixture", "a"*40, "standard_git", 1, {"files": []}, root)
            self.assertEqual(rows[0]["error_code"], "git_timeout")
            self.assertEqual(len(list(Path(root).iterdir())), 1)

    def test_failed_submission_preserves_durable_result_and_cleans_clones(self):
        with tempfile.TemporaryDirectory() as root:
            plan = Path(root) / "plan.json"
            plan.write_text(json.dumps({"remote": "fixture", "sha": "a"*40, "batches": [{"arm": "standard_git", "cache_state": "cold", "concurrency": 1, "repetition": 1}]}))
            manifest = Path(root) / "manifest.json"
            manifest.write_text('{"files": []}')
            env = {"SELENE_BENCH_PLAN": str(plan), "SELENE_BENCH_MANIFEST": str(manifest), "SELENE_BENCH_TOKEN": "test", "SELENE_BENCH_RUN": "test"}
            with patch.dict(os.environ, env, clear=True), patch.object(harness, "run", return_value=""), patch.object(harness.urllib.request, "urlopen", side_effect=TimeoutError) as submit:
                with self.assertRaises(TimeoutError):
                    harness.main()
            self.assertEqual(submit.call_args.kwargs["timeout"], harness.HTTP_TIMEOUT)
            self.assertTrue((Path(root) / "pending-result.json").is_file())
            row = json.loads((Path(root) / "pending-result.json").read_text())["workers"][0]
            self.assertEqual(row["status"], "succeeded")  # Empty fixture matches the empty manifest.
            self.assertEqual(list((Path(root) / "clones").iterdir()), [])

    def test_cleanup_does_not_follow_symlink(self):
        with tempfile.TemporaryDirectory() as root, tempfile.TemporaryDirectory() as outside:
            keep = Path(outside) / "keep"
            keep.write_text("preserve")
            def command(args, capture=False):
                if args[1] == "clone":
                    Path(args[-1]).mkdir(exist_ok=True)
                    (Path(args[-1]) / "link").symlink_to(outside)
                return ""
            with patch.object(harness, "run", side_effect=command):
                rows, _, _ = harness.run_git_batch("fixture", "a"*40, "standard_git", 1, {"files": []}, root)
            self.assertEqual(rows[0]["status"], "failed")
            self.assertEqual(keep.read_text(), "preserve")
            self.assertEqual(list(Path(root).iterdir()), [])

    def test_http_total_deadline(self):
        def blocked(*args, **kwargs):
            time.sleep(5)
        with patch.object(harness, "HTTP_TIMEOUT", 0.05), patch.object(harness.urllib.request, "urlopen", side_effect=blocked):
            started = time.monotonic()
            with self.assertRaises(TimeoutError):
                harness.submit_result("http://127.0.0.1", "test", "test", b"{}")
            self.assertLess(time.monotonic() - started, 1)

    def test_unrecorded_worker_duration_is_null(self):
        def fails(_index):
            raise RuntimeError("interrupted")
        rows, _, _ = harness.run_barrier(1, fails)
        self.assertIsNone(rows[0]["duration_ns"])
        self.assertEqual(rows[0]["status"], "failed")


if __name__ == "__main__":
    unittest.main()
