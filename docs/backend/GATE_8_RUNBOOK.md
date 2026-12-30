# Gate 8 runbook

This is the local workflow for a laptop-sized three-arm benchmark. It does not start the 90-batch matrix until the smoke check has passed.

The laptop configuration is `configuration_laptop_react`: demonstration preset, dataset `repo_react`, arms `standard_git`, `optimized_git`, and `selene`, cold and warm, repetitions 5, concurrencies 1, 5, and 10. It is created through the configuration API. It is not inserted at startup. The research configurations are left unchanged. A run whose configuration includes any other concurrency is rejected with `concurrency_not_admitted` and no run row.

## Process

Start PostgreSQL 16 on `127.0.0.1:5433` and export `SELENE_DATABASE_URL` and `SELENE_DATA_DIR`. `SELENE_DATA_DIR` must be on the native Linux filesystem, for example under `/tmp` or `$HOME`, not `/mnt/h`.

```text
export SELENE_HTTP_ADDR=127.0.0.1:8080
go run ./cmd/selene
```

Check `GET /healthz` and `GET /readyz`.

Register the React remote with `POST /api/v1/repositories` if it is not already registered. Synchronize it with `POST /api/v1/repositories/{repositoryID}/sync` and poll `GET /api/v1/operations/{operationID}` until the shared mirror contains a full commit SHA.

Create the dataset `repo_react` with that repository UUID and a null pin, using `POST /api/v1/datasets`, if it does not exist.

Create `configuration_laptop_react` with `POST /api/v1/benchmark-configurations` if it does not exist.

## Smoke before the full matrix

Create a separate demonstration configuration, for example `configuration_laptop_smoke`, with the same arms and cache states, repetition 1, and concurrency 1. Do not edit `configuration_laptop_react` to do this.

`POST /api/v1/benchmarks` with that configuration id, the dataset id, and the verified commit SHA. The response is `202` and includes `operation_id` and `benchmark_run_id`. Poll `GET /api/v1/operations/{operationID}`, then read `GET /api/v1/benchmarks/{runID}` and `GET /api/v1/benchmarks/{runID}/trials`.

The five artifact files are `config.json`, `workers.jsonl`, `metrics.json`, `summary.json`, and `README.md` under `SELENE_DATA_DIR/benchmarks/<run-id>/`.

## Measurement aggregation

Git workers in one batch start together after a barrier. They are not run one after another. Selene checkouts in one batch do the same.

`duration_ns` on each `workers.jsonl` line is a monotonic elapsed time for that worker. `start` and `end` are wall-clock timestamps for audit. `workspace_batch_ns` in `metrics.json` is the authoritative batch interval: from the barrier release until the last worker finishes. `batch_prepare_ns` is directory creation before that release and is not part of the batch interval.

`summary.json` reports the sum, average, and median of worker durations separately from batch throughput. Workspace batch throughput is successful workers divided by `workspace_batch_ns`. Cold end-to-end throughput is successful workers divided by mirror population plus that same batch interval. Dividing successes by the summed worker intervals is not batch throughput. `page_cache_state` stays `unknown`; cold and warm labels are not an OS page-cache measurement.

The earlier pilot's 28.4 ms versus 30 ms, 34.5 ms versus 37 ms, and 39.2 ms versus 46 ms were two different boundaries. The smaller number was the span of worker checkout timestamps. The larger number included goroutine launch, directory creation, and result collection around those checkouts. Current runs keep those boundaries in `duration_ns`, `batch_prepare_ns`, and `workspace_batch_ns` instead of choosing one after the fact.

## Full laptop matrix

Repeat the POST using `configuration_laptop_react`. That run has 90 batches and 480 worker executions. Do not treat it as the full research matrix. Concurrency 25, 50, and 100 stay out of this configuration.

## Opt-in GitHub fetch

`go test -count=1 -tags github ./internal/benchmark/ -run TestGitHubColdFetch` uses the Go Smart HTTP client against GitHub. It is not part of the default suite. If it fails, the error is the transport's error. It is not replaced with `git clone`.
