# Selene laptop benchmark: go-chi/chi, five repetitions

The five-repetition benchmark finished successfully. All 90 trials and all 480 workers succeeded. The earlier smoke run and both one-repetition pilots were left unchanged.

## Configuration and run

| | |
|---|---|
| Configuration | `configuration_laptop_chi_full` |
| Run | `4b23fd55-2d72-4b30-a3a6-57b1062b5547` |
| Operation | `9ba1ace3-54c5-47fe-b79e-788afb525862` |
| Repository | go-chi/chi (`repo_chi`) |
| Commit | `c64ed7d6635f33a8b2feaff7dcfa55677023ac7d` |
| Wall time | 491.34 s |
| Final status | succeeded |
| Run failure count | 0 |

`planned_order` rotates the starting arm on each repetition, and this run followed that order instead of running every Selene batch first. The first cells were optimized Git, Selene, then standard Git, each at cold concurrency 1. That order is stored in `config.json`. Within each batch, workers start together after the launch barrier.

## Trial statuses

All 90 trials succeeded: 6 arm and cache combinations, 3 concurrency levels, and 5 repetitions.

## Workers

480 executions, 480 succeeded, 0 failed. Every batch has worker indices `0` through `concurrency - 1` once. For every Git batch at concurrency 5 and 10, the latest worker start is still before the earliest worker finish, so those workers overlapped.

## Latency and throughput

Times below are milliseconds. Batch throughput is successful workers divided by the batch wall. Cold end-to-end throughput uses mirror population plus that same wall. Summed worker time is shown separately and is not the throughput denominator. With five repetitions, the across-repetition summary is the median and the minimum–maximum range. p95 and p99 are not reported.

### Standard Git, cold

| Conc. | Rep | Median worker | Sum | Batch wall | Batch throughput |
|---:|---:|---:|---:|---:|---:|
| 1 | 1–5 | 2,891–3,025 | same as median | 2,891–3,025 | 0.331–0.346 /s |
| 5 | 1 | 10,261 | 51,039 | 11,558 | 0.433 /s |
| 5 | 2 | 10,435 | 49,880 | 10,970 | 0.456 /s |
| 5 | 3 | 10,209 | 50,173 | 11,445 | 0.437 /s |
| 5 | 4 | 10,416 | 49,516 | 11,258 | 0.444 /s |
| 5 | 5 | 10,331 | 49,860 | 10,964 | 0.456 /s |
| 10 | 1 | 17,399 | 179,591 | 20,877 | 0.479 /s |
| 10 | 2 | 19,041 | 186,608 | 21,133 | 0.473 /s |
| 10 | 3 | 18,820 | 187,171 | 21,547 | 0.464 /s |
| 10 | 4 | 19,517 | 192,140 | 21,597 | 0.463 /s |
| 10 | 5 | 19,510 | 190,569 | 21,136 | 0.473 /s |

Across repetitions, median batch wall is 2.95 s, 11.26 s, and 21.14 s at concurrency 1, 5, and 10. Median batch throughput is 0.339, 0.444, and 0.473 workspaces/s.

### Standard Git, warm

| Conc. | Rep | Median worker | Sum | Batch wall | Batch throughput |
|---:|---:|---:|---:|---:|---:|
| 1 | 1 | 2,981 | 2,981 | 2,981 | 0.335 /s |
| 1 | 2 | 3,475 | 3,475 | 3,475 | 0.288 /s |
| 1 | 3 | 2,916 | 2,916 | 2,917 | 0.343 /s |
| 1 | 4 | 2,937 | 2,937 | 2,937 | 0.340 /s |
| 1 | 5 | 2,900 | 2,900 | 2,900 | 0.345 /s |
| 5 | 1 | 10,596 | 48,937 | 10,824 | 0.462 /s |
| 5 | 2 | 10,010 | 47,054 | 11,012 | 0.454 /s |
| 5 | 3 | 10,379 | 51,635 | 11,576 | 0.432 /s |
| 5 | 4 | 9,644 | 50,156 | 12,247 | 0.408 /s |
| 5 | 5 | 9,758 | 48,685 | 11,715 | 0.427 /s |
| 10 | 1 | 19,903 | 192,622 | 21,338 | 0.469 /s |
| 10 | 2 | 18,446 | 184,158 | 21,051 | 0.475 /s |
| 10 | 3 | 17,312 | 179,806 | 21,023 | 0.476 /s |
| 10 | 4 | 19,422 | 189,919 | 21,271 | 0.470 /s |
| 10 | 5 | 19,329 | 189,494 | 20,952 | 0.477 /s |

Across repetitions, median batch wall is 2.94 s, 11.58 s, and 21.05 s. Median batch throughput is 0.340, 0.432, and 0.475 workspaces/s. Warm is not faster than cold. Page-cache state is unknown for both.

### Optimized Git, cold

| Conc. | Rep | Median worker | Sum | Batch wall | Batch throughput |
|---:|---:|---:|---:|---:|---:|
| 1 | 1–5 | 2,235–2,482 | same as median | 2,235–2,482 | 0.403–0.447 /s |
| 5 | 1 | 2,816 | 14,280 | 3,000 | 1.667 /s |
| 5 | 2 | 2,704 | 13,929 | 3,152 | 1.586 /s |
| 5 | 3 | 2,740 | 14,247 | 3,287 | 1.521 /s |
| 5 | 4 | 2,816 | 13,929 | 2,917 | 1.714 /s |
| 5 | 5 | 2,840 | 14,293 | 3,024 | 1.654 /s |
| 10 | 1 | 4,124 | 40,603 | 4,516 | 2.214 /s |
| 10 | 2 | 3,770 | 41,094 | 5,518 | 1.812 /s |
| 10 | 3 | 7,222 | 70,171 | 8,010 | 1.248 /s |
| 10 | 4 | 3,760 | 38,145 | 5,171 | 1.934 /s |
| 10 | 5 | 3,665 | 37,437 | 5,093 | 1.963 /s |

Across repetitions, median batch wall is 2.31 s, 3.02 s, and 5.17 s. Median batch throughput is 0.434, 1.654, and 1.934 workspaces/s. Repetition 3 at concurrency 10 is the slow outlier.

### Optimized Git, warm

| Conc. | Rep | Median worker | Sum | Batch wall | Batch throughput |
|---:|---:|---:|---:|---:|---:|
| 1 | 1 | 2,312 | 2,312 | 2,312 | 0.432 /s |
| 1 | 2 | 3,392 | 3,392 | 3,392 | 0.295 /s |
| 1 | 3 | 2,356 | 2,356 | 2,356 | 0.424 /s |
| 1 | 4 | 2,312 | 2,312 | 2,312 | 0.433 /s |
| 1 | 5 | 2,240 | 2,240 | 2,240 | 0.446 /s |
| 5 | 1 | 2,610 | 13,694 | 3,041 | 1.644 /s |
| 5 | 2 | 2,638 | 13,634 | 3,234 | 1.546 /s |
| 5 | 3 | 2,776 | 14,173 | 3,502 | 1.428 /s |
| 5 | 4 | 2,824 | 14,083 | 2,910 | 1.718 /s |
| 5 | 5 | 2,897 | 14,934 | 3,408 | 1.467 /s |
| 10 | 1 | 3,770 | 38,784 | 5,192 | 1.926 /s |
| 10 | 2 | 3,638 | 37,667 | 4,774 | 2.095 /s |
| 10 | 3 | 3,915 | 38,636 | 4,265 | 2.345 /s |
| 10 | 4 | 3,990 | 39,295 | 4,734 | 2.112 /s |
| 10 | 5 | 3,824 | 39,656 | 6,050 | 1.653 /s |

Across repetitions, median batch wall is 2.31 s, 3.23 s, and 4.77 s. Median batch throughput is 0.432, 1.546, and 2.095 workspaces/s.

### Selene, cold

Workspace batch throughput and cold end-to-end throughput are separate. Population is in milliseconds and is almost the entire cold total.

| Conc. | Rep | Median checkout | Batch wall | Workspace throughput | Population | Cold total | Cold end-to-end |
|---:|---:|---:|---:|---:|---:|---:|---:|
| 1 | 1 | 22.8 | 22.8 | 44.0 /s | 2,988 | 3,010 | 0.332 /s |
| 1 | 2 | 23.3 | 23.3 | 42.9 /s | 2,906 | 2,929 | 0.341 /s |
| 1 | 3 | 23.3 | 23.3 | 43.0 /s | 3,010 | 3,033 | 0.330 /s |
| 1 | 4 | 23.4 | 23.4 | 42.7 /s | 2,901 | 2,925 | 0.342 /s |
| 1 | 5 | 23.4 | 23.4 | 42.8 /s | 3,252 | 3,276 | 0.305 /s |
| 5 | 1 | 26.0 | 26.3 | 189.8 /s | 2,925 | 2,952 | 1.694 /s |
| 5 | 2 | 27.4 | 28.9 | 172.8 /s | 3,538 | 3,567 | 1.402 /s |
| 5 | 3 | 30.5 | 30.9 | 161.9 /s | 2,923 | 2,954 | 1.693 /s |
| 5 | 4 | 25.8 | 26.9 | 186.2 /s | 2,951 | 2,978 | 1.679 /s |
| 5 | 5 | 27.9 | 28.7 | 174.0 /s | 2,932 | 2,961 | 1.689 /s |
| 10 | 1 | 41.6 | 42.4 | 236.0 /s | 2,983 | 3,026 | 3.305 /s |
| 10 | 2 | 37.1 | 39.5 | 253.3 /s | 2,900 | 2,940 | 3.402 /s |
| 10 | 3 | 45.9 | 47.2 | 212.1 /s | 2,896 | 2,943 | 3.398 /s |
| 10 | 4 | 44.9 | 46.3 | 216.0 /s | 3,850 | 3,896 | 2.567 /s |
| 10 | 5 | 38.1 | 39.7 | 251.6 /s | 2,937 | 2,976 | 3.360 /s |

Across repetitions, median cold total is 3.010 s, 2.961 s, and 2.976 s. Median cold end-to-end throughput is 0.332, 1.689, and 3.360 workspaces/s. Median workspace batch throughput is 42.9, 174.0, and 236.0 workspaces/s.

### Selene, warm

There is no mirror population and no cold end-to-end figure.

| Conc. | Rep | Median checkout | Batch wall | Workspace throughput |
|---:|---:|---:|---:|---:|
| 1 | 1–5 | 23.4–24.0 | 23.4–24.0 | 41.7–42.8 /s |
| 5 | 1 | 29.1 | 29.7 | 168.1 /s |
| 5 | 2 | 30.5 | 30.7 | 162.8 /s |
| 5 | 3 | 30.1 | 30.6 | 163.4 /s |
| 5 | 4 | 27.2 | 27.9 | 179.1 /s |
| 5 | 5 | 29.1 | 30.1 | 166.0 /s |
| 10 | 1 | 42.5 | 43.9 | 228.0 /s |
| 10 | 2 | 38.2 | 39.2 | 254.8 /s |
| 10 | 3 | 38.7 | 39.8 | 251.1 /s |
| 10 | 4 | 39.0 | 39.9 | 250.8 /s |
| 10 | 5 | 38.9 | 39.8 | 251.3 /s |

Across repetitions, median batch wall is 23.7 ms, 30.1 ms, and 39.8 ms. Median workspace throughput is 42.1, 166.0, and 251.1 workspaces/s.

## Manifest verification

The pinned commit’s manifest has 111 files. Every Selene worker was compared with that manifest, including paths, contents, and modes, before its temporary directory was removed. A mismatch would have failed that worker. All 160 Selene workers succeeded.

All 15 cold Selene trials have `mirror_state=cold`. All 15 warm Selene trials have `mirror_state=warm`. Git trials are `not_applicable`. Page-cache state is `unknown` on all 90 trials.

Every Git workspace from this run matched the same manifest and was detached at the pinned commit. The 160 optimized clones had `promisor=true`, `partialclonefilter=blob:none`, and missing objects. The 160 standard clones had neither a promisor filter nor missing objects.

## Cleanup and leases

No benchmark workspace or temporary mirror remains for this run. The shared mirror still contains the pinned commit. `lease_count` is 0 and equals the unreleased-lease count. This repository has no workspace rows.

## Artifacts

`config.json`, `workers.jsonl`, `metrics.json`, `summary.json`, and `README.md` are present for this run. The plan has 90 cells, `workers.jsonl` has 480 lines, and `summary.json` and `metrics.json` each have 90 trial records. The smoke run and both pilot runs still have their previous file sizes.

## Unavailable measurements

Cache hit rate, upstream bytes, and per-trial CPU, memory, and disk are null on all 90 trials. Host readings taken when the run was created are 16 CPUs, 16,294,731,776 bytes of memory, and 1,022,154,321,920 bytes free.
