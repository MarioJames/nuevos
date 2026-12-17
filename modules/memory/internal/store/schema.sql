CREATE SCHEMA memory;

CREATE TABLE memory.memories (
  tenant text NOT NULL,
  id text NOT NULL,
  subject text NOT NULL,
  text text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant, id)
);

CREATE INDEX memories_subject_idx ON memory.memories (tenant, subject, created_at DESC, id DESC);

CREATE TABLE memory.people (
  tenant text NOT NULL,
  subject text NOT NULL,
  off boolean NOT NULL DEFAULT false,
  PRIMARY KEY (tenant, subject)
);
