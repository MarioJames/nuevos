CREATE SCHEMA chat;

CREATE TABLE chat.conversations (
  tenant text NOT NULL,
  id text NOT NULL,
  created_by text NOT NULL, -- empty: a backend
  agent text NOT NULL,
  title text NOT NULL,
  run_id text NOT NULL, -- the version that is shown
  active_at timestamptz NOT NULL DEFAULT now(),
  created_at timestamptz NOT NULL DEFAULT now(),
  pinned_at timestamptz, -- NULL: not pinned
  auto_title boolean NOT NULL DEFAULT true, -- false once the person renamed it
  first_message text NOT NULL DEFAULT '', -- the first 2000 characters, for the generated title
  PRIMARY KEY (tenant, id)
);

CREATE INDEX conversations_list_idx ON chat.conversations (tenant, created_by, pinned_at DESC NULLS LAST, active_at DESC);

CREATE TABLE chat.versions (
  tenant text NOT NULL,
  conversation_id text NOT NULL,
  run_id text NOT NULL UNIQUE,
  status text NOT NULL DEFAULT 'running',
  seq bigint NOT NULL DEFAULT 0,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant, conversation_id, run_id),
  FOREIGN KEY (tenant, conversation_id) REFERENCES chat.conversations (tenant, id) ON DELETE CASCADE
);
