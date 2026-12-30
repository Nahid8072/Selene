import test, { afterEach } from "node:test";
import assert from "node:assert/strict";
import { seleneGet, selenePost, seleneDelete, SeleneApiError } from "../../src/api/client.ts";
import { createOperationMutation, pollOperation } from "../../src/api/operations.ts";
import { repositorySync } from "../../src/api/selene.ts";

const originalFetch = globalThis.fetch;
afterEach(() => { globalThis.fetch = originalFetch; });
const json = (body, status = 200) => new Response(JSON.stringify(body), { status });
const op = (status, extra = {}) => ({ id: "op-1", type: "repository_sync", repository_id: "repo-1", status, error_code: null, error_message: null, ...extra });
const hang = (_path, { signal }) => new Promise((_, reject) => {
  signal.throwIfAborted();
  signal.addEventListener("abort", () => reject(signal.reason), { once: true });
});

test("POST sends JSON and DELETE accepts an empty 204", async () => {
  const calls = [];
  globalThis.fetch = async (path, options) => {
    calls.push({ path, ...options });
    return options.method === "DELETE" ? new Response(null, { status: 204 }) : json({ operation_id: "op-1" }, 202);
  };
  assert.equal((await selenePost("/sync", { value: 1 })).operation_id, "op-1");
  assert.equal(await seleneDelete("/resource"), undefined);
  assert.equal(calls[0].method, "POST");
  assert.equal(calls[0].headers["Content-Type"], "application/json");
  assert.equal(calls[0].body, '{"value":1}');
  assert.equal(calls[1].method, "DELETE");
});

test("HTTP errors preserve status, code, message and correlation", async () => {
  globalThis.fetch = async () => json({ error: { code: "sync_in_progress", message: "Already running", correlation_id: "trace-1" } }, 409);
  await assert.rejects(selenePost("/sync", {}), error => error instanceof SeleneApiError && error.status === 409 && error.code === "sync_in_progress" && error.message === "Already running" && error.correlationId === "trace-1");
});

test("non-JSON errors are safe and malformed success is rejected", async () => {
  globalThis.fetch = async () => new Response("<html>proxy details</html>", { status: 502 });
  await assert.rejects(seleneGet("/x"), { code: "request_failed", message: "request_failed" });
  globalThis.fetch = async () => new Response("not JSON");
  await assert.rejects(seleneGet("/x"), { code: "invalid_response" });
});

test("request deadline aborts a stalled fetch", async () => {
  globalThis.fetch = hang;
  await assert.rejects(selenePost("/sync", {}, { timeoutMs: 10 }), { code: "request_timeout" });
});

test("request deadline also covers response body consumption", async () => {
  globalThis.fetch = async (_path, { signal }) => ({ ok: true, status: 200, text: () => hang("", { signal }) });
  await assert.rejects(seleneGet("/x", { timeoutMs: 10 }), { code: "request_timeout" });
});

test("caller abort cancels before sending a request", async () => {
  globalThis.fetch = () => { assert.fail("fetch must not run"); };
  const controller = new AbortController(); controller.abort();
  await assert.rejects(seleneGet("/x", { signal: controller.signal }), { name: "AbortError" });
});

test("polling follows real accepted/running states until confirmed success", async () => {
  const states = ["accepted", "running", "succeeded"];
  const observed = [];
  globalThis.fetch = async path => { assert.equal(path, "/api/v1/operations/op-1"); return json(op(states.shift())); };
  assert.equal((await pollOperation("op-1", { intervalMs: 1, onUpdate: x => observed.push(x.status) })).status, "succeeded");
  assert.deepEqual(observed, ["accepted", "running", "succeeded"]);
});

test("failed operation retains backend error and never reports success", async () => {
  globalThis.fetch = async () => json(op("failed", { error_code: "upstream_unavailable" }));
  const mutation = createOperationMutation(async () => ({ operation_id: "op-1", status: "accepted" }));
  await mutation.start();
  assert.equal(mutation.getSnapshot().phase, "failed");
  assert.equal(mutation.getSnapshot().error, "upstream_unavailable");
  assert.equal(mutation.getSnapshot().blocked, false);
});

test("poll deadline bounds a stalled status request", async () => {
  globalThis.fetch = hang;
  await assert.rejects(pollOperation("op-1", { timeoutMs: 10 }), { code: "operation_timeout" });
});

test("deadline expires while a nonterminal operation remains running", async () => {
  globalThis.fetch = async () => json(op("running"));
  await assert.rejects(pollOperation("op-1", { timeoutMs: 10, intervalMs: 100 }), { code: "operation_timeout" });
});

test("wrong operation identity and unknown status fail closed", async () => {
  for (const response of [op("succeeded", { id: "other" }), op("unknown")]) {
    globalThis.fetch = async () => json(response);
    await assert.rejects(pollOperation("op-1"), { code: "invalid_operation_response" });
  }
});

test("synchronous duplicate submissions send only one POST", async () => {
  let posts = 0; let release;
  const gate = new Promise(resolve => { release = resolve; });
  globalThis.fetch = async () => json(op("succeeded"));
  const mutation = createOperationMutation(async () => { posts++; await gate; return { operation_id: "op-1", status: "accepted" }; });
  const first = mutation.start();
  await mutation.start();
  assert.equal(posts, 1); assert.equal(mutation.getSnapshot().phase, "submitting");
  release(); await first;
  assert.equal(mutation.getSnapshot().phase, "succeeded");
});

test("timeout keeps operation ID and resume does not resubmit", async () => {
  let posts = 0;
  globalThis.fetch = hang;
  const mutation = createOperationMutation(async () => { posts++; return { operation_id: "op-1", status: "accepted" }; }, { timeoutMs: 10 });
  await mutation.start();
  assert.equal(mutation.getSnapshot().phase, "timeout");
  assert.equal(mutation.getSnapshot().operationId, "op-1");
  await mutation.start(); assert.equal(posts, 1);
  globalThis.fetch = async () => json(op("succeeded"));
  await mutation.resume(); assert.equal(posts, 1);
  assert.equal(mutation.getSnapshot().phase, "succeeded");
});

test("unmount cancellation stops observation and can resume the known operation", async () => {
  let polling; const started = new Promise(resolve => { polling = resolve; });
  globalThis.fetch = (path, opts) => { polling(); return hang(path, opts); };
  let posts = 0; let notifications = 0;
  const mutation = createOperationMutation(async () => { posts++; return { operation_id: "op-1", status: "accepted" }; });
  const unsubscribe = mutation.subscribe(() => notifications++);
  const pending = mutation.start(); await started;
  unsubscribe(); const before = notifications; mutation.cancel(); await pending;
  assert.equal(notifications, before); assert.equal(mutation.getSnapshot().phase, "interrupted");
  globalThis.fetch = async () => json(op("succeeded")); await mutation.resume();
  assert.equal(posts, 1); assert.equal(mutation.getSnapshot().phase, "succeeded");
});

test("ambiguous network submission is blocked, not automatically retried", async () => {
  let posts = 0;
  const mutation = createOperationMutation(async () => { posts++; throw new SeleneApiError(0, "network_error"); });
  await mutation.start(); await mutation.start();
  assert.equal(posts, 1); assert.equal(mutation.getSnapshot().blocked, true);
});

test("definitive request rejection allows a deliberate retry", async () => {
  let posts = 0;
  const mutation = createOperationMutation(async () => { posts++; throw new SeleneApiError(400, "invalid_remote_url"); });
  await mutation.start(); await mutation.start();
  assert.equal(posts, 2); assert.equal(mutation.getSnapshot().phase, "error");
});

test("repository synchronization uses the real endpoint and checks repository identity", async () => {
  const calls = [];
  globalThis.fetch = async (path, options) => {
    calls.push({ path, method: options.method });
    return options.method === "POST" ? json({ operation_id: "op-1", status: "running" }, 202) : json(op("succeeded", { repository_id: "wrong-repository" }));
  };
  const mutation = repositorySync("repo-test"); await mutation.start();
  assert.deepEqual(calls, [{ path: "/api/v1/repositories/repo-test/sync", method: "POST" }, { path: "/api/v1/operations/op-1", method: "GET" }]);
  assert.equal(mutation.getSnapshot().phase, "error"); assert.equal(mutation.getSnapshot().blocked, true);
  assert.equal(repositorySync("repo-test"), mutation);
});
