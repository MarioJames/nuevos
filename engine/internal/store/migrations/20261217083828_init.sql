-- +goose Up
-- Add new schema named "runs"
CREATE SCHEMA "runs";
-- create "runs" table
CREATE TABLE "runs"."runs" ("id" text NOT NULL, "tenant" text NOT NULL, "subject" text NOT NULL, "status" text NOT NULL, "config" json NOT NULL, "input_tokens" bigint NOT NULL DEFAULT 0, "cached_tokens" bigint NOT NULL DEFAULT 0, "output_tokens" bigint NOT NULL DEFAULT 0, "created_at" timestamptz NOT NULL DEFAULT now(), "last_seq" bigint NOT NULL DEFAULT 0, "lease_owner" text NULL, "lease_until" timestamptz NULL, "cancel_requested" boolean NOT NULL DEFAULT false, "queued" integer NOT NULL DEFAULT 0, PRIMARY KEY ("id"));
-- create index "runs_cancel_idx" to table: "runs"
CREATE INDEX "runs_cancel_idx" ON "runs"."runs" ("lease_owner") WHERE cancel_requested;
-- create index "runs_lease_idx" to table: "runs"
CREATE INDEX "runs_lease_idx" ON "runs"."runs" ("lease_until") WHERE (status = 'running'::text);
-- create "events" table
CREATE TABLE "runs"."events" ("run_id" text NOT NULL, "seq" bigint NOT NULL, "type" text NOT NULL, "data" json NOT NULL, "created_at" timestamptz NOT NULL DEFAULT now(), PRIMARY KEY ("run_id", "seq"), CONSTRAINT "events_run_id_fkey" FOREIGN KEY ("run_id") REFERENCES "runs"."runs" ("id") ON UPDATE NO ACTION ON DELETE CASCADE);
-- create "inbox" table
CREATE TABLE "runs"."inbox" ("id" bigint NOT NULL GENERATED ALWAYS AS IDENTITY, "run_id" text NOT NULL, "data" json NOT NULL, PRIMARY KEY ("id"), CONSTRAINT "inbox_run_id_fkey" FOREIGN KEY ("run_id") REFERENCES "runs"."runs" ("id") ON UPDATE NO ACTION ON DELETE CASCADE);
-- create index "inbox_run_id_idx" to table: "inbox"
CREATE INDEX "inbox_run_id_idx" ON "runs"."inbox" ("run_id");
-- create "files" table
CREATE TABLE "runs"."files" ("id" text NOT NULL, "tenant" text NOT NULL, "subject" text NOT NULL, "name" text NOT NULL, "type" text NOT NULL, "data" bytea NOT NULL, "created_at" timestamptz NOT NULL DEFAULT now(), PRIMARY KEY ("id"));
-- create index "files_created_at_idx" to table: "files"
CREATE INDEX "files_created_at_idx" ON "runs"."files" ("created_at");
-- create "run_files" table
CREATE TABLE "runs"."run_files" ("run_id" text NOT NULL, "file_id" text NOT NULL, PRIMARY KEY ("run_id", "file_id"), CONSTRAINT "run_files_file_id_fkey" FOREIGN KEY ("file_id") REFERENCES "runs"."files" ("id") ON UPDATE NO ACTION ON DELETE CASCADE, CONSTRAINT "run_files_run_id_fkey" FOREIGN KEY ("run_id") REFERENCES "runs"."runs" ("id") ON UPDATE NO ACTION ON DELETE CASCADE);
-- create index "run_files_file_id_idx" to table: "run_files"
CREATE INDEX "run_files_file_id_idx" ON "runs"."run_files" ("file_id");

-- +goose Down
-- reverse: create index "run_files_file_id_idx" to table: "run_files"
DROP INDEX "runs"."run_files_file_id_idx";
-- reverse: create "run_files" table
DROP TABLE "runs"."run_files";
-- reverse: create index "files_created_at_idx" to table: "files"
DROP INDEX "runs"."files_created_at_idx";
-- reverse: create "files" table
DROP TABLE "runs"."files";
-- reverse: create index "inbox_run_id_idx" to table: "inbox"
DROP INDEX "runs"."inbox_run_id_idx";
-- reverse: create "inbox" table
DROP TABLE "runs"."inbox";
-- reverse: create "events" table
DROP TABLE "runs"."events";
-- reverse: create index "runs_lease_idx" to table: "runs"
DROP INDEX "runs"."runs_lease_idx";
-- reverse: create index "runs_cancel_idx" to table: "runs"
DROP INDEX "runs"."runs_cancel_idx";
-- reverse: create "runs" table
DROP TABLE "runs"."runs";
-- reverse: Add new schema named "runs"
DROP SCHEMA "runs" CASCADE;
