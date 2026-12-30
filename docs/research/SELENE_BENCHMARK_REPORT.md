# Selene benchmark report: concurrent workspace preparation for go-chi/chi

## Abstract

Selene is a self-hosted control plane that keeps one Git bare mirror for a repository and provisions independent writable workspaces from that mirror through Git object alternates. The aim is to avoid repeating a full clone when several coding agents need the same commit at the same time.

This report evaluates that idea on one laptop. The repository is the public project go-chi/chi, pinned at commit `c64ed7d6635f33a8b2feaff7dcfa55677023ac7d`. Three preparation methods are compared: a normal Git clone, a partial clone that omits blobs until they are needed (`--filter=blob:none`), and Selene. Each method is run with the labels cold and warm, at concurrency 1, 5, and 10, for five repetitions. The run contains 90 batch trials and 480 worker executions. All 480 workers finished successfully, and every checked workspace matched an independent manifest of 111 files.

The measurements support a narrow claim. Once the shared mirror contains the commit, Selene workspace checkouts finish in tens of milliseconds and remain correct while workers run at the same time. A cold Selene batch still pays about three seconds to populate a private temporary mirror before those checkouts. At concurrency 1, that population makes the cold end-to-end rate similar to one standard clone. At concurrency 10, one population serves ten checkouts, so the cold end-to-end rate is higher than ten separate clones. These results are for this repository, this host, and this commit. They are not a general performance guarantee.

## Problem statement

A coding agent that starts from a remote Git repository usually clones that repository into its own directory. The clone copies history and file contents even when another agent, on the same machine, just cloned the same commit. Repeating that work adds preparation time before the agent can read or edit the tree. If several agents start together, the repeated clones also compete for network and disk.

The engineering question is whether one shared copy of the Git objects can supply many independent working directories. The working directories still need their own files and their own Git metadata, so a change in one directory must not appear in another. The shared copy should be read, not rewritten, by those directories.

## Research objective and hypothesis

The objective is to measure workspace preparation cost for concurrent workers, and to check that the resulting directories contain the same files as the pinned commit.

The working hypothesis is that a shared bare mirror plus Git alternates can shorten workspace preparation for concurrent workers, relative to giving each worker its own clone, without changing the file paths, contents, or modes of the pinned commit.

The hypothesis is only partly supported. Warm Selene checkouts are much shorter than either Git clone method at every concurrency tested. Cold Selene is not cheaper than a single standard clone when only one worker runs, because the temporary mirror still has to be fetched. The hypothesis holds more clearly when several workers share one population of that temporary mirror, and when the shared mirror is already present.

## Architecture

Selene's control plane is a single Go process. It accepts HTTP requests on the loopback interface, records metadata in PostgreSQL 16, and stores Git objects in ordinary bare repositories on the local disk. PostgreSQL does not store packfiles or file contents. Git remains the store for objects.

A repository sync builds one bare mirror for that remote. Later warm Selene workspaces do not clone the remote again. Each workspace is its own directory with its own index and work tree. Its object database reads the mirror through a Git alternates file. The workspace can write its own files. It is an independent Git working directory. It is not an operating-system sandbox for an agent.

Cold and warm, in this experiment, are labels in the benchmark configuration. They are not a measurement of the operating-system page cache.

- Standard Git, cold and warm, each perform a fresh clone of the remote. The two labels use the same procedure.
- Optimized Git does the same fresh clone and adds `--filter=blob:none`. Blobs that are not needed for the checked-out commit can stay missing.
- Selene cold fetches only the pinned commit into a new temporary bare mirror for that batch, then checks out workspaces from that mirror. The temporary mirror is removed after the batch.
- Selene warm checks out workspaces from the shared mirror that synchronization already filled. It does not fetch during the batch.

```mermaid
flowchart LR
  subgraph clients [Clients]
    User[Operator or demo client]
    Harness[Python Git harness]
  end
  API[Go control plane]
  DB[(PostgreSQL 16 metadata)]
  Mirror[Shared bare mirror]
  Cold[Temporary cold mirror]
  W1[Workspace 1]
  W2[Workspace 2]
  User --> API
  Harness --> API
  API --> DB
  API --> Mirror
  API --> Cold
  W1 -.->|alternates| Mirror
  W2 -.->|alternates| Mirror
  Cold -.->|cold batch only| W1
```

The Python harness runs only the Git arms. It calls the Go HTTP API and does not open PostgreSQL. Selene batches run inside the Go process and call the same checkout routine used for ordinary workspaces.

## Experimental methodology

| Item | Value |
|---|---|
| Remote | `https://github.com/go-chi/chi.git` |
| Dataset | `repo_chi` |
| Configuration | `configuration_laptop_chi_full` |
| Run | `4b23fd55-2d72-4b30-a3a6-57b1062b5547` |
| Commit | `c64ed7d6635f33a8b2feaff7dcfa55677023ac7d` |
| Host | One laptop, Ubuntu on WSL, data directory on the native Linux filesystem |
| CPUs recorded for the run | 16 |
| Memory recorded for the run | 16,294,731,776 bytes |
| Free disk recorded for the run | 1,022,154,321,920 bytes |
| Git | 2.43.0, the toolchain on that host |
| Arms | standard Git, optimized Git, Selene |
| Cache labels | cold, warm |
| Concurrency | 1, 5, 10 |
| Repetitions | 5 |
| Trials | 90 |
| Worker executions | 480 |
| Optimized Git flag | `--filter=blob:none` |
| Manifest | 111 files from the pinned commit |

Workers in a batch start together. A barrier releases them after directory preparation. The batch wall is the time from that release until the last worker finishes. It is not the sum of the worker durations. Directory preparation is stored separately and is not added to the batch wall or to the cold total.

The cold total, for Selene only, is mirror population plus the workspace batch wall. Cold end-to-end throughput is the number of successful workers divided by that total. Workspace-batch throughput is the number of successful workers divided by the batch wall alone. Those two rates are not interchangeable.

The manifest was built from the pinned commit before the measured batches. Each Selene worker was compared with it, including path, content hash, and file mode, before its directory was deleted. Git workers were compared with the same manifest after checkout. A mismatch fails that worker.

`planned_order` changes which arm starts each repetition. The run executed that order. The first three cold concurrency-1 cells are optimized Git, Selene, and standard Git. The rotation is recorded in `config.json` for the run.

Page-cache state is `unknown` on every trial. The configuration note states that standard Git and optimized Git use a fresh clone for both the cold and the warm label.

## Results

All figures below are medians of the five repetitions unless a range is shown. The median of five values is the middle value after sorting. Ranges are the minimum and maximum of those five. Source fields are `workspace_batch_ms`, `median_worker_ms`, `sum_worker_interval_ms`, `mirror_population_ms`, `cold_total_ms`, and the two throughput fields in `summary.json`.

### Standard Git

| Cache label | Conc. | Median worker (ms) | Median batch wall (ms) | Wall range (ms) | Median batch throughput (workspaces/s) | Throughput range |
|---|---:|---:|---:|---:|---:|---:|
| cold | 1 | 2,948 | 2,948 | 2,891–3,025 | 0.339 | 0.331–0.346 |
| cold | 5 | 10,331 | 11,258 | 10,964–11,558 | 0.444 | 0.433–0.456 |
| cold | 10 | 19,041 | 21,136 | 20,877–21,597 | 0.473 | 0.463–0.479 |
| warm | 1 | 2,937 | 2,937 | 2,900–3,475 | 0.340 | 0.288–0.345 |
| warm | 5 | 10,010 | 11,576 | 10,824–12,247 | 0.432 | 0.408–0.462 |
| warm | 10 | 19,329 | 21,051 | 20,952–21,338 | 0.475 | 0.469–0.477 |

At concurrency 1 the batch wall equals the single worker duration. At concurrency 5 and 10 the batch wall is much smaller than the sum of worker intervals, which is the expected pattern when the workers overlap. The warm label does not produce a shorter clone than the cold label.

### Optimized Git

| Cache label | Conc. | Median worker (ms) | Median batch wall (ms) | Wall range (ms) | Median batch throughput (workspaces/s) | Throughput range |
|---|---:|---:|---:|---:|---:|---:|
| cold | 1 | 2,306 | 2,306 | 2,235–2,482 | 0.434 | 0.403–0.447 |
| cold | 5 | 2,816 | 3,024 | 2,917–3,287 | 1.654 | 1.521–1.714 |
| cold | 10 | 3,770 | 5,171 | 4,516–8,010 | 1.934 | 1.248–2.214 |
| warm | 1 | 2,312 | 2,312 | 2,240–3,392 | 0.432 | 0.295–0.446 |
| warm | 5 | 2,776 | 3,234 | 2,910–3,502 | 1.546 | 1.428–1.718 |
| warm | 10 | 3,824 | 4,774 | 4,265–6,050 | 2.095 | 1.653–2.345 |

Partial clone reduces worker time relative to a full clone, especially at concurrency 5 and 10. The batch wall is still seconds, not milliseconds. One cold repetition at concurrency 10 is an outlier: the median worker in that repetition is 7,222 ms and the batch wall is 8,010 ms, which widens the range.

### Selene

| Cache label | Conc. | Median worker (ms) | Median batch wall (ms) | Wall range (ms) | Median workspace throughput (workspaces/s) |
|---|---:|---:|---:|---:|---:|
| cold | 1 | 23.3 | 23.3 | 22.7–23.4 | 42.9 |
| cold | 5 | 27.4 | 28.7 | 26.3–30.9 | 174.0 |
| cold | 10 | 41.6 | 42.4 | 39.5–47.2 | 236.0 |
| warm | 1 | 23.7 | 23.7 | 23.4–24.0 | 42.1 |
| warm | 5 | 29.1 | 30.1 | 27.9–30.7 | 166.0 |
| warm | 10 | 38.9 | 39.8 | 39.2–43.9 | 251.1 |

These rows are checkout time. They do not include fetching a mirror.

### Cold end-to-end, Selene only

| Conc. | Median population (ms) | Median cold total (ms) | Cold-total range (ms) | Median end-to-end throughput (workspaces/s) | Throughput range |
|---:|---:|---:|---:|---:|---:|
| 1 | 2,988 | 3,010 | 2,925–3,276 | 0.332 | 0.305–0.342 |
| 5 | 2,932 | 2,961 | 2,952–3,567 | 1.689 | 1.402–1.694 |
| 10 | 2,937 | 2,976 | 2,940–3,896 | 3.360 | 2.567–3.402 |

Population is about three seconds at every concurrency. The checkout batch adds a few tens of milliseconds. End-to-end throughput therefore rises with concurrency mostly because more workers share one population, not because the fetch itself gets shorter.

At concurrency 1, Selene's median cold end-to-end throughput (0.332 workspaces/s) is close to standard Git's median batch throughput (0.339 workspaces/s). At concurrency 10, Selene's median cold end-to-end throughput is 3.360 workspaces/s and standard Git's median batch throughput is 0.473 workspaces/s. The warm Selene workspace throughput, 251 workspaces/s at concurrency 10, must not be placed next to those cold end-to-end rates as if they measured the same interval.

## Correctness and reliability

Every one of the 480 workers completed with status succeeded. No trial has a non-zero failure count.

The manifest lists 111 files from the pinned commit. Selene compared each workspace with that manifest before deleting the workspace directory. Git workspaces were checked after checkout for path, content, and mode. The optimized clones also had `remote.origin.promisor=true`, `remote.origin.partialclonefilter=blob:none`, and at least one missing object reachable from the commit. The standard clones did not advertise a partial-clone filter.

After the run, the benchmark-owned temporary mirrors and workspace directories for this run were gone. The shared mirror still contained the pinned commit as a commit object. The cache lease count was 0, matching the number of unreleased leases. The run did not leave workspace rows for this repository.

## Interpretation

The clearest benefit is warm concurrent checkout. With the shared mirror already populated, Selene prepares a workspace in about 24 ms at concurrency 1 and about 40 ms of batch wall at concurrency 10. A standard clone still takes about 3 s for one worker and about 21 s of batch wall for ten overlapping workers. Optimized Git sits between them: faster than a full clone, still orders of magnitude slower than an alternates checkout on this host.

Cold behavior is different. Selene must fetch the pinned commit into a temporary mirror before the fast checkouts. That fetch is about 3 s here, similar to one full clone of this small repository. One cold worker therefore does not show a preparation advantage. Ten cold workers do, because they share the fetch and then check out locally. The warm result does not establish the cold result. A demonstration that only shows warm checkout omits the population cost.

Standard Git's cold and warm labels did not change the procedure and did not produce a stable speed difference. The warm median at concurrency 1 is 2,937 ms and the cold median is 2,948 ms. The operating-system page cache was not controlled, so those labels cannot be read as evidence about page-cache effects.

Optimized Git's blob filter is real on this run: the clones were promisor clones and still matched the checked-out manifest. The filter reduces clone time. It does not provide the shared-object behavior Selene uses for later workers.

## Limitations

- The experiment used one laptop and one public repository.
- Upstream network bytes were not measured. No cache hit rate was computed. Per-trial CPU, memory, and disk traffic were not sampled. Those fields are null.
- Page-cache state is unknown. Cold and warm are protocol labels.
- Five repetitions support a median and a range. They do not support a stable p95 or p99.
- go-chi/chi at this commit is a modest tree of 111 files. A larger history or working tree can change both the population time and the checkout time.
- A Selene workspace is an independent Git directory. It is not an operating-system sandbox.

## Conclusion and future work

On this host, for this commit, Selene's shared mirror makes concurrent workspace checkout cheap after the objects are already local, and the resulting trees match the pinned commit. The first population of a cold mirror remains a separate cost and dominates a one-worker cold batch.

Further work should repeat the same protocol on larger repositories, record upstream bytes from a source that can actually count them, and treat page-cache control as its own factor if cold and warm are meant to mean more than labels. Agent integration, stronger isolation than a Git working directory, and more than one machine are outside this run.
