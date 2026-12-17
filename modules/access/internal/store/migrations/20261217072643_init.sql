-- +goose Up
-- Add new schema named "access"
CREATE SCHEMA "access";
-- create "users" table
CREATE TABLE "access"."users" ("id" text NOT NULL, "issuer" text NOT NULL, "external_id" text NOT NULL, "name" text NOT NULL, "email" text NOT NULL, "created_at" timestamptz NOT NULL DEFAULT now(), PRIMARY KEY ("id"), CONSTRAINT "users_issuer_external_id_key" UNIQUE ("issuer", "external_id"));
-- create "workspaces" table
CREATE TABLE "access"."workspaces" ("id" text NOT NULL, "name" text NOT NULL, "created_at" timestamptz NOT NULL DEFAULT now(), PRIMARY KEY ("id"));
-- create "members" table
CREATE TABLE "access"."members" ("tenant" text NOT NULL, "subject" text NOT NULL, "role" text NOT NULL, "created_at" timestamptz NOT NULL DEFAULT now(), PRIMARY KEY ("tenant", "subject"), CONSTRAINT "members_subject_fkey" FOREIGN KEY ("subject") REFERENCES "access"."users" ("id") ON UPDATE NO ACTION ON DELETE CASCADE, CONSTRAINT "members_tenant_fkey" FOREIGN KEY ("tenant") REFERENCES "access"."workspaces" ("id") ON UPDATE NO ACTION ON DELETE CASCADE);
-- create index "members_subject_idx" to table: "members"
CREATE INDEX "members_subject_idx" ON "access"."members" ("subject", "created_at");
-- create "sessions" table
CREATE TABLE "access"."sessions" ("hash" bytea NOT NULL, "tenant" text NOT NULL, "subject" text NOT NULL, "expires_at" timestamptz NOT NULL, PRIMARY KEY ("hash"), CONSTRAINT "sessions_tenant_subject_fkey" FOREIGN KEY ("tenant", "subject") REFERENCES "access"."members" ("tenant", "subject") ON UPDATE NO ACTION ON DELETE CASCADE);
-- create index "sessions_expires_idx" to table: "sessions"
CREATE INDEX "sessions_expires_idx" ON "access"."sessions" ("expires_at");

-- +goose Down
-- reverse: create index "sessions_expires_idx" to table: "sessions"
DROP INDEX "access"."sessions_expires_idx";
-- reverse: create "sessions" table
DROP TABLE "access"."sessions";
-- reverse: create index "members_subject_idx" to table: "members"
DROP INDEX "access"."members_subject_idx";
-- reverse: create "members" table
DROP TABLE "access"."members";
-- reverse: create "workspaces" table
DROP TABLE "access"."workspaces";
-- reverse: create "users" table
DROP TABLE "access"."users";
-- reverse: Add new schema named "access"
DROP SCHEMA "access" CASCADE;
