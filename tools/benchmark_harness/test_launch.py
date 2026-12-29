#!/usr/bin/env python3
"""Workers in one batch overlap instead of running one after another."""

import threading
import time
import unittest

from harness import run_barrier


class LaunchOverlapTest(unittest.TestCase):
    def test_concurrency_overlaps(self):
        for concurrency in (5, 10):
            with self.subTest(concurrency=concurrency):
                marks = []
                lock = threading.Lock()

                def work(index, marks=marks, lock=lock):
                    started = time.perf_counter()
                    time.sleep(0.2)
                    ended = time.perf_counter()
                    with lock:
                        marks.append((started, ended))
                    return {"worker_index": index, "status": "succeeded"}

                marks.clear()
                results, batch_ns, _ = run_barrier(concurrency, work)
                self.assertEqual(len(results), concurrency)
                self.assertTrue(all(row["status"] == "succeeded" for row in results))
                starts = [item[0] for item in marks]
                ends = [item[1] for item in marks]
                self.assertLess(max(starts), min(ends))
                summed = sum(end - start for start, end in marks)
                self.assertLess(batch_ns / 1e9, summed * 0.5)


if __name__ == "__main__":
    unittest.main()
