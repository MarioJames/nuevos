-- +goose Up
-- Add new schema named "agents"
CREATE SCHEMA "agents";
-- create "agents" table
CREATE TABLE "agents"."agents" ("tenant" text NOT NULL, "id" text NOT NULL, "created_by" text NOT NULL, "name" text NOT NULL, "color" text NOT NULL, "description" text NOT NULL DEFAULT '', "instructions" text NOT NULL DEFAULT '', "model" text NOT NULL DEFAULT '', "toolsets" text[] NOT NULL DEFAULT '{}', "questions" text[] NOT NULL DEFAULT '{}', "created_at" timestamptz NOT NULL DEFAULT now(), "updated_at" timestamptz NOT NULL DEFAULT now(), "plugins" text[] NULL, PRIMARY KEY ("tenant", "id"));

-- +goose Down
-- reverse: create "agents" table
DROP TABLE "agents"."agents";
-- reverse: Add new schema named "agents"
DROP SCHEMA "agents" CASCADE;
