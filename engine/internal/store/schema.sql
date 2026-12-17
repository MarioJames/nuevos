CREATE SCHEMA runs;
-- Desired schema. Edit this file, then run scripts/migrate-diff.sh store <name>.

CREATE TABLE runs.runs (
  id text PRIMARY KEY,
  tenant text NOT NULL,
  subject text NOT NULL,
  status text NOT NULL,
  config json NOT NULL,
  input_tokens bigint NOT NULL DEFAULT 0,
  cached_tokens bigint NOT NULL DEFAULT 0,
  output_tokens bigint NOT NULL DEFAULT 0,
  created_at timestamptz NOT NULL DEFAULT now(),
  -- Writers compare last_seq and lease_owner before they append, so a writer
  -- with a stale view or a lost lease changes nothing.
  last_seq bigint NOT NULL DEFAULT 0,
  lease_owner text,
  lease_until timestamptz,
  cancel_requested boolean NOT NULL DEFAULT false,
  -- Rows in runs.inbox. Kept here so that ending a run and adding a message
  -- compete for the same row, and no message is left behind.
  queued integer NOT NULL DEFAULT 0
);

CREATE INDEX runs_lease_idx ON runs.runs (lease_until) WHERE status = 'running';
CREATE INDEX runs_cancel_idx ON runs.runs (lease_owner) WHERE cancel_requested;

-- Append-only.
-- data is json, not jsonb: jsonb rejects NUL escapes, which tool output may contain.
CREATE TABLE runs.events (
  run_id text NOT NULL REFERENCES runs.runs (id) ON DELETE CASCADE,
  seq bigint NOT NULL,
  type text NOT NULL,
  data json NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (run_id, seq)
);

-- Messages that arrive while the run works. The loop takes them before the next
-- model call.
CREATE TABLE runs.inbox (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  run_id text NOT NULL REFERENCES runs.runs (id) ON DELETE CASCADE,
  data json NOT NULL
);

CREATE INDEX inbox_run_id_idx ON runs.inbox (run_id);

CREATE TABLE runs.files (
  id text PRIMARY KEY,
  tenant text NOT NULL,
  subject text NOT NULL,
  name text NOT NULL,
  type text NOT NULL,
  data bytea NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX files_created_at_idx ON runs.files (created_at);

-- A run that begins with the history of another one shares its files.
CREATE TABLE runs.run_files (
  run_id text NOT NULL REFERENCES runs.runs (id) ON DELETE CASCADE,
  file_id text NOT NULL REFERENCES runs.files (id) ON DELETE CASCADE,
  PRIMARY KEY (run_id, file_id)
);

CREATE INDEX run_files_file_id_idx ON runs.run_files (file_id);
