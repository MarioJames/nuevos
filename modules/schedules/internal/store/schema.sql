CREATE SCHEMA schedules;

CREATE TABLE schedules.tasks (
  tenant text NOT NULL,
  id text NOT NULL,
  created_by text NOT NULL, -- empty: a backend
  name text NOT NULL,
  cron text NOT NULL,
  timezone text NOT NULL,
  request json NOT NULL, -- not jsonb, which refuses NUL escapes
  identity json NOT NULL,
  active boolean NOT NULL,
  paused_reason text NOT NULL DEFAULT '',
  next_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant, id)
);

CREATE INDEX tasks_next_at_idx ON schedules.tasks (next_at) WHERE active;

CREATE TABLE schedules.starts (
  tenant text NOT NULL,
  task_id text NOT NULL,
  at timestamptz NOT NULL,
  run_id text NOT NULL DEFAULT '',
  error text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(),
  seq bigint NOT NULL DEFAULT 0, -- newest runs.status fact applied to this start
  PRIMARY KEY (tenant, task_id, at),
  FOREIGN KEY (tenant, task_id) REFERENCES schedules.tasks (tenant, id) ON DELETE CASCADE
);

CREATE INDEX starts_run_idx ON schedules.starts (tenant, run_id);
