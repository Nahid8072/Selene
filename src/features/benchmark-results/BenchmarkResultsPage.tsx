import { useEffect, useMemo, useState } from "react";
import { Alert, Badge, Button, Input, Table } from "@sakaniui/react";
import type { TableColumn } from "@sakaniui/react";
import { useNavigate, useParams } from "react-router";
import { SeleneApiError } from "../../api/client.ts";
import { armLabel, formatDuration, formatMillis, formatRate, formatWhen, numberOrNull, unavailable } from "../../api/format.ts";
import { completedBenchmarkRunId, getAllTrials, getBenchmark, type BenchmarkRun, type BenchmarkTrial } from "../../api/selene.ts";
import { PreviewLineChart } from "./PreviewLineChart.tsx";

type Row = {
  id: string;
  arm: string;
  cache: string;
  concurrency: string;
  repetition: string;
  status: string;
  workers: string;
  summed: string;
  individual: string;
  batch: string;
  throughput: string;
  population: string;
  coldTotal: string;
  coldRate: string;
};

function batchMs(trial: BenchmarkTrial): number | null {
  const ns = numberOrNull(trial.workspace_batch_ns);
  return ns == null ? null : ns / 1e6;
}

function populationMs(trial: BenchmarkTrial): number | null {
  const ns = numberOrNull(trial.mirror_population_ns);
  return ns == null ? null : ns / 1e6;
}

function coldMs(trial: BenchmarkTrial): number | null {
  const ns = numberOrNull(trial.cold_total_ns);
  return ns == null ? null : ns / 1e6;
}

function batchThroughput(trial: BenchmarkTrial): number | null {
  const ns = numberOrNull(trial.workspace_batch_ns);
  if (ns == null || ns <= 0 || trial.success_count == null) return null;
  return trial.success_count / (ns / 1e9);
}

function coldThroughput(trial: BenchmarkTrial): number | null {
  const ns = numberOrNull(trial.cold_total_ns);
  if (ns == null || ns <= 0 || trial.success_count == null) return null;
  return trial.success_count / (ns / 1e9);
}

function median(values: number[]): number | null {
  if (values.length === 0) return null;
  const sorted = [...values].sort((a, b) => a - b);
  return sorted[Math.floor(sorted.length / 2)] ?? null;
}

export default function BenchmarkResultsPage() {
  const params = useParams();
  const navigate = useNavigate();
  const routeId = params.runId ?? completedBenchmarkRunId;
  const [draft, setDraft] = useState(routeId);
  const [run, setRun] = useState<BenchmarkRun | null>(null);
  const [trials, setTrials] = useState<BenchmarkTrial[]>([]);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    setDraft(routeId);
    let cancelled = false;
    setLoading(true);
    setError(null);
    Promise.all([getBenchmark(routeId), getAllTrials(routeId)])
      .then(([nextRun, page]) => {
        if (cancelled) return;
        setRun(nextRun);
        setTrials(page.trials);
      })
      .catch((cause: unknown) => {
        if (cancelled) return;
        setRun(null);
        setTrials([]);
        setError(cause instanceof SeleneApiError ? cause.code : "request_failed");
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [routeId]);

  const rows = useMemo<Row[]>(
    () =>
      trials.map((trial) => ({
        id: trial.id,
        arm: armLabel(trial.arm),
        cache: trial.cache_state,
        concurrency: String(trial.concurrency),
        repetition: String(trial.repetition),
        status: trial.status,
        workers: trial.success_count == null ? unavailable() : `${trial.success_count} succeeded, ${trial.failure_count ?? 0} failed`,
        summed: formatMillis(trial.provisioning_latency_ms),
        individual: unavailable(),
        batch: formatMillis(batchMs(trial)),
        throughput: formatRate(batchThroughput(trial)),
        population: formatMillis(populationMs(trial)),
        coldTotal: formatMillis(coldMs(trial)),
        coldRate: formatRate(coldThroughput(trial)),
      })),
    [trials],
  );

  const workerTotals = trials.reduce(
    (sum, trial) => ({
      success: sum.success + (trial.success_count ?? 0),
      failed: sum.failed + (trial.failure_count ?? 0),
    }),
    { success: 0, failed: 0 },
  );

  const chart = chartRows(trials, "warm");
  const coldChart = chartRows(trials, "cold", true);

  const columns: TableColumn<Row>[] = [
    { key: "arm", header: "Arm" },
    { key: "cache", header: "Cache label" },
    { key: "concurrency", header: "Concurrency", align: "right" },
    { key: "repetition", header: "Repetition", align: "right" },
    { key: "workers", header: "Workers" },
    { key: "summed", header: "Aggregate worker time", align: "right" },
    { key: "individual", header: "Individual worker latency", align: "right" },
    { key: "batch", header: "Workspace batch wall", align: "right" },
    { key: "throughput", header: "Workspace batch throughput", align: "right" },
    { key: "population", header: "Cold mirror population", align: "right" },
    { key: "coldTotal", header: "Cold end-to-end duration", align: "right" },
    { key: "coldRate", header: "Cold end-to-end throughput", align: "right" },
    {
      key: "status",
      header: "Status",
      render: (row) => <Badge variant={row.status === "succeeded" ? "success" : "danger"}>{row.status}</Badge>,
    },
  ];

  return (
    <div className="page-stack page-stack--tight">
      <header className="page-header">
        <div>
          <h1>Benchmark Results</h1>
          <p>Live trial rows for one run. Benchmark-owned checkouts are not workspace records.</p>
        </div>
      </header>
      <form
        className="repo-toolbar"
        onSubmit={(event) => {
          event.preventDefault();
          const next = draft.trim();
          if (next) navigate(`/benchmarks/results/${next}`);
        }}
      >
        <div className="repo-toolbar__search">
          <Input label="Run ID" value={draft} onChange={(event) => setDraft(event.target.value)} />
        </div>
        <Button type="submit" variant="secondary" size="sm">
          Open run
        </Button>
        <Button type="button" variant="ghost" size="sm" onClick={() => navigate(`/benchmarks/results/${completedBenchmarkRunId}`)}>
          Completed chi run
        </Button>
      </form>
      {loading ? <p className="section-note">Loading the run from the control plane.</p> : null}
      {error ? (
        <>
          <Alert color="danger" title="The run could not be loaded" description={error} />
          <Button type="button" size="sm" variant="outline" onClick={() => navigate(`/benchmarks/results/${routeId}`)}>
            Retry
          </Button>
        </>
      ) : null}
      {run ? (
        <section className="panel" aria-labelledby="live-benchmark-summary">
          <h2 id="live-benchmark-summary">{run.name}</h2>
          <dl className="detail-meta">
            <div>
              <dt>Status</dt>
              <dd>{run.status}</dd>
            </div>
            <div>
              <dt>Dataset</dt>
              <dd>{run.dataset_id}</dd>
            </div>
            <div>
              <dt>Pinned commit</dt>
              <dd className="commit-sha">{run.commit_sha}</dd>
            </div>
            <div>
              <dt>Configuration</dt>
              <dd>{run.configuration_id}</dd>
            </div>
            <div>
              <dt>Preset</dt>
              <dd>{run.preset}</dd>
            </div>
            <div>
              <dt>Trials</dt>
              <dd>{run.summary?.trial_count ?? trials.length}</dd>
            </div>
            <div>
              <dt>Workers</dt>
              <dd>
                {workerTotals.success} succeeded, {workerTotals.failed} failed
              </dd>
            </div>
            <div>
              <dt>Run failure count</dt>
              <dd>{run.failure_count == null ? unavailable() : String(run.failure_count)}</dd>
            </div>
            <div>
              <dt>Started</dt>
              <dd>{formatWhen(run.started_at)}</dd>
            </div>
            <div>
              <dt>Completed</dt>
              <dd>{formatWhen(run.completed_at)}</dd>
            </div>
            <div>
              <dt>Run duration</dt>
              <dd>{formatDuration(run.started_at, run.completed_at)}</dd>
            </div>
          </dl>
          <p className="section-note">
            Aggregate worker time is provisioning_latency_ms, the sum of worker intervals. It is not individual worker latency and it is not workspace batch wall time. Individual worker latency is unavailable on this trial payload. Workspace batch wall and throughput use workspace_batch_ns. Cold mirror population uses mirror_population_ns. Cold end-to-end duration and throughput use cold_total_ns. Missing fields stay unavailable.
          </p>
        </section>
      ) : null}
      {chart.length > 0 ? (
        <section className="panel">
          <h2>Warm workspace-batch throughput</h2>
          <p className="section-note">Median across repetitions. This chart is checkout or clone wall time, not cold end-to-end time.</p>
          <PreviewLineChart
            data={chart}
            unit="workspaces/s"
            domain={[0, chartMax(chart)]}
            ticks={[]}
            lines={[
              { key: "standard_git", name: "Standard Git", stroke: "var(--selene-chart-2)" },
              { key: "optimized_git", name: "Optimized Git", stroke: "var(--selene-chart-3)" },
              { key: "selene", name: "Selene", stroke: "var(--selene-chart-1)" },
            ]}
            note="Measured from this run's trial rows."
          />
        </section>
      ) : null}
      {coldChart.length > 0 ? (
        <section className="panel">
          <h2>Cold end-to-end throughput</h2>
          <p className="section-note">Successful workers divided by mirror population plus the workspace batch. Shown only where the trial includes cold_total_ns.</p>
          <PreviewLineChart
            data={coldChart}
            unit="workspaces/s"
            domain={[0, chartMax(coldChart)]}
            ticks={[]}
            lines={[{ key: "selene", name: "Selene cold end-to-end", stroke: "var(--selene-chart-1)" }]}
            note="Measured from this run's trial rows."
          />
        </section>
      ) : null}
      {rows.length === 0 && !loading && !error ? (
        <p className="section-note">This run has no trial rows.</p>
      ) : (
        <div className="workspace-table">
          <Table columns={columns} rows={rows} rowKey={(row) => row.id} bordered={false} responsive="default" />
        </div>
      )}
    </div>
  );
}

function chartRows(trials: BenchmarkTrial[], cache: string, cold = false): Record<string, string | number>[] {
  const concs = [...new Set(trials.filter((trial) => trial.cache_state === cache).map((trial) => trial.concurrency))].sort((a, b) => a - b);
  return concs.map((concurrency) => {
    const point: Record<string, string | number> = { label: String(concurrency) };
    for (const arm of ["standard_git", "optimized_git", "selene"]) {
      const values = trials
        .filter((trial) => trial.cache_state === cache && trial.concurrency === concurrency && trial.arm === arm)
        .map((trial) => (cold ? coldThroughput(trial) : batchThroughput(trial)))
        .filter((value): value is number => value != null);
      const mid = median(values);
      if (mid != null) point[arm] = Number(mid.toFixed(3));
    }
    return point;
  }).filter((point) => Object.keys(point).length > 1);
}

function chartMax(rows: Record<string, string | number>[]): number {
  const values = rows.flatMap((row) => Object.entries(row).filter(([key]) => key !== "label").map(([, value]) => Number(value)));
  const peak = Math.max(0, ...values.filter((value) => Number.isFinite(value)));
  return peak === 0 ? 1 : peak * 1.1;
}
