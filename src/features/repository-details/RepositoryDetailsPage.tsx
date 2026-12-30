import { useCallback, useEffect, useState } from "react";
import { Alert, Badge, Button } from "@sakaniui/react";
import { Link, useParams } from "react-router";
import { SeleneApiError } from "../../api/client.ts";
import { formatByteCount, formatWhen, unavailable } from "../../api/format.ts";
import {
  getRepository,
  getRepositoryCache,
  listRepositoryCommits,
  listRepositoryRefs,
  type CacheEntry,
  type CommitEntry,
  type RefEntry,
  type RepositoryRecord,
} from "../../api/selene.ts";
import { LivePager } from "../../components/shared/LivePager.tsx";
import { RepositorySyncAction } from "./RepositorySyncAction.tsx";

function statusVariant(status: string): "success" | "warning" | "danger" | "info" | "neutral" {
  if (status === "ready") return "success";
  if (status === "degraded") return "warning";
  if (status === "error") return "danger";
  if (status === "syncing") return "info";
  return "neutral";
}

function sourceText(value: string | null | undefined): string {
  if (!value || value === "unavailable") return unavailable();
  return value;
}

export default function RepositoryDetailsPage() {
  const { id = "" } = useParams();
  const [record, setRecord] = useState<RepositoryRecord | null>(null);
  const [cache, setCache] = useState<CacheEntry | null>(null);
  const [refs, setRefs] = useState<RefEntry[]>([]);
  const [commits, setCommits] = useState<CommitEntry[]>([]);
  const [refPage, setRefPage] = useState(1);
  const [commitPage, setCommitPage] = useState(1);
  const [refTotal, setRefTotal] = useState(0);
  const [commitTotal, setCommitTotal] = useState(0);
  const [refSize, setRefSize] = useState(20);
  const [commitSize, setCommitSize] = useState(20);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [attempt, setAttempt] = useState(0);
  const refresh = useCallback(() => {
    setRefPage(1);
    setCommitPage(1);
    setAttempt((value) => value + 1);
  }, []);

  useEffect(() => {
    let cancelled = false;
    const controller = new AbortController();
    const options = { signal: controller.signal };
    setLoading(true);
    Promise.all([
      getRepository(id, options),
      getRepositoryCache(id, options),
      listRepositoryRefs(id, refPage, 20, options),
      listRepositoryCommits(id, commitPage, 20, options),
    ])
      .then(([next, nextCache, nextRefs, nextCommits]) => {
        if (cancelled) return;
        setRecord(next);
        setCache(nextCache);
        setRefs(nextRefs.data ?? []);
        setCommits(nextCommits.data ?? []);
        setRefTotal(nextRefs.total);
        setCommitTotal(nextCommits.total);
        setRefSize(nextRefs.page_size);
        setCommitSize(nextCommits.page_size);
        setError(null);
      })
      .catch((cause: unknown) => {
        if (cancelled) return;
        setError(cause instanceof SeleneApiError ? cause.code : "request_failed");
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
      controller.abort();
    };
  }, [attempt, commitPage, id, refPage]);

  if (loading && record?.id !== id) {
    return <p className="section-note">Loading repository {id}.</p>;
  }
  if (!record || record.id !== id) {
    return (
      <div className="page-stack">
        <Alert color="danger" title="Repository not available" description={error ?? "not_found"} />
        <Button type="button" variant="outline" size="sm" onClick={() => setAttempt((value) => value + 1)}>
          Retry
        </Button>
        <Link to="/repositories">Repositories</Link>
      </div>
    );
  }

  return (
    <div className="page-stack page-stack--tight">
      {loading ? <p className="section-note" role="status">Refreshing repository details.</p> : null}
      {error ? <Alert color="warning" title="Repository refresh failed" description={`${error}. Displayed details are from the previous load.`} /> : null}
      <header className="panel">
        <nav className="crumb" aria-label="Breadcrumb">
          <Link to="/repositories">Repositories</Link>
          <span aria-hidden="true">/</span>
          <span aria-current="page">{record.name}</span>
        </nav>
        <div className="page-header">
          <div>
            <h1>{record.name}</h1>
            <p>{record.provider} · {record.default_branch}</p>
          </div>
          <Badge variant={statusVariant(record.status)}>{record.status}</Badge>
        </div>
        <dl className="detail-meta">
          <div>
            <dt>Repository ID</dt>
            <dd className="commit-sha">{record.id}</dd>
          </div>
          <div>
            <dt>Remote</dt>
            <dd>{record.remote_url || unavailable()}</dd>
          </div>
          <div>
            <dt>Pinned commit</dt>
            <dd className="commit-sha">{record.cached_commit ?? unavailable()}</dd>
          </div>
          <div>
            <dt>Last sync</dt>
            <dd>{formatWhen(record.last_synced_at)}</dd>
          </div>
          <div>
            <dt>Updated</dt>
            <dd>{formatWhen(record.updated_at)}</dd>
          </div>
          <div>
            <dt>Created</dt>
            <dd>{formatWhen(record.created_at)}</dd>
          </div>
        </dl>
        <RepositorySyncAction key={id} id={id} syncing={record.status === "syncing"} onSettled={refresh} />
        <Button type="button" variant="ghost" size="sm" disabled={loading} onClick={refresh}>Refresh details</Button>
      </header>
      <section className="panel" aria-labelledby="repo-cache">
        <h2 id="repo-cache">Cache</h2>
        <dl className="detail-meta">
          <div>
            <dt>State</dt>
            <dd>{cache?.state ?? unavailable()}</dd>
          </div>
          <div>
            <dt>Object format</dt>
            <dd>{cache?.object_format ?? unavailable()}</dd>
          </div>
          <div>
            <dt>Object count</dt>
            <dd>{cache?.object_count == null ? unavailable() : String(cache.object_count)}</dd>
          </div>
          <div>
            <dt>Object count source</dt>
            <dd>{sourceText(cache?.object_count_source)}</dd>
          </div>
          <div>
            <dt>Disk</dt>
            <dd>{formatByteCount(cache?.disk_bytes)}</dd>
          </div>
          <div>
            <dt>Disk source</dt>
            <dd>{sourceText(cache?.disk_bytes_source)}</dd>
          </div>
          <div>
            <dt>Leases</dt>
            <dd>{cache ? String(cache.lease_count) : unavailable()}</dd>
          </div>
          <div>
            <dt>Last successful sync</dt>
            <dd>{formatWhen(cache?.last_successful_sync_at)}</dd>
          </div>
          <div>
            <dt>Freshness</dt>
            <dd>{sourceText(cache?.freshness)}</dd>
          </div>
          <div>
            <dt>Last error</dt>
            <dd>{cache?.last_error_code ?? unavailable()}</dd>
          </div>
        </dl>
        <p className="section-note">Hit rate and eviction count are not returned by this API.</p>
      </section>
      <section className="panel" aria-labelledby="repo-refs">
        <h2 id="repo-refs">Refs</h2>
        {refs.length === 0 ? <p className="section-note">No refs are recorded for this page. A mirror that has never been fetched is empty.</p> : (
          <div className="live-table live-table--wrap">
            <table>
              <thead>
                <tr>
                  <th scope="col">Ref</th>
                  <th scope="col">Commit</th>
                </tr>
              </thead>
              <tbody>
                {refs.map((ref) => (
                  <tr key={ref.name}>
                    <td>{ref.name}</td>
                    <td className="commit-sha">{ref.commit_sha}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        <LivePager page={refPage} pageSize={refSize} total={refTotal} onPage={setRefPage} />
      </section>
      <section className="panel" aria-labelledby="repo-commits">
        <h2 id="repo-commits">Commits</h2>
        {commits.length === 0 ? <p className="section-note">No commits are recorded for this page.</p> : (
          <div className="live-table live-table--wrap">
            <table>
              <thead>
                <tr>
                  <th scope="col">Commit</th>
                  <th scope="col">Author</th>
                  <th scope="col">Authored</th>
                  <th scope="col">Message</th>
                </tr>
              </thead>
              <tbody>
                {commits.map((commit) => (
                  <tr key={commit.commit_sha}>
                    <td className="commit-sha">{commit.commit_sha}</td>
                    <td>{commit.author_name ?? unavailable()}</td>
                    <td>{formatWhen(commit.authored_at)}</td>
                    <td>{commit.message ?? unavailable()}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        <LivePager page={commitPage} pageSize={commitSize} total={commitTotal} onPage={setCommitPage} />
      </section>
    </div>
  );
}
