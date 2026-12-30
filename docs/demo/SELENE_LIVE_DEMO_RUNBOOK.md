# Selene live demonstration runbook

This runbook uses the Go control plane that is already implemented. It does not use frontend sample data. A workspace created here is an independent Git working directory. It is not an operating-system sandbox.

Run the control plane on the loopback interface with PostgreSQL 16 and with `SELENE_DATA_DIR` on the native Linux filesystem, not on a Windows mount. The examples call `http://127.0.0.1:8080`. Replace the repository id, operation id, and workspace ids with the values returned by the API.

The measured five-repetition run used in Part 5 is:

| | |
|---|---|
| Run | `4b23fd55-2d72-4b30-a3a6-57b1062b5547` |
| Configuration | `configuration_laptop_chi_full` |
| Dataset | `repo_chi` |
| Remote | `https://github.com/go-chi/chi.git` |
| Commit | `c64ed7d6635f33a8b2feaff7dcfa55677023ac7d` |

Do not present that run as a new measurement. Read it.

## Routes this process serves

The demonstration uses only routes mounted by the current server:

- `GET /healthz`
- `GET /readyz`
- `GET /api/v1/security`
- `POST /api/v1/repositories`
- `POST /api/v1/repositories/{repositoryID}/sync`
- `POST /api/v1/workspaces`
- `GET /api/v1/workspaces`
- `GET /api/v1/workspaces/{workspaceID}`
- `DELETE /api/v1/workspaces/{workspaceID}`
- `GET /api/v1/operations/{operationID}`
- `GET /api/v1/datasets` and `GET /api/v1/datasets/{datasetID}`
- `GET /api/v1/benchmark-configurations` and `GET /api/v1/benchmark-configurations/{configurationID}`
- `POST /api/v1/benchmarks`
- `GET /api/v1/benchmarks/{runID}`
- `GET /api/v1/benchmarks/{runID}/trials`

`GET /api/v1/repositories`, `GET /api/v1/repositories/{repositoryID}`, its cache, refs, and commits reads, and `GET /api/v1/cache` are mounted. `GET /api/v1/benchmarks` as a collection, events, logs, traces, and node reads are not. Do not call the unmounted routes in the demo.

## Part 1 — Register a repository

Confirm the process is up:

```text
curl -sS http://127.0.0.1:8080/healthz
curl -sS http://127.0.0.1:8080/readyz
```

`/healthz` returns status `up`. `/readyz` returns status `ready` when PostgreSQL 16 accepts the readiness check.

Register the public remote. Omit credentials. The body keys are `name`, `remote_url`, `default_branch`, and optionally `provider`.

```text
curl -sS -H 'Content-Type: application/json' \
  -d '{"name":"chi","remote_url":"https://github.com/go-chi/chi.git","default_branch":"master","provider":"github"}' \
  http://127.0.0.1:8080/api/v1/repositories
```

A new registration returns HTTP 201. Keep `id`. Status is `registered` until a sync succeeds. `cached_commit` is null until then. If this exact URL is already registered, the API returns `409 repository_already_registered`. Use the existing repository id. Do not create a second row.

Resolve the commit independently of Selene before trusting a pin:

```text
git ls-remote https://github.com/go-chi/chi.git HEAD refs/heads/master
```

The five-repetition run pinned `c64ed7d6635f33a8b2feaff7dcfa55677023ac7d`. Use a full commit SHA. A branch name is not accepted for workspace provisioning.

## Part 2 — Synchronize the repository

Start a mirror refresh. The request body is empty.

```text
curl -sS -X POST \
  http://127.0.0.1:8080/api/v1/repositories/REPOSITORY_ID/sync
```

The response is HTTP 202 with `operation_id` and status `running`. Poll until the operation is terminal:

```text
curl -sS http://127.0.0.1:8080/api/v1/operations/OPERATION_ID
```

Success is status `succeeded`. The shared mirror is a bare Git repository under `$SELENE_DATA_DIR/repos/`. It holds the objects and refs fetched for that remote. Later warm workspaces read those objects. They do not each keep a private copy of the pack. The mirror is not a working directory, and workspace processes must not edit it.

Confirm the pinned commit is a commit object in that mirror:

```text
git --git-dir "$SELENE_DATA_DIR/repos/REPOSITORY_ID.git" cat-file -t c64ed7d6635f33a8b2feaff7dcfa55677023ac7d
```

The expected output is `commit`.

## Part 3 — Provision concurrent workspaces

The workspace API creates one workspace per request. To show five independent directories from the same commit, send five creates. Use distinct names.

```text
curl -sS -H 'Content-Type: application/json' \
  -d '{"repository_id":"REPOSITORY_ID","commit_sha":"c64ed7d6635f33a8b2feaff7dcfa55677023ac7d","name":"demo-1"}' \
  http://127.0.0.1:8080/api/v1/workspaces
```

Repeat for `demo-2` through `demo-5`. Each response is HTTP 202 with `operation_id` and `workspace_id`. Poll each operation, then read the workspace:

```text
curl -sS http://127.0.0.1:8080/api/v1/workspaces/WORKSPACE_ID
```

Status `ready` means the workspace was provisioned and its `HEAD` matches the pinned SHA. It does not mean an agent is running.

The directory is `$SELENE_DATA_DIR/workspaces/WORKSPACE_ID`. Its Git metadata points at the shared mirror through:

```text
$SELENE_DATA_DIR/workspaces/WORKSPACE_ID/.git/objects/info/alternates
```

The alternates file should name the objects directory of `$SELENE_DATA_DIR/repos/REPOSITORY_ID.git`, not a temporary benchmark mirror. Show that two workspace ids are different directories and that both alternates files refer to the same mirror objects path.

`HEAD` in each workspace should be detached at the pinned commit:

```text
git -C "$SELENE_DATA_DIR/workspaces/WORKSPACE_ID" rev-parse HEAD
git -C "$SELENE_DATA_DIR/workspaces/WORKSPACE_ID" symbolic-ref -q HEAD
```

The first command prints the pinned SHA. The second exits non-zero because a detached HEAD has no branch.

Concurrency 5 or 10 in the benchmark is a different mechanism: one batch starts that many checkouts together. Part 5 shows those measured batches. Part 3 shows the durable workspace API.

## Part 4 — Demonstrate isolation

After two workspaces are `ready`, add a file only in the first:

```text
echo 'demo only' > "$SELENE_DATA_DIR/workspaces/WORKSPACE_A/demo-isolation.txt"
```

List the same name in the second workspace. It is absent. The first workspace's private file is not written into the shared mirror and is not visible through the other workspace's alternates.

Remove the file, then destroy both workspaces through the API:

```text
rm -f "$SELENE_DATA_DIR/workspaces/WORKSPACE_A/demo-isolation.txt"
curl -sS -X DELETE http://127.0.0.1:8080/api/v1/workspaces/WORKSPACE_A
curl -sS -X DELETE http://127.0.0.1:8080/api/v1/workspaces/WORKSPACE_B
```

Poll the destroy operations until they succeed. `GET /api/v1/workspaces` should no longer show them as ready. Do not delete the shared mirror.

## Part 5 — Demonstrate benchmarking

The three arms are:

| Arm | What a worker does |
|---|---|
| standard Git | Fresh clone, then detached checkout of the pin |
| optimized Git | The same clone with `--filter=blob:none` |
| Selene | Checkout through alternates. Cold fills a temporary mirror first. Warm uses the shared mirror |

Read the completed run. Do not invent a chart from the frontend samples.

```text
curl -sS http://127.0.0.1:8080/api/v1/benchmarks/4b23fd55-2d72-4b30-a3a6-57b1062b5547
curl -sS 'http://127.0.0.1:8080/api/v1/benchmarks/4b23fd55-2d72-4b30-a3a6-57b1062b5547/trials?page=1&page_size=20'
curl -sS http://127.0.0.1:8080/api/v1/benchmark-configurations/configuration_laptop_chi_full
```

The run status is `succeeded`, with 90 trials and a failure count of 0. Trials are paged. Page through until 90 rows have been shown. The five artifact files for this run are `config.json`, `workers.jsonl`, `metrics.json`, `summary.json`, and `README.md` under the run directory inside `$SELENE_DATA_DIR/benchmarks/`.

Explain the two Selene clocks with the medians from `summary.json`:

- Warm concurrency 10: the workspace batch wall is about 40 ms. That is checkout only.
- Cold concurrency 10: mirror population is about 2.9 s and the cold total is about 3.0 s. End-to-end throughput is about 3.4 workspaces/s, not the workspace-only rate of about 236 workspaces/s.

Cold and warm on the standard Git rows are labels. Both are fresh clones, and the page-cache state is unknown. Do not describe the warm standard-Git row as a warmed operating-system cache.

The written report of this run is `docs/research/SELENE_BENCHMARK_REPORT.md`.

## Part 6 — Operational visibility

Use these reads during the demo:

| Question | Call |
|---|---|
| Is the process up? | `GET /healthz` |
| Is PostgreSQL ready? | `GET /readyz` |
| Is access control enforced? | `GET /api/v1/security` |
| Did sync or provision finish? | `GET /api/v1/operations/{operationID}` |
| Which workspaces exist? | `GET /api/v1/workspaces` |
| Is one workspace ready at this commit? | `GET /api/v1/workspaces/{workspaceID}` |
| Which datasets are registered? | `GET /api/v1/datasets` and `GET /api/v1/datasets/repo_chi` |
| Which benchmark configuration was used? | `GET /api/v1/benchmark-configurations/configuration_laptop_chi_full` |
| What did the run conclude? | `GET /api/v1/benchmarks/{runID}` and `GET /api/v1/benchmarks/{runID}/trials` |

`GET /api/v1/security` reports enforcement as not enforced. Do not demonstrate users, roles, or API keys.

Repository list, repository cache, and the node-local cache rollup are mounted. There is still no mounted route for events, logs, or traces. Benchmark detail comes from the run and trial reads above, plus the five artifact files.
