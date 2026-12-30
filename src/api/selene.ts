import { seleneGet, selenePost, type RequestOptions } from "./client.ts";
import { createOperationMutation, type AcceptedOperation } from "./operations.ts";

export const completedBenchmarkRunId = "4b23fd55-2d72-4b30-a3a6-57b1062b5547";

export type BenchmarkRun = {
  id: string;
  name: string;
  status: string;
  preset: string;
  dataset_id: string;
  commit_sha: string;
  configuration_id: string;
  started_at: string | null;
  completed_at: string | null;
  failure_count: number | null;
  summary: { trial_count: number; failure_count: number };
};

export type BenchmarkTrial = {
  id: string;
  run_id: string;
  trial_index: number;
  arm: string;
  cache_state: string;
  concurrency: number;
  repetition: number;
  status: string;
  success_count: number | null;
  failure_count: number | null;
  provisioning_latency_ms: number | null;
  error_code: string | null;
  workspace_batch_ns?: number;
  batch_prepare_ns?: number;
  mirror_population_ns?: number;
  cold_total_ns?: number;
};

export type TrialPage = {
  page: number;
  page_size: number;
  total: number;
  data: BenchmarkTrial[];
};

export type WorkspaceRecord = {
  id: string;
  name: string;
  repository_id: string;
  base_commit: string;
  branch_name: string | null;
  status: string;
  agent_label: string | null;
  node_id: string;
  created_at: string;
  ready_at: string | null;
  destroyed_at: string | null;
  error_code: string | null;
  error_message: string | null;
  cache_lease_id: string | null;
  head_sha: string | null;
  changed_path_count: number | null;
  uncommitted_path_count: number | null;
  freshness: string;
};

export type WorkspacePage = {
  page: number;
  page_size: number;
  total: number;
  data: WorkspaceRecord[];
};

export type HealthStatus = { status: string };
export type ReadyStatus = {
  status: string;
  checks: { name: string; status: string; checked_at: string | null }[];
};
export type SecurityStatus = {
  enforcement: string;
  iam: string;
  api_keys: string;
  enterprise_credentials: string;
  email: string;
  webhooks: string;
};

export function getBenchmark(runId: string): Promise<BenchmarkRun> {
  return seleneGet(`/api/v1/benchmarks/${encodeURIComponent(runId)}`);
}

export async function getAllTrials(runId: string): Promise<{ total: number; trials: BenchmarkTrial[] }> {
  const trials: BenchmarkTrial[] = [];
  let page = 1;
  let total = 0;
  do {
    const body = await seleneGet<TrialPage>(
      `/api/v1/benchmarks/${encodeURIComponent(runId)}/trials?page=${page}&page_size=100`,
    );
    total = body.total;
    trials.push(...(body.data ?? []));
    page += 1;
  } while (trials.length < total);
  return { total, trials };
}

export async function listWorkspaces(): Promise<{ total: number; workspaces: WorkspaceRecord[] }> {
  const workspaces: WorkspaceRecord[] = [];
  let page = 1;
  let total = 0;
  do {
    const body = await seleneGet<WorkspacePage>(`/api/v1/workspaces?page=${page}&page_size=100`);
    total = body.total;
    workspaces.push(...(body.data ?? []));
    page += 1;
    if (page > 20) break;
  } while (workspaces.length < total);
  return { total, workspaces };
}

export function getWorkspace(id: string): Promise<WorkspaceRecord> {
  return seleneGet(`/api/v1/workspaces/${encodeURIComponent(id)}`);
}

export function getHealth(): Promise<HealthStatus> {
  return seleneGet("/healthz");
}

export function getReady(): Promise<ReadyStatus> {
  return fetch("/readyz", { headers: { Accept: "application/json" } }).then(async (response) => {
    const body = (await response.json()) as ReadyStatus;
    return body;
  });
}

export function getSecurity(): Promise<SecurityStatus> {
  return seleneGet("/api/v1/security");
}

export type RepositoryRecord = {
  id: string;
  name: string;
  remote_url: string;
  provider: string;
  default_branch: string;
  status: string;
  cached_commit: string | null;
  created_at: string;
  updated_at: string;
  last_synced_at: string | null;
};

export type RepositoryPage = {
  page: number;
  page_size: number;
  total: number;
  data: RepositoryRecord[];
};

export type CacheEntry = {
  repository_id: string;
  state: string;
  object_format: string | null;
  object_count: number | null;
  object_count_source: string | null;
  disk_bytes: number | null;
  disk_bytes_source: string | null;
  lease_count: number;
  last_successful_sync_at: string | null;
  last_error_code: string | null;
  freshness: string;
};

export type CacheRollup = {
  node_id: string;
  capacity_bytes: number | null;
  used_bytes: number | null;
  object_count: number | null;
  hit_count: number | null;
  miss_count: number | null;
  measurement_source: string;
  freshness: string;
};

export type RefEntry = { name: string; commit_sha: string };
export type CommitEntry = {
  commit_sha: string;
  author_name: string | null;
  authored_at: string | null;
  message: string | null;
};

export type NamedPage<T> = {
  page: number;
  page_size: number;
  total: number;
  data: T[];
};

export function listRepositories(page = 1, pageSize = 20): Promise<RepositoryPage> {
  return seleneGet(`/api/v1/repositories?page=${page}&page_size=${pageSize}`);
}

export function getRepository(id: string, options?: RequestOptions): Promise<RepositoryRecord> {
  return seleneGet(`/api/v1/repositories/${encodeURIComponent(id)}`, options);
}

export function getRepositoryCache(id: string, options?: RequestOptions): Promise<CacheEntry> {
  return seleneGet(`/api/v1/repositories/${encodeURIComponent(id)}/cache`, options);
}

export function listRepositoryRefs(id: string, page = 1, pageSize = 20, options?: RequestOptions): Promise<NamedPage<RefEntry>> {
  return seleneGet(`/api/v1/repositories/${encodeURIComponent(id)}/refs?page=${page}&page_size=${pageSize}`, options);
}

export function listRepositoryCommits(id: string, page = 1, pageSize = 20, options?: RequestOptions): Promise<NamedPage<CommitEntry>> {
  return seleneGet(`/api/v1/repositories/${encodeURIComponent(id)}/commits?page=${page}&page_size=${pageSize}`, options);
}

// Retain unresolved operation IDs across route changes in this browser session.
const repositorySyncs = new Map<string, ReturnType<typeof createOperationMutation>>();
export function repositorySync(id: string) {
  let mutation = repositorySyncs.get(id);
  if (!mutation) {
    mutation = createOperationMutation(
      (signal) => selenePost<AcceptedOperation>(`/api/v1/repositories/${encodeURIComponent(id)}/sync`, {}, { signal }),
      { matches: (operation) => operation.type === "repository_sync" && operation.repository_id === id },
    );
    repositorySyncs.set(id, mutation);
  }
  return mutation;
}

export function getCacheRollup(): Promise<CacheRollup> {
  return seleneGet("/api/v1/cache");
}
