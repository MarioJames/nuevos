CREATE SCHEMA usage;

CREATE TABLE usage.runs (
  tenant text NOT NULL,
  run_id text NOT NULL,
  seq bigint NOT NULL,
  input_tokens bigint NOT NULL,
  cached_tokens bigint NOT NULL,
  output_tokens bigint NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant, run_id)
);

CREATE INDEX runs_updated_at_idx ON usage.runs (updated_at);

CREATE TABLE usage.days (
  tenant text NOT NULL,
  day date NOT NULL,
  subject text NOT NULL, -- empty: a backend
  model text NOT NULL,
  agent text NOT NULL,
  runs bigint NOT NULL,
  input_tokens bigint NOT NULL,
  cached_tokens bigint NOT NULL,
  output_tokens bigint NOT NULL,
  PRIMARY KEY (tenant, day, subject, model, agent)
);
