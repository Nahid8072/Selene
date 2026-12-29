import { SeleneApiError, seleneGet } from "./client.ts";

export type Operation = {
  id: string;
  type: string;
  status: "accepted" | "running" | "needs_reconciliation" | "succeeded" | "failed";
  repository_id: string | null;
  error_code: string | null;
  error_message: string | null;
};

export type AcceptedOperation = { operation_id: string; status: string };
export type PollOptions = {
  signal?: AbortSignal;
  timeoutMs?: number;
  intervalMs?: number;
  onUpdate?: (operation: Operation) => void;
  matches?: (operation: Operation) => boolean;
};

function delay(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    signal.throwIfAborted();
    const timer = setTimeout(() => { signal.removeEventListener("abort", abort); resolve(); }, ms);
    function abort() { clearTimeout(timer); signal.removeEventListener("abort", abort); reject(signal.reason); }
    signal.addEventListener("abort", abort, { once: true });
  });
}

export async function pollOperation(id: string, options: PollOptions = {}): Promise<Operation> {
  const deadline = new AbortController();
  // Backend network work has a 15-minute deadline; allow time for finalization.
  const timer = setTimeout(() => deadline.abort(), options.timeoutMs ?? 16 * 60_000);
  const signal = options.signal ? AbortSignal.any([options.signal, deadline.signal]) : deadline.signal;
  try {
    while (true) {
      const op = await seleneGet<Operation>(`/api/v1/operations/${encodeURIComponent(id)}`, { signal });
      if (!op || op.id !== id || !["accepted", "running", "needs_reconciliation", "succeeded", "failed"].includes(op.status) ||
        (options.matches && !options.matches(op))) throw new SeleneApiError(0, "invalid_operation_response");
      signal.throwIfAborted();
      options.onUpdate?.(op);
      if (op.status === "succeeded" || op.status === "failed") return op;
      await delay(options.intervalMs ?? 1000, signal);
    }
  } catch (error) {
    if (options.signal?.aborted) throw options.signal.reason;
    if (deadline.signal.aborted) throw new SeleneApiError(0, "operation_timeout");
    throw error;
  } finally { clearTimeout(timer); }
}

export type MutationState = {
  phase: "idle" | "submitting" | "polling" | "succeeded" | "failed" | "timeout" | "error" | "interrupted";
  blocked: boolean;
  operationId?: string;
  operation?: Operation;
  error?: string;
};

// The synchronous guard also protects against clicks before React re-renders.
// Unknown outcomes stay blocked: resuming observation never repeats the POST.
export function createOperationMutation(
  submit: (signal: AbortSignal) => Promise<AcceptedOperation>,
  options: Omit<PollOptions, "signal" | "onUpdate"> = {},
) {
  let state: MutationState = { phase: "idle", blocked: false };
  let active: AbortController | undefined;
  const listeners = new Set<() => void>();
  function publish(next: MutationState) { state = next; listeners.forEach((listener) => listener()); }
  async function execute(resume: boolean) {
    if (active || (resume ? !state.operationId || !state.blocked : state.blocked)) return;
    const controller = new AbortController();
    active = controller;
    let operationId = resume ? state.operationId : undefined;
    publish({ phase: resume ? "polling" : "submitting", blocked: true, operationId });
    try {
      if (!resume) {
        const accepted = await submit(controller.signal);
        if (!accepted || typeof accepted.operation_id !== "string" || !/^[a-zA-Z0-9_-]+$/.test(accepted.operation_id)) {
          throw new SeleneApiError(0, "invalid_operation_response");
        }
        operationId = accepted.operation_id;
      }
      controller.signal.throwIfAborted();
      publish({ phase: "polling", blocked: true, operationId });
      const operation = await pollOperation(operationId!, {
        ...options, signal: controller.signal,
        onUpdate: (operation) => publish({ phase: "polling", blocked: true, operationId, operation }),
      });
      publish({ phase: operation.status === "succeeded" ? "succeeded" : "failed", blocked: false, operationId, operation,
        error: operation.status === "failed" ? operation.error_code ?? operation.error_message ?? "operation_failed" : undefined });
    } catch (error) {
      const code = error instanceof SeleneApiError ? error.code : "request_failed";
      const uncertain = !!operationId || !(error instanceof SeleneApiError) || error.status === 0 || error.status >= 500 || code === "invalid_response" || code === "sync_in_progress";
      publish({ phase: controller.signal.aborted ? "interrupted" : code.endsWith("_timeout") ? "timeout" : "error",
        blocked: controller.signal.aborted || uncertain, operationId, operation: state.operation, error: code });
    } finally { active = undefined; }
  }
  return {
    getSnapshot: () => state,
    subscribe: (listener: () => void) => { listeners.add(listener); return () => { listeners.delete(listener); }; },
    start: () => execute(false),
    resume: () => execute(true),
    cancel: () => active?.abort(),
  };
}
