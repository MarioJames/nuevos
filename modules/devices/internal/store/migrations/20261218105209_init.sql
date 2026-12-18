-- +goose Up
-- Add new schema named "devices"
CREATE SCHEMA "devices";
-- create "calls" table
CREATE TABLE "devices"."calls" ("tenant" text NOT NULL, "id" text NOT NULL, "device_id" text NOT NULL, "run_id" text NOT NULL, "call_id" text NOT NULL, "subject" text NOT NULL, "kind" text NOT NULL, "input" jsonb NOT NULL, "deadline" timestamptz NOT NULL, "output" text NOT NULL DEFAULT '', "error" text NOT NULL DEFAULT '', "done_at" timestamptz NULL, "created_at" timestamptz NOT NULL DEFAULT now(), PRIMARY KEY ("id"));
-- create index "calls_device_idx" to table: "calls"
CREATE INDEX "calls_device_idx" ON "devices"."calls" ("device_id") WHERE (done_at IS NULL);
-- create "devices" table
CREATE TABLE "devices"."devices" ("tenant" text NOT NULL, "id" text NOT NULL, "subject" text NOT NULL, "name" text NOT NULL, "os" text NOT NULL DEFAULT '', "arch" text NOT NULL DEFAULT '', "token_hash" bytea NOT NULL, "created_at" timestamptz NOT NULL DEFAULT now(), "seen_at" timestamptz NULL, PRIMARY KEY ("tenant", "id"), CONSTRAINT "devices_token_hash_key" UNIQUE ("token_hash"));
-- create "pairings" table
CREATE TABLE "devices"."pairings" ("code_hash" bytea NOT NULL, "tenant" text NOT NULL, "subject" text NOT NULL, "expires_at" timestamptz NOT NULL, PRIMARY KEY ("code_hash"));

-- +goose Down
-- reverse: create "pairings" table
DROP TABLE "devices"."pairings";
-- reverse: create "devices" table
DROP TABLE "devices"."devices";
-- reverse: create index "calls_device_idx" to table: "calls"
DROP INDEX "devices"."calls_device_idx";
-- reverse: create "calls" table
DROP TABLE "devices"."calls";
-- reverse: Add new schema named "devices"
DROP SCHEMA "devices" CASCADE;
