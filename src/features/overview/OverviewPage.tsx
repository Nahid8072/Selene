import { useEffect, useState } from "react";
import { Alert, Badge, Button } from "@sakaniui/react";
import { SeleneApiError } from "../../api/client.ts";
import { formatWhen } from "../../api/format.ts";
import { getHealth, getReady, getSecurity, type ReadyStatus, type SecurityStatus } from "../../api/selene.ts";
import { ActiveWorkloadsTable } from "./ActiveWorkloadsTable.tsx";
import { CacheHealthPanel } from "./CacheHealthPanel.tsx";
import { MetricCard } from "./MetricCard.tsx";
import { PageHeader } from "./PageHeader.tsx";
import { RecentActivity } from "./RecentActivity.tsx";
import { RepositoryOperationsChart } from "./RepositoryOperationsChart.tsx";
import { overviewModel } from "../../fixtures/overview.ts";

export default function OverviewPage() {
  const [health, setHealth] = useState<string | null>(null);
  const [ready, setReady] = useState<ReadyStatus | null>(null);
  const [security, setSecurity] = useState<SecurityStatus | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    let cancelled = false;
    Promise.all([getHealth(), getReady(), getSecurity()])
      .then(([nextHealth, nextReady, nextSecurity]) => {
        if (cancelled) return;
        setHealth(nextHealth.status);
        setReady(nextReady);
        setSecurity(nextSecurity);
        setError(null);
      })
      .catch((cause: unknown) => {
        if (cancelled) return;
        setError(cause instanceof SeleneApiError ? cause.code : "request_failed");
      });
    return () => {
      cancelled = true;
    };
  }, [attempt]);

  return (
    <div className="page-stack">
      <section className="panel" aria-labelledby="live-control-plane">
        <h2 id="live-control-plane">Control plane</h2>
        <p className="section-note">Live reads of health, readiness, and security. Access control is not enforced, and a workspace is not an agent sandbox.</p>
        {error ? (
          <>
            <Alert color="danger" title="Status could not be loaded" description={error} />
            <Button type="button" size="sm" variant="outline" onClick={() => setAttempt((value) => value + 1)}>
              Retry
            </Button>
          </>
        ) : (
          <ul className="health-list">
            <li>
              <div>
                <p className="config-row__label">Control plane</p>
                <p className="section-note">GET /healthz</p>
              </div>
              <Badge variant={health === "up" ? "success" : "neutral"}>{health ?? "Loading"}</Badge>
            </li>
            <li>
              <div>
                <p className="config-row__label">Readiness</p>
                <p className="section-note">GET /readyz</p>
              </div>
              <Badge variant={ready?.status === "ready" ? "success" : "warning"}>{ready?.status ?? "Loading"}</Badge>
            </li>
            {(ready?.checks ?? []).map((check) => (
              <li key={check.name}>
                <div>
                  <p className="config-row__label">{check.name}</p>
                  <p className="section-note">{formatWhen(check.checked_at)}</p>
                </div>
                <Badge variant={check.status === "up" ? "success" : "danger"}>{check.status}</Badge>
              </li>
            ))}
            <li>
              <div>
                <p className="config-row__label">Security enforcement</p>
                <p className="section-note">
                  IAM {security?.iam ?? "…"}, API keys {security?.api_keys ?? "…"}, credentials {security?.enterprise_credentials ?? "…"}
                </p>
              </div>
              <Badge variant="neutral">{security?.enforcement ?? "Loading"}</Badge>
            </li>
          </ul>
        )}
      </section>
      <Alert
        color="neutral"
        title="Illustrative sample"
        description="The charts and tables below are fixture data. They are not live Selene measurements."
      />
      <PageHeader />
      <section className="kpi-grid" aria-label="Sample summary">
        {overviewModel.metrics.map((metric) => (
          <MetricCard key={metric.title} title={metric.title} value={metric.value} context={`Sample. ${metric.context}`} />
        ))}
      </section>
      <div className="split">
        <RepositoryOperationsChart />
        <CacheHealthPanel />
      </div>
      <div className="split">
        <ActiveWorkloadsTable />
        <RecentActivity />
      </div>
    </div>
  );
}
