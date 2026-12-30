import { useEffect, useMemo, useSyncExternalStore } from "react";
import { Alert, Button } from "@sakaniui/react";
import { repositorySync } from "../../api/selene.ts";

export function RepositorySyncAction({ id, syncing, onSettled }: { id: string; syncing: boolean; onSettled: () => void }) {
  const mutation = useMemo(() => repositorySync(id), [id]);
  const state = useSyncExternalStore(mutation.subscribe, mutation.getSnapshot);
  const busy = state.phase === "submitting" || state.phase === "polling";
  useEffect(() => () => mutation.cancel(), [mutation]);
  useEffect(() => {
    if (state.phase === "succeeded" || state.phase === "failed") onSettled();
  }, [state.phase, state.operationId, onSettled]);

  let title = "";
  let description = "";
  if (state.phase === "submitting") {
    title = "Submitting synchronization";
    description = "Waiting for the control plane to return an operation ID.";
  } else if (state.phase === "polling") {
    title = "Synchronization in progress";
    description = `Operation ${state.operationId}: ${state.operation?.status ?? "awaiting status"}.`;
  } else if (state.phase === "succeeded") {
    title = "Synchronization succeeded";
    description = `Operation ${state.operationId} was confirmed succeeded by the control plane.`;
  } else if (state.phase === "failed") {
    title = "Synchronization failed";
    description = `Operation ${state.operationId}: ${state.error}.`;
  } else if (state.phase !== "idle") {
    title = state.phase === "timeout" ? "Synchronization check timed out" : state.phase === "interrupted" ? "Synchronization observation stopped" : "Synchronization request could not be completed";
    description = `${state.error ?? ""}. ${state.operationId ? `Operation ${state.operationId}. Check its status without submitting again.` : state.blocked ? "The request outcome is unknown. Reload repository details before attempting another synchronization." : "No operation was accepted. You can retry synchronization."} Server work may continue; this does not cancel it.`;
  }

  return (
    <div>
      <div className="detail-actions">
        <Button type="button" variant="secondary" size="sm" loading={busy}
          disabled={state.blocked || syncing} onClick={() => void mutation.start()}>
          {busy ? "Synchronizing…" : "Synchronize"}
        </Button>
        {state.blocked && state.operationId && !busy ? (
          <Button type="button" variant="outline" size="sm" onClick={() => void mutation.resume()}>Check operation</Button>
        ) : null}
        <Button type="button" variant="outline" size="sm" disabled>Warm cache</Button>
      </div>
      {title ? <div aria-live="polite"><Alert title={title} description={description}
        color={state.phase === "succeeded" ? "success" : state.phase === "failed" || state.phase === "error" ? "danger" : busy ? "info" : "warning"} /></div> : null}
      {syncing && state.phase === "idle" ? <p className="section-note">The repository already reports an active synchronization. Refresh details to check its state.</p> : null}
    </div>
  );
}
