import { Badge, EmptyState } from "@sakaniui/react";
import { Link } from "react-router";
import { formatWhen, shortenIdentifier, unavailable } from "../../api/format.ts";
import type { RepositoryRecord } from "../../api/selene.ts";

function statusVariant(status: string): "success" | "warning" | "danger" | "info" | "neutral" {
  if (status === "ready") return "success";
  if (status === "degraded") return "warning";
  if (status === "error") return "danger";
  if (status === "syncing") return "info";
  return "neutral";
}

export function RepositoryTable({ rows }: { rows: RepositoryRecord[] }) {
  if (rows.length === 0) {
    return (
      <EmptyState
        type="no-data"
        title="No repositories"
        description="The control plane has no repository records."
      />
    );
  }
  return (
    <div className="live-table">
      <table>
        <colgroup>
          <col className="col-name" />
          <col className="col-provider" />
          <col className="col-status" />
          <col className="col-branch" />
          <col className="col-sync" />
          <col className="col-commit" />
        </colgroup>
        <thead>
          <tr>
            <th scope="col">Name</th>
            <th scope="col">Provider</th>
            <th scope="col">Status</th>
            <th scope="col">Default branch</th>
            <th scope="col">Last sync</th>
            <th scope="col">Pinned commit</th>
          </tr>
        </thead>
        <tbody>
          {rows.map((row) => (
            <tr key={row.id}>
              <td>
                <Link className="row-link cell-clip" to={`/repositories/${row.id}`} title={row.name}>
                  {row.name}
                </Link>
              </td>
              <td>
                <span className="cell-clip" title={row.provider}>{row.provider}</span>
              </td>
              <td>
                <Badge variant={statusVariant(row.status)}>{row.status}</Badge>
              </td>
              <td>
                <span className="cell-clip" title={row.default_branch}>{row.default_branch}</span>
              </td>
              <td>
                <span className="cell-clip" title={row.last_synced_at ?? unavailable()}>{formatWhen(row.last_synced_at)}</span>
              </td>
              <td>
                <span className="cell-clip commit-sha" title={row.cached_commit ?? unavailable()}>
                  {row.cached_commit ? shortenIdentifier(row.cached_commit) : unavailable()}
                </span>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
