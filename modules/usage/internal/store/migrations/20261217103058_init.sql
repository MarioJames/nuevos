-- +goose Up
-- Add new schema named "usage"
CREATE SCHEMA "usage";
-- create "days" table
CREATE TABLE "usage"."days" ("tenant" text NOT NULL, "day" date NOT NULL, "subject" text NOT NULL, "model" text NOT NULL, "agent" text NOT NULL, "runs" bigint NOT NULL, "input_tokens" bigint NOT NULL, "cached_tokens" bigint NOT NULL, "output_tokens" bigint NOT NULL, PRIMARY KEY ("tenant", "day", "subject", "model", "agent"));
-- create "runs" table
CREATE TABLE "usage"."runs" ("tenant" text NOT NULL, "run_id" text NOT NULL, "seq" bigint NOT NULL, "input_tokens" bigint NOT NULL, "cached_tokens" bigint NOT NULL, "output_tokens" bigint NOT NULL, "updated_at" timestamptz NOT NULL DEFAULT now(), PRIMARY KEY ("tenant", "run_id"));
-- create index "runs_updated_at_idx" to table: "runs"
CREATE INDEX "runs_updated_at_idx" ON "usage"."runs" ("updated_at");

-- +goose Down
-- reverse: create index "runs_updated_at_idx" to table: "runs"
DROP INDEX "usage"."runs_updated_at_idx";
-- reverse: create "runs" table
DROP TABLE "usage"."runs";
-- reverse: create "days" table
DROP TABLE "usage"."days";
-- reverse: Add new schema named "usage"
DROP SCHEMA "usage" CASCADE;
