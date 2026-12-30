import { useEffect, useState } from "react";
import { Alert, Button } from "@sakaniui/react";
import { SeleneApiError } from "../../api/client.ts";
import { listWorkspaces, type WorkspaceRecord } from "../../api/selene.ts";
import { MetricCard } from "../overview/MetricCard.tsx";
import { WorkspaceActionMenu } from "./WorkspaceActionMenu.tsx";
import { WorkspaceTable } from "./WorkspaceTable.tsx";

export default function WorkspacesPage() {
  const [rows, setRows] = useState<WorkspaceRecord[]>([]);
  const [total, setTotal] = useState(0);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    listWorkspaces()
      .then((page) => {
        if (cancelled) return;
        setRows(page.workspaces);
        setTotal(page.total);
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
    };
  }, [attempt]);

  const ready = rows.filter((row) => row.status === "ready").length;

  return (
    <div className="page-stack page-stack--tight">
      <header className="page-header">
        <div>
          <h1>Agent Workspaces</h1>
          <p>Database workspace records provisioned from a pinned commit. Benchmark checkouts are not listed here.</p>
        </div>
      </header>
      <WorkspaceActionMenu />
      <section className="kpi-grid" aria-label="Workspace summary">
        <MetricCard title="Records" value={loading ? "…" : String(total)} context="Rows returned by the workspace list." />
        <MetricCard title="Ready on this load" value={loading ? "…" : String(ready)} context="Counted from the loaded records, not from a separate metric." />
      </section>
      {loading ? <p className="section-note">Loading workspaces.</p> : null}
      {error ? (
        <>
          <Alert color="danger" title="Workspaces could not be loaded" description={error} />
          <Button type="button" size="sm" variant="outline" onClick={() => setAttempt((value) => value + 1)}>
            Retry
          </Button>
        </>
      ) : (
        <WorkspaceTable rows={rows} />
      )}
      <p className="section-note">
        Creating, stopping, and destroying workspaces stays disabled on this screen. A workspace is an independent Git directory, not an operating-system sandbox.
      </p>
    </div>
  );
}
