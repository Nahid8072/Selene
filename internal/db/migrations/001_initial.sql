-- Selene Milestone 1 schema for PostgreSQL 16.
-- Ten application tables. No workloads, jobs, or cache_lease_id column.
-- operation_events.attributes has no size limit; that decision is still pending.

BEGIN;

CREATE SCHEMA IF NOT EXISTS selene;

CREATE FUNCTION selene.schema_version() RETURNS integer
LANGUAGE sql
STABLE
AS $$ SELECT 1 $$;

CREATE FUNCTION selene.valid_id(value text) RETURNS boolean
LANGUAGE sql
IMMUTABLE
AS $$
  SELECT value ~ '^[A-Za-z0-9_-]+$'
$$;

CREATE FUNCTION selene.full_sha(value text) RETURNS boolean
LANGUAGE sql
IMMUTABLE
AS $$
  SELECT value ~ '^[0-9a-fA-F]{40}$' OR value ~ '^[0-9a-fA-F]{64}$'
$$;

CREATE FUNCTION selene.measure_int_ok(val bigint, state text, source text) RETURNS boolean
LANGUAGE sql
IMMUTABLE
AS $$
  SELECT state IN ('measured', 'unavailable', 'not_applicable')
    AND (
      (val IS NULL AND state IN ('unavailable', 'not_applicable'))
      OR (
        val IS NOT NULL
        AND val >= 0
        AND state = 'measured'
        AND source IS NOT NULL
        AND length(btrim(source)) > 0
      )
    )
$$;

CREATE FUNCTION selene.measure_num_ok(val numeric, state text, source text) RETURNS boolean
LANGUAGE sql
IMMUTABLE
AS $$
  SELECT state IN ('measured', 'unavailable', 'not_applicable')
    AND (
      (val IS NULL AND state IN ('unavailable', 'not_applicable'))
      OR (
        val IS NOT NULL
        AND val >= 0
        AND state = 'measured'
        AND source IS NOT NULL
        AND length(btrim(source)) > 0
      )
    )
$$;

CREATE TABLE selene.repositories (
  id text PRIMARY KEY CHECK (selene.valid_id(id)),
  name text NOT NULL,
  remote_url text NOT NULL UNIQUE CHECK (
    remote_url !~ '://[^/]*@'
    AND length(btrim(remote_url)) > 0
  ),
  provider text NOT NULL CHECK (provider IN ('github', 'gitlab', 'self_hosted', 'other')),
  default_branch text NOT NULL,
  status text NOT NULL CHECK (status IN ('registered', 'syncing', 'ready', 'degraded', 'error')),
  cached_commit text CHECK (cached_commit IS NULL OR selene.full_sha(cached_commit)),
  cache_path text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  last_synced_at timestamptz
);

CREATE INDEX repositories_status_created_at
  ON selene.repositories (status, created_at);

CREATE TABLE selene.cache_entries (
  repository_id text PRIMARY KEY REFERENCES selene.repositories (id),
  state text NOT NULL CHECK (state IN ('empty', 'warming', 'ready', 'degraded', 'error')),
  object_format text,
  object_count bigint CHECK (object_count IS NULL OR object_count >= 0),
  object_count_source text,
  disk_bytes bigint CHECK (disk_bytes IS NULL OR disk_bytes >= 0),
  disk_bytes_source text,
  lease_count integer NOT NULL CHECK (lease_count >= 0),
  last_successful_sync_at timestamptz,
  last_error_code text,
  CHECK (
    (object_count IS NULL AND (object_count_source IS NULL OR object_count_source = 'unavailable'))
    OR (object_count IS NOT NULL AND object_count_source IS NOT NULL AND object_count_source <> 'unavailable')
  ),
  CHECK (
    (disk_bytes IS NULL AND (disk_bytes_source IS NULL OR disk_bytes_source = 'unavailable'))
    OR (disk_bytes IS NOT NULL AND disk_bytes_source IS NOT NULL AND disk_bytes_source <> 'unavailable')
  )
);

CREATE TABLE selene.workspaces (
  id text PRIMARY KEY CHECK (selene.valid_id(id)),
  name text NOT NULL,
  repository_id text NOT NULL REFERENCES selene.repositories (id),
  base_commit text NOT NULL CHECK (selene.full_sha(base_commit)),
  branch_name text,
  path text NOT NULL,
  status text NOT NULL CHECK (status IN (
    'requested', 'provisioning', 'ready', 'failed', 'stopping', 'stopped', 'destroying', 'destroyed'
  )),
  agent_label text CHECK (agent_label IS NULL OR char_length(agent_label) <= 128),
  node_id text NOT NULL CHECK (node_id = 'node-a'),
  created_at timestamptz NOT NULL DEFAULT now(),
  ready_at timestamptz,
  destroyed_at timestamptz,
  error_code text,
  error_message text
);

CREATE INDEX workspaces_repository_status_created_at
  ON selene.workspaces (repository_id, status, created_at);

CREATE INDEX workspaces_node_id
  ON selene.workspaces (node_id);

CREATE TABLE selene.cache_leases (
  id text PRIMARY KEY CHECK (selene.valid_id(id)),
  repository_id text NOT NULL REFERENCES selene.repositories (id),
  workspace_id text NOT NULL REFERENCES selene.workspaces (id),
  acquired_at timestamptz NOT NULL DEFAULT now(),
  released_at timestamptz,
  cleanup_pending boolean NOT NULL,
  CHECK (NOT cleanup_pending OR released_at IS NULL)
);

CREATE UNIQUE INDEX cache_leases_workspace_unreleased
  ON selene.cache_leases (workspace_id)
  WHERE released_at IS NULL;

CREATE INDEX cache_leases_repository_unreleased
  ON selene.cache_leases (repository_id)
  WHERE released_at IS NULL;

CREATE TABLE selene.datasets (
  id text PRIMARY KEY CHECK (selene.valid_id(id)),
  kind text NOT NULL CHECK (kind IN ('public_repository', 'synthetic')),
  name text NOT NULL,
  repository_id text REFERENCES selene.repositories (id),
  commit_sha text CHECK (commit_sha IS NULL OR selene.full_sha(commit_sha)),
  generator jsonb,
  CHECK (generator IS NULL OR jsonb_typeof(generator) = 'object'),
  CHECK (kind <> 'public_repository' OR generator IS NULL),
  CHECK (kind <> 'public_repository' OR repository_id IS NOT NULL),
  CHECK (id <> 'dataset_synthetic_overlap' OR (repository_id IS NULL AND kind = 'synthetic'))
);

CREATE TABLE selene.benchmark_configurations (
  id text PRIMARY KEY CHECK (selene.valid_id(id)),
  preset text NOT NULL CHECK (preset IN ('research', 'demonstration')),
  protocol text CHECK (protocol IS NULL OR protocol = 'foundation-07'),
  arms text[] NOT NULL,
  concurrencies integer[] NOT NULL,
  cache_states text[] NOT NULL,
  repetitions integer NOT NULL,
  scope text NOT NULL CHECK (scope IN ('full', 'sparse')),
  dataset_id text NOT NULL REFERENCES selene.datasets (id),
  commit_sha text CHECK (commit_sha IS NULL OR selene.full_sha(commit_sha)),
  seed integer,
  optimized_git_flags jsonb NOT NULL DEFAULT '[]'::jsonb,
  cpu_count integer,
  memory_bytes bigint,
  disk_bytes bigint,
  network_bps bigint,
  CHECK (
    (preset = 'research' AND protocol = 'foundation-07')
    OR (preset = 'demonstration' AND protocol IS NULL)
  ),
  CHECK (cardinality(arms) >= 1 AND arms <@ ARRAY['standard_git', 'optimized_git', 'selene']::text[]),
  CHECK (
    preset <> 'research'
    OR (
      cardinality(arms) = 3
      AND arms @> ARRAY['standard_git', 'optimized_git', 'selene']::text[]
      AND arms <@ ARRAY['standard_git', 'optimized_git', 'selene']::text[]
    )
  ),
  CHECK (cardinality(concurrencies) >= 1 AND 1 <= ALL (concurrencies)),
  CHECK (preset <> 'research' OR concurrencies <@ ARRAY[1, 5, 10, 25, 50, 100]::integer[]),
  CHECK (cardinality(cache_states) >= 1 AND cache_states <@ ARRAY['cold', 'warm']::text[]),
  CHECK (repetitions >= 1),
  CHECK (preset <> 'research' OR repetitions >= 5),
  CHECK (jsonb_typeof(optimized_git_flags) = 'array'),
  CHECK ('optimized_git' = ANY (arms) OR optimized_git_flags = '[]'::jsonb),
  CHECK (cpu_count IS NULL OR cpu_count >= 0),
  CHECK (memory_bytes IS NULL OR memory_bytes >= 0),
  CHECK (disk_bytes IS NULL OR disk_bytes >= 0),
  CHECK (network_bps IS NULL OR network_bps >= 0)
);

CREATE TABLE selene.benchmark_runs (
  id text PRIMARY KEY CHECK (selene.valid_id(id)),
  configuration_id text NOT NULL REFERENCES selene.benchmark_configurations (id),
  dataset_id text NOT NULL REFERENCES selene.datasets (id),
  commit_sha text NOT NULL CHECK (selene.full_sha(commit_sha)),
  name text NOT NULL,
  status text NOT NULL CHECK (status IN ('accepted', 'running', 'succeeded', 'failed')),
  preset text NOT NULL CHECK (preset IN ('research', 'demonstration')),
  started_at timestamptz,
  completed_at timestamptz,
  failure_count integer CHECK (failure_count IS NULL OR failure_count >= 0),
  CHECK (status IN ('succeeded', 'failed') OR completed_at IS NULL)
);

CREATE INDEX benchmark_runs_configuration_started_at
  ON selene.benchmark_runs (configuration_id, started_at);

CREATE TABLE selene.operations (
  id text PRIMARY KEY CHECK (selene.valid_id(id)),
  type text NOT NULL CHECK (type IN (
    'repository_sync', 'workspace_provision', 'workspace_destroy', 'benchmark_run'
  )),
  status text NOT NULL CHECK (status IN (
    'accepted', 'running', 'succeeded', 'failed', 'needs_reconciliation'
  )),
  repository_id text REFERENCES selene.repositories (id),
  workspace_id text REFERENCES selene.workspaces (id),
  benchmark_run_id text REFERENCES selene.benchmark_runs (id),
  error_code text,
  error_message text,
  correlation_id text NOT NULL CHECK (length(btrim(correlation_id)) > 0),
  started_at timestamptz,
  finished_at timestamptz,
  CHECK (type <> 'repository_sync' OR repository_id IS NOT NULL),
  CHECK (type NOT IN ('workspace_provision', 'workspace_destroy') OR workspace_id IS NOT NULL),
  CHECK (type <> 'benchmark_run' OR benchmark_run_id IS NOT NULL),
  CHECK (
    status NOT IN ('failed', 'needs_reconciliation')
    OR (error_code IS NOT NULL AND error_message IS NOT NULL)
  ),
  CHECK (status IN ('succeeded', 'failed') OR finished_at IS NULL)
);

CREATE INDEX operations_status_correlation_id
  ON selene.operations (status, correlation_id);

CREATE TABLE selene.operation_events (
  id text PRIMARY KEY CHECK (selene.valid_id(id)),
  correlation_id text NOT NULL CHECK (length(btrim(correlation_id)) > 0),
  repository_id text REFERENCES selene.repositories (id),
  workspace_id text REFERENCES selene.workspaces (id),
  event_type text NOT NULL CHECK (event_type IN (
    'repository_registered',
    'cache_warm_started',
    'cache_warm_completed',
    'cache_warm_failed',
    'workspace_requested',
    'workspace_provision_started',
    'workspace_provision_completed',
    'workspace_provision_failed',
    'workspace_destroyed',
    'cache_lease_acquired',
    'cache_lease_released'
  )),
  occurred_at timestamptz NOT NULL DEFAULT now(),
  duration_ms bigint CHECK (duration_ms IS NULL OR duration_ms >= 0),
  attributes jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(attributes) = 'object')
);

CREATE INDEX operation_events_occurred_at
  ON selene.operation_events (occurred_at);

CREATE INDEX operation_events_repository_occurred_at
  ON selene.operation_events (repository_id, occurred_at);

CREATE INDEX operation_events_workspace_occurred_at
  ON selene.operation_events (workspace_id, occurred_at);

CREATE INDEX operation_events_correlation_occurred_at
  ON selene.operation_events (correlation_id, occurred_at);

CREATE TABLE selene.benchmark_trials (
  id text PRIMARY KEY CHECK (selene.valid_id(id)),
  run_id text NOT NULL REFERENCES selene.benchmark_runs (id),
  arm text NOT NULL CHECK (arm IN ('standard_git', 'optimized_git', 'selene')),
  cache_state text NOT NULL CHECK (cache_state IN ('cold', 'warm')),
  mirror_state text NOT NULL CHECK (
    (arm = 'selene' AND mirror_state IN ('cold', 'warm'))
    OR (arm <> 'selene' AND mirror_state = 'not_applicable')
  ),
  page_cache_state text NOT NULL CHECK (page_cache_state IN ('dropped', 'not_dropped', 'unknown')),
  concurrency integer NOT NULL CHECK (concurrency >= 1),
  repetition integer NOT NULL CHECK (repetition >= 1),
  status text NOT NULL CHECK (status IN ('succeeded', 'failed')),
  workers_artifact text NOT NULL CHECK (workers_artifact = 'workers.jsonl'),
  worker_count integer CHECK (worker_count IS NULL OR worker_count >= 0),
  success_count integer CHECK (success_count IS NULL OR success_count >= 0),
  failure_count integer CHECK (failure_count IS NULL OR failure_count >= 0),
  started_at timestamptz,
  completed_at timestamptz,
  error_code text,
  provisioning_latency_ms bigint,
  provisioning_latency_ms_state text NOT NULL,
  provisioning_latency_ms_source text,
  average_checkout_time_ms bigint,
  average_checkout_time_ms_state text NOT NULL,
  average_checkout_time_ms_source text,
  upstream_bytes_sent bigint,
  upstream_bytes_sent_state text NOT NULL,
  upstream_bytes_sent_source text,
  upstream_bytes_received bigint,
  upstream_bytes_received_state text NOT NULL,
  upstream_bytes_received_source text,
  cpu_percent numeric,
  cpu_percent_state text NOT NULL,
  cpu_percent_source text,
  memory_bytes bigint,
  memory_bytes_state text NOT NULL,
  memory_bytes_source text,
  block_read_bytes bigint,
  block_read_bytes_state text NOT NULL,
  block_read_bytes_source text,
  block_write_bytes bigint,
  block_write_bytes_state text NOT NULL,
  block_write_bytes_source text,
  origin_fetched_objects bigint,
  origin_fetched_objects_state text NOT NULL,
  origin_fetched_objects_source text,
  locally_reused_objects bigint,
  locally_reused_objects_state text NOT NULL,
  locally_reused_objects_source text,
  cache_hit_rate numeric,
  cache_hit_rate_state text NOT NULL,
  cache_hit_rate_source text,
  CHECK (selene.measure_int_ok(provisioning_latency_ms, provisioning_latency_ms_state, provisioning_latency_ms_source)),
  CHECK (selene.measure_int_ok(upstream_bytes_sent, upstream_bytes_sent_state, upstream_bytes_sent_source)),
  CHECK (selene.measure_int_ok(upstream_bytes_received, upstream_bytes_received_state, upstream_bytes_received_source)),
  CHECK (selene.measure_num_ok(cpu_percent, cpu_percent_state, cpu_percent_source)),
  CHECK (selene.measure_int_ok(memory_bytes, memory_bytes_state, memory_bytes_source)),
  CHECK (selene.measure_int_ok(block_read_bytes, block_read_bytes_state, block_read_bytes_source)),
  CHECK (selene.measure_int_ok(block_write_bytes, block_write_bytes_state, block_write_bytes_source)),
  CHECK (selene.measure_int_ok(origin_fetched_objects, origin_fetched_objects_state, origin_fetched_objects_source)),
  CHECK (selene.measure_int_ok(locally_reused_objects, locally_reused_objects_state, locally_reused_objects_source)),
  CHECK (
    average_checkout_time_ms IS NULL
    AND average_checkout_time_ms_state = 'unavailable'
    AND average_checkout_time_ms_source IS NULL
  ),
  CHECK (
    cache_hit_rate IS NULL
    AND cache_hit_rate_state IN ('unavailable', 'not_applicable')
    AND cache_hit_rate_source IS NULL
  ),
  UNIQUE (run_id, arm, cache_state, concurrency, repetition)
);

CREATE FUNCTION selene.reject_event_mutation() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
  RAISE EXCEPTION 'operation_events is append-only' USING ERRCODE = '55000';
END;
$$;

CREATE TRIGGER operation_events_append_only
  BEFORE UPDATE OR DELETE ON selene.operation_events
  FOR EACH ROW
  EXECUTE FUNCTION selene.reject_event_mutation();

CREATE FUNCTION selene.reject_failed_lease_row() RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
  ws_status text;
  pending boolean;
  released timestamptz;
  workspace text;
BEGIN
  -- Deferred constraint triggers keep NEW from the statement that queued them.
  -- Re-read the lease so a later update in the same transaction is visible at commit.
  SELECT cleanup_pending, released_at, workspace_id
    INTO pending, released, workspace
  FROM selene.cache_leases
  WHERE id = NEW.id;
  IF NOT FOUND OR released IS NOT NULL THEN
    RETURN NEW;
  END IF;
  SELECT status INTO ws_status FROM selene.workspaces WHERE id = workspace;
  IF ws_status = 'failed' AND NOT pending THEN
    RAISE EXCEPTION 'unreleased lease on a failed workspace requires cleanup_pending'
      USING ERRCODE = '23514';
  END IF;
  IF ws_status = 'destroying' AND NOT pending THEN
    RAISE EXCEPTION 'unreleased lease on a destroying workspace requires cleanup_pending'
      USING ERRCODE = '23514';
  END IF;
  RETURN NEW;
END;
$$;

CREATE FUNCTION selene.reject_failed_workspace_row() RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
  bad boolean;
  ws_status text;
BEGIN
  SELECT status INTO ws_status FROM selene.workspaces WHERE id = NEW.id;
  IF NOT FOUND OR ws_status IS NULL OR ws_status NOT IN ('failed', 'destroying') THEN
    RETURN NEW;
  END IF;
  SELECT EXISTS (
    SELECT 1
    FROM selene.cache_leases
    WHERE workspace_id = NEW.id
      AND released_at IS NULL
      AND cleanup_pending = false
  ) INTO bad;
  IF bad AND ws_status = 'failed' THEN
    RAISE EXCEPTION 'unreleased lease on a failed workspace requires cleanup_pending'
      USING ERRCODE = '23514';
  END IF;
  IF bad AND ws_status = 'destroying' THEN
    RAISE EXCEPTION 'unreleased lease on a destroying workspace requires cleanup_pending'
      USING ERRCODE = '23514';
  END IF;
  RETURN NEW;
END;
$$;

CREATE CONSTRAINT TRIGGER cache_leases_failed_workspace_cleanup
  AFTER INSERT OR UPDATE ON selene.cache_leases
  DEFERRABLE INITIALLY DEFERRED
  FOR EACH ROW
  EXECUTE FUNCTION selene.reject_failed_lease_row();

CREATE CONSTRAINT TRIGGER workspaces_failed_workspace_cleanup
  AFTER INSERT OR UPDATE ON selene.workspaces
  DEFERRABLE INITIALLY DEFERRED
  FOR EACH ROW
  EXECUTE FUNCTION selene.reject_failed_workspace_row();

CREATE FUNCTION selene.assert_lease_count(repo text) RETURNS void
LANGUAGE plpgsql
AS $$
DECLARE
  actual integer;
  recorded integer;
BEGIN
  SELECT count(*)::integer INTO actual
  FROM selene.cache_leases
  WHERE repository_id = repo AND released_at IS NULL;
  SELECT lease_count INTO recorded
  FROM selene.cache_entries
  WHERE repository_id = repo;
  IF NOT FOUND THEN
    IF actual <> 0 THEN
      RAISE EXCEPTION 'lease_count does not match unreleased leases' USING ERRCODE = '23514';
    END IF;
    RETURN;
  END IF;
  IF recorded IS DISTINCT FROM actual THEN
    RAISE EXCEPTION 'lease_count does not match unreleased leases' USING ERRCODE = '23514';
  END IF;
END;
$$;

CREATE FUNCTION selene.reject_lease_count_mismatch() RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
  repo text;
BEGIN
  IF TG_OP = 'DELETE' THEN
    repo := OLD.repository_id;
  ELSE
    repo := NEW.repository_id;
  END IF;
  IF TG_OP = 'UPDATE' AND TG_TABLE_NAME = 'cache_leases' AND OLD.repository_id IS DISTINCT FROM NEW.repository_id THEN
    PERFORM selene.assert_lease_count(OLD.repository_id);
  END IF;
  PERFORM selene.assert_lease_count(repo);
  RETURN NULL;
END;
$$;

CREATE CONSTRAINT TRIGGER cache_entries_lease_count
  AFTER INSERT OR UPDATE OR DELETE ON selene.cache_entries
  DEFERRABLE INITIALLY DEFERRED
  FOR EACH ROW
  EXECUTE FUNCTION selene.reject_lease_count_mismatch();

CREATE CONSTRAINT TRIGGER cache_leases_lease_count
  AFTER INSERT OR UPDATE OR DELETE ON selene.cache_leases
  DEFERRABLE INITIALLY DEFERRED
  FOR EACH ROW
  EXECUTE FUNCTION selene.reject_lease_count_mismatch();

CREATE VIEW selene.repositories_public AS
  SELECT
    id,
    name,
    remote_url,
    provider,
    default_branch,
    status,
    cached_commit,
    created_at,
    updated_at,
    last_synced_at
  FROM selene.repositories;

CREATE VIEW selene.workspaces_public AS
  SELECT
    id,
    name,
    repository_id,
    base_commit,
    branch_name,
    status,
    agent_label,
    node_id,
    created_at,
    ready_at,
    destroyed_at,
    error_code,
    error_message
  FROM selene.workspaces;

COMMIT;
