CREATE EXTENSION IF NOT EXISTS vector SCHEMA public;
CREATE SCHEMA knowledge;

CREATE TABLE knowledge.documents (
  tenant text NOT NULL,
  id text NOT NULL,
  collection text NOT NULL,
  title text NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant, id)
);

CREATE INDEX documents_collection_idx ON knowledge.documents (tenant, collection);

CREATE TABLE knowledge.chunks (
  tenant text NOT NULL,
  document_id text NOT NULL,
  idx integer NOT NULL,
  text text NOT NULL,
  embedding public.vector(1024) NOT NULL,
  PRIMARY KEY (tenant, document_id, idx),
  FOREIGN KEY (tenant, document_id) REFERENCES knowledge.documents (tenant, id) ON DELETE CASCADE
);

CREATE TABLE knowledge.files (
  tenant text NOT NULL,
  id text NOT NULL,
  collection text NOT NULL,
  title text NOT NULL,
  content_type text NOT NULL,
  created_by text NOT NULL, -- empty: a backend
  content bytea NOT NULL,
  -- Grows with every upload. A worker that finishes an older version must not publish it.
  version bigint NOT NULL,
  status text NOT NULL, -- processing, ready, failed
  error text,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant, id)
);

CREATE INDEX files_updated_idx ON knowledge.files (tenant, updated_at DESC, id);

CREATE TABLE knowledge.collections (
  tenant text NOT NULL,
  id text NOT NULL,
  name text NOT NULL,
  description text NOT NULL DEFAULT '',
  created_by text NOT NULL, -- empty: a backend or nobody
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant, id)
);
