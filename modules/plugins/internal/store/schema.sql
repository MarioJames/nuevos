CREATE SCHEMA plugins;

CREATE TABLE plugins.plugins (
  tenant text NOT NULL,
  name text NOT NULL,
  source text NOT NULL, -- the address it came from, empty for an uploaded file
  contents jsonb NOT NULL, -- pack.Plugin
  enabled boolean NOT NULL DEFAULT true,
  allowed jsonb, -- what its app may do, once a person has agreed
  installed_by text NOT NULL, -- empty: a backend
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant, name)
);

CREATE TABLE plugins.files (
  tenant text NOT NULL,
  plugin text NOT NULL,
  path text NOT NULL,
  data bytea NOT NULL,
  PRIMARY KEY (tenant, plugin, path),
  FOREIGN KEY (tenant, plugin) REFERENCES plugins.plugins (tenant, name) ON DELETE CASCADE
);

-- The connection of one person to a server of a plugin. The plugin can be one of
-- the company, which is not in the table above.
CREATE TABLE plugins.connections (
  tenant text NOT NULL,
  plugin text NOT NULL,
  server text NOT NULL,
  subject text NOT NULL, -- empty: a backend
  status text NOT NULL,
  error text NOT NULL DEFAULT '',
  tools jsonb NOT NULL DEFAULT '[]', -- []mcp.Tool
  checked_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant, plugin, server, subject)
);

-- Persisted enable/disable toggle overrides for first-party builtin plugins
-- shipped under the repository's top-level plugins/ directory.
CREATE TABLE plugins.builtin_states (
  tenant text NOT NULL,
  name text NOT NULL,
  enabled boolean NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant, name)
);
