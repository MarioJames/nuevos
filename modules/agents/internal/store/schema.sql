CREATE SCHEMA agents;

CREATE TABLE agents.agents (
  tenant text NOT NULL,
  id text NOT NULL,
  created_by text NOT NULL, -- empty: a backend
  name text NOT NULL,
  color text NOT NULL,
  description text NOT NULL DEFAULT '',
  instructions text NOT NULL DEFAULT '',
  model text NOT NULL DEFAULT '',
  toolsets text[] NOT NULL DEFAULT '{}',
  questions text[] NOT NULL DEFAULT '{}',
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  plugins text[],
  collections text[], -- NULL: every knowledge base; an array: only these
  external jsonb, -- how it runs on a person's computer; NULL: on nuevos
  PRIMARY KEY (tenant, id)
);
