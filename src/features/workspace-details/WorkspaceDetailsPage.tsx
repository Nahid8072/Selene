import { useEffect, useState } from "react";
import { Alert, Button } from "@sakaniui/react";
import { Link, useParams } from "react-router";
import { SeleneApiError } from "../../api/client.ts";
import { formatWhen, unavailable } from "../../api/format.ts";
import { getWorkspace, type WorkspaceRecord } from "../../api/selene.ts";
import { WorkspaceStatusBadge } from "../workspaces/WorkspaceStatusBadge.tsx";

export default function WorkspaceDetailsPage() {
  const { id = "" } = useParams();
  const [record, setRecord] = useState<WorkspaceRecord | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    getWorkspace(id)
      .then((next) => {
        if (cancelled) return;
        setRecord(next);
        setError(null);
      })
      .catch((cause: unknown) => {
        if (cancelled) return;
        setRecord(null);
        setError(cause instanceof SeleneApiError ? cause.code : "request_failed");
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [attempt, id]);

  if (loading) {
    return <p className="section-note">Loading workspace {id}.</p>;
  }
  if (error || !record) {
    return (
      <div className="page-stack">
        <Alert color="danger" title="Workspace not available" description={error ?? "not_found"} />
        <Button type="button" variant="outline" size="sm" onClick={() => setAttempt((value) => value + 1)}>
          Retry
        </Button>
        <Link to="/workspaces">Agent Workspaces</Link>
      </div>
    );
  }

  return (
    <div className="page-stack page-stack--tight">
      <header className="panel">
        <nav className="crumb" aria-label="Breadcrumb">
          <Link to="/workspaces">Agent Workspaces</Link>
          <span aria-hidden="true">/</span>
          <span aria-current="page">{record.name}</span>
        </nav>
        <div className="page-header">
          <div>
            <h1>{record.name}</h1>
            <p>Independent Git workspace. Not an operating-system sandbox, and not a benchmark checkout.</p>
          </div>
          <WorkspaceStatusBadge status={record.status} />
        </div>
        <dl className="detail-meta">
          <div>
            <dt>Workspace ID</dt>
            <dd className="commit-sha">{record.id}</dd>
          </div>
          <div>
            <dt>Repository ID</dt>
            <dd className="commit-sha">{record.repository_id}</dd>
          </div>
          <div>
            <dt>Base commit</dt>
            <dd className="commit-sha">{record.base_commit}</dd>
          </div>
          <div>
            <dt>HEAD</dt>
            <dd className="commit-sha">{record.head_sha ?? unavailable()}</dd>
          </div>
          <div>
            <dt>Branch</dt>
            <dd>{record.branch_name ?? unavailable()}</dd>
          </div>
          <div>
            <dt>Agent label</dt>
            <dd>{record.agent_label ?? unavailable()}</dd>
          </div>
          <div>
            <dt>Node</dt>
            <dd>{record.node_id || unavailable()}</dd>
          </div>
          <div>
            <dt>Created</dt>
            <dd>{formatWhen(record.created_at)}</dd>
          </div>
          <div>
            <dt>Ready</dt>
            <dd>{formatWhen(record.ready_at)}</dd>
          </div>
          <div>
            <dt>Lease</dt>
            <dd>{record.cache_lease_id ?? unavailable()}</dd>
          </div>
          <div>
            <dt>Changed paths</dt>
            <dd>{record.changed_path_count == null ? unavailable() : String(record.changed_path_count)}</dd>
          </div>
          <div>
            <dt>Freshness</dt>
            <dd>{record.freshness || unavailable()}</dd>
          </div>
          <div>
            <dt>Error</dt>
            <dd>{record.error_code ?? "None"}</dd>
          </div>
        </dl>
        <div className="detail-actions">
          <Button type="button" variant="secondary" size="sm" disabled>
            Stop
          </Button>
          <Button type="button" variant="secondary" size="sm" disabled>
            Restart
          </Button>
          <Button type="button" variant="outline" size="sm" disabled>
            Destroy
          </Button>
        </div>
      </header>
      <p className="section-note">Logs, resource samples, and a file tree are not returned by the workspace detail API.</p>
    </div>
  );
}
