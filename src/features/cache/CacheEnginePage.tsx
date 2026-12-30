import { useEffect, useState } from "react";
import { Alert, Badge, Button } from "@sakaniui/react";
import { Link } from "react-router";
import { SeleneApiError } from "../../api/client.ts";
import { formatByteCount, formatWhen, unavailable } from "../../api/format.ts";
import {
  getCacheRollup,
  getRepositoryCache,
  listRepositories,
  type CacheEntry,
  type CacheRollup,
  type RepositoryRecord,
} from "../../api/selene.ts";
import { LivePager } from "../../components/shared/LivePager.tsx";
import { MetricCard } from "../overview/MetricCard.tsx";

function sourceText(value: string | null | undefined): string {
  if (!value || value === "unavailable") return unavailable();
  return value;
}

function countText(value: number | null | undefined): string {
  return value == null ? unavailable() : String(value);
}

export default function CacheEnginePage() {
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);
  const [total, setTotal] = useState(0);
  const [rollup, setRollup] = useState<CacheRollup | null>(null);
  const [rows, setRows] = useState<{ repo: RepositoryRecord; cache: CacheEntry | null }[]>([]);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    Promise.all([getCacheRollup(), listRepositories(page, 20)])
      .then(async ([nextRollup, repos]) => {
        const entries = await Promise.all(
          (repos.data ?? []).map(async (repo) => {
            try {
              return { repo, cache: await getRepositoryCache(repo.id) };
            } catch {
              return { repo, cache: null };
            }
          }),
        );
        if (cancelled) return;
        setRollup(nextRollup);
        setRows(entries);
        setTotal(repos.total);
        setPageSize(repos.page_size);
        setError(null);
      })
      .catch((cause: unknown) => {
        if (cancelled) return;
        setRollup(null);
        setRows([]);
        setError(cause instanceof SeleneApiError ? cause.code : "request_failed");
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [attempt, page]);

  return (
    <div className="page-stack page-stack--tight">
      <header className="page-header">
        <div>
          <h1>Cache Engine</h1>
          <p>Node-local cache rollup from the control plane. Hit rate and eviction count are not measured.</p>
        </div>
      </header>
      <section className="kpi-grid" aria-label="Cache rollup">
        <MetricCard title="Node" value={rollup?.node_id ?? (loading ? "…" : unavailable())} context="The single v1 cache host." />
        <MetricCard title="Used" value={loading ? "…" : formatByteCount(rollup?.used_bytes)} context="Sum of measured disk bytes. Unavailable when any entry is unmeasured." />
        <MetricCard title="Objects" value={loading ? "…" : countText(rollup?.object_count)} context="Sum of measured object counts. Unavailable when any entry is unmeasured." />
        <MetricCard title="Capacity" value={loading ? "…" : formatByteCount(rollup?.capacity_bytes)} context="No capacity is configured on this server." />
        <MetricCard title="Hits" value={loading ? "…" : countText(rollup?.hit_count)} context="Not measured. Not shown as zero." />
        <MetricCard title="Misses" value={loading ? "…" : countText(rollup?.miss_count)} context="Not measured. Not shown as zero." />
      </section>
      <p className="section-note">
        Rollup measurement source: {loading ? "…" : sourceText(rollup?.measurement_source)}. Freshness: {loading ? "…" : sourceText(rollup?.freshness)}. Per-repository sources are listed below.
      </p>
      {loading ? <p className="section-note">Loading cache records.</p> : null}
      {error ? (
        <>
          <Alert color="danger" title="Cache could not be loaded" description={error} />
          <Button type="button" size="sm" variant="outline" onClick={() => setAttempt((value) => value + 1)}>
            Retry
          </Button>
        </>
      ) : (
        <div className="live-table">
          <table>
            <thead>
              <tr>
                <th scope="col">Repository</th>
                <th scope="col">State</th>
                <th scope="col">Objects</th>
                <th scope="col">Object source</th>
                <th scope="col">Disk</th>
                <th scope="col">Disk source</th>
                <th scope="col">Leases</th>
                <th scope="col">Last successful sync</th>
              </tr>
            </thead>
            <tbody>
              {rows.length === 0 ? (
                <tr>
                  <td colSpan={8}>No repository cache rows on this page.</td>
                </tr>
              ) : rows.map((row) => (
                <tr key={row.repo.id}>
                  <td>
                    <Link className="row-link" to={`/repositories/${row.repo.id}`}>{row.repo.name}</Link>
                  </td>
                  <td>{row.cache ? <Badge variant={row.cache.state === "ready" ? "success" : "neutral"}>{row.cache.state}</Badge> : unavailable()}</td>
                  <td>{countText(row.cache?.object_count)}</td>
                  <td>{sourceText(row.cache?.object_count_source)}</td>
                  <td>{formatByteCount(row.cache?.disk_bytes)}</td>
                  <td>{sourceText(row.cache?.disk_bytes_source)}</td>
                  <td>{row.cache ? String(row.cache.lease_count) : unavailable()}</td>
                  <td>{formatWhen(row.cache?.last_successful_sync_at)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <LivePager page={page} pageSize={pageSize} total={total} onPage={setPage} />
    </div>
  );
}
