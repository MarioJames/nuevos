CREATE SCHEMA access;

CREATE TABLE access.users (
  id text PRIMARY KEY,
  -- Who vouches for the person, and the name they have there.
  issuer text NOT NULL,
  external_id text NOT NULL,
  name text NOT NULL,
  email text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (issuer, external_id)
);

-- A workspace is the tenant of everything in it. A deployment has one
-- company workspace: the oldest row. Older personal workspaces stay.
CREATE TABLE access.workspaces (
  id text PRIMARY KEY,
  name text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE access.members (
  tenant text NOT NULL REFERENCES access.workspaces (id) ON DELETE CASCADE,
  subject text NOT NULL REFERENCES access.users (id) ON DELETE CASCADE,
  role text NOT NULL, -- kept for the record; rights come from the owners setting
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant, subject)
);

CREATE INDEX members_subject_idx ON access.members (subject, created_at);

-- Only the hash of the cookie is kept: a copy of the table lets nobody in.
CREATE TABLE access.sessions (
  hash bytea PRIMARY KEY,
  tenant text NOT NULL,
  subject text NOT NULL,
  expires_at timestamptz NOT NULL,
  FOREIGN KEY (tenant, subject) REFERENCES access.members (tenant, subject) ON DELETE CASCADE
);

CREATE INDEX sessions_expires_idx ON access.sessions (expires_at);
