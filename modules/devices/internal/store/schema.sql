CREATE SCHEMA devices;

CREATE TABLE devices.devices (
  tenant text NOT NULL,
  id text NOT NULL,
  subject text NOT NULL,
  name text NOT NULL,
  os text NOT NULL DEFAULT '',
  arch text NOT NULL DEFAULT '',
  token_hash bytea NOT NULL UNIQUE,
  created_at timestamptz NOT NULL DEFAULT now(),
  seen_at timestamptz,
  PRIMARY KEY (tenant, id)
);

CREATE TABLE devices.pairings (
  code_hash bytea PRIMARY KEY,
  tenant text NOT NULL,
  subject text NOT NULL,
  expires_at timestamptz NOT NULL
);

CREATE TABLE devices.calls (
  tenant text NOT NULL,
  id text NOT NULL PRIMARY KEY, -- run id + ":" + call id
  device_id text NOT NULL,
  run_id text NOT NULL,
  call_id text NOT NULL,
  subject text NOT NULL,
  kind text NOT NULL,
  input jsonb NOT NULL,
  deadline timestamptz NOT NULL,
  output text NOT NULL DEFAULT '',
  error text NOT NULL DEFAULT '',
  done_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  cancelled_at timestamptz
);

CREATE INDEX calls_device_idx ON devices.calls (device_id) WHERE done_at IS NULL;

CREATE TABLE devices.agent_events (
  tenant text NOT NULL,
  call_id text NOT NULL,
  seq bigint NOT NULL,
  type text NOT NULL,
  data jsonb NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant, call_id, seq)
);

CREATE TABLE devices.agent_decisions (
  tenant text NOT NULL,
  call_id text NOT NULL,
  request text NOT NULL,
  allow boolean NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant, call_id, request)
);
