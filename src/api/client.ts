export class SeleneApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly correlationId?: string;

  constructor(status: number, code: string, message = code, correlationId?: string) {
    super(message);
    this.status = status;
    this.code = code;
    this.correlationId = correlationId;
  }
}

export type RequestOptions = { signal?: AbortSignal; timeoutMs?: number };

export function seleneGet<T>(path: string, options?: RequestOptions): Promise<T> {
  return request<T>(path, "GET", undefined, options);
}

export function selenePost<T>(path: string, body: unknown, options?: RequestOptions): Promise<T> {
  return request<T>(path, "POST", body, options);
}

export function seleneDelete<T = void>(path: string, options?: RequestOptions): Promise<T> {
  return request<T>(path, "DELETE", undefined, options);
}

async function request<T>(path: string, method: string, body: unknown, options: RequestOptions = {}): Promise<T> {
  const timeout = new AbortController();
  const timer = setTimeout(() => timeout.abort(), options.timeoutMs ?? 15_000);
  const signal = options.signal ? AbortSignal.any([options.signal, timeout.signal]) : timeout.signal;
  try {
    signal.throwIfAborted();
    const response = await fetch(path, {
      method,
      headers: { Accept: "application/json", ...(body === undefined ? {} : { "Content-Type": "application/json" }) },
      body: body === undefined ? undefined : JSON.stringify(body),
      signal,
    });
    const text = await response.text();
    signal.throwIfAborted();
    let parsed: unknown = null;
    if (text) {
      try { parsed = JSON.parse(text) as unknown; } catch { /* Never display a proxy's HTML error page. */ }
    }
    if (!response.ok) {
      const error = errorBody(parsed);
      throw new SeleneApiError(response.status, error.code, error.message, error.correlationId);
    }
    if (response.status !== 204 && parsed === null) throw new SeleneApiError(response.status, "invalid_response");
    return (response.status === 204 ? undefined : parsed) as T;
  } catch (error) {
    if (options.signal?.aborted) throw options.signal.reason;
    if (timeout.signal.aborted) throw new SeleneApiError(0, "request_timeout");
    if (error instanceof SeleneApiError) throw error;
    throw new SeleneApiError(0, "network_error");
  } finally {
    clearTimeout(timer);
  }
}

function errorBody(body: unknown): { code: string; message?: string; correlationId?: string } {
  if (!body || typeof body !== "object" || !("error" in body)) return { code: "request_failed" };
  const error = body.error;
  if (!error || typeof error !== "object") return { code: "request_failed" };
  return {
    code: "code" in error && typeof error.code === "string" ? error.code : "request_failed",
    message: "message" in error && typeof error.message === "string" ? error.message : undefined,
    correlationId: "correlation_id" in error && typeof error.correlation_id === "string" ? error.correlation_id : undefined,
  };
}
