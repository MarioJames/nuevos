CREATE SCHEMA notices;

CREATE TABLE notices.notices (
  tenant text NOT NULL,
  subject text NOT NULL, -- empty: a backend
  key text NOT NULL,
  kind text NOT NULL, -- waiting, done or failed
  title text NOT NULL,
  href text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  read_at timestamptz,
  PRIMARY KEY (tenant, subject, key)
);
