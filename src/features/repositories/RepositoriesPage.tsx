import { useEffect, useState } from "react";
import { Alert, Button } from "@sakaniui/react";
import { SeleneApiError } from "../../api/client.ts";
import { listRepositories, type RepositoryRecord } from "../../api/selene.ts";
import { LivePager } from "../../components/shared/LivePager.tsx";
import { MetricCard } from "../overview/MetricCard.tsx";
import { RepositoryTable } from "./RepositoryTable.tsx";

export default function RepositoriesPage() {
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);
  const [total, setTotal] = useState(0);
  const [rows, setRows] = useState<RepositoryRecord[]>([]);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    listRepositories(page, 20)
      .then((body) => {
        if (cancelled) return;
        setRows(body.data ?? []);
        setTotal(body.total);
        setPageSize(body.page_size);
        setError(null);
      })
      .catch((cause: unknown) => {
        if (cancelled) return;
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

  const ready = rows.filter((row) => row.status === "ready").length;

  return (
    <div className="page-stack">
      <header className="page-header">
        <div>
          <h1>Repositories</h1>
          <p>Registered Git sources on this control plane. Adding a repository stays disabled.</p>
        </div>
        <div className="page-header__actions">
          <Button type="button" variant="secondary" size="sm" disabled>
            Add Repository
          </Button>
        </div>
      </header>
      <section className="kpi-grid" aria-label="Repository summary">
        <MetricCard title="Records" value={loading ? "…" : String(total)} context="Rows in the repository registry." />
        <MetricCard title="Ready on this page" value={loading ? "…" : String(ready)} context="Counted from the loaded page, not from a separate metric." />
      </section>
      {loading ? <p className="section-note">Loading repositories.</p> : null}
      {error ? (
        <>
          <Alert color="danger" title="Repositories could not be loaded" description={error} />
          <Button type="button" size="sm" variant="outline" onClick={() => setAttempt((value) => value + 1)}>
            Retry
          </Button>
        </>
      ) : (
        <RepositoryTable rows={rows} />
      )}
      <LivePager page={page} pageSize={pageSize} total={total} onPage={setPage} />
    </div>
  );
}
