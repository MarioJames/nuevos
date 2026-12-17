-- +goose Up
-- Add new schema named "plugins"
CREATE SCHEMA "plugins";
-- create "connections" table
CREATE TABLE "plugins"."connections" ("tenant" text NOT NULL, "plugin" text NOT NULL, "server" text NOT NULL, "subject" text NOT NULL, "status" text NOT NULL, "error" text NOT NULL DEFAULT '', "tools" jsonb NOT NULL DEFAULT '[]', "checked_at" timestamptz NOT NULL DEFAULT now(), PRIMARY KEY ("tenant", "plugin", "server", "subject"));
-- create "plugins" table
CREATE TABLE "plugins"."plugins" ("tenant" text NOT NULL, "name" text NOT NULL, "source" text NOT NULL, "contents" jsonb NOT NULL, "enabled" boolean NOT NULL DEFAULT true, "allowed" jsonb NULL, "installed_by" text NOT NULL, "created_at" timestamptz NOT NULL DEFAULT now(), "updated_at" timestamptz NOT NULL DEFAULT now(), PRIMARY KEY ("tenant", "name"));
-- create "files" table
CREATE TABLE "plugins"."files" ("tenant" text NOT NULL, "plugin" text NOT NULL, "path" text NOT NULL, "data" bytea NOT NULL, PRIMARY KEY ("tenant", "plugin", "path"), CONSTRAINT "files_tenant_plugin_fkey" FOREIGN KEY ("tenant", "plugin") REFERENCES "plugins"."plugins" ("tenant", "name") ON UPDATE NO ACTION ON DELETE CASCADE);

-- +goose Down
-- reverse: create "files" table
DROP TABLE "plugins"."files";
-- reverse: create "plugins" table
DROP TABLE "plugins"."plugins";
-- reverse: create "connections" table
DROP TABLE "plugins"."connections";
-- reverse: Add new schema named "plugins"
DROP SCHEMA "plugins" CASCADE;
