-- +goose Up
-- Add new schema named "memory"
CREATE SCHEMA "memory";
-- create "memories" table
CREATE TABLE "memory"."memories" ("tenant" text NOT NULL, "id" text NOT NULL, "subject" text NOT NULL, "text" text NOT NULL, "created_at" timestamptz NOT NULL DEFAULT now(), "updated_at" timestamptz NOT NULL DEFAULT now(), PRIMARY KEY ("tenant", "id"));
-- create index "memories_subject_idx" to table: "memories"
CREATE INDEX "memories_subject_idx" ON "memory"."memories" ("tenant", "subject", "created_at" DESC, "id" DESC);
-- create "people" table
CREATE TABLE "memory"."people" ("tenant" text NOT NULL, "subject" text NOT NULL, "off" boolean NOT NULL DEFAULT false, PRIMARY KEY ("tenant", "subject"));

-- +goose Down
-- reverse: create "people" table
DROP TABLE "memory"."people";
-- reverse: create index "memories_subject_idx" to table: "memories"
DROP INDEX "memory"."memories_subject_idx";
-- reverse: create "memories" table
DROP TABLE "memory"."memories";
-- reverse: Add new schema named "memory"
DROP SCHEMA "memory" CASCADE;
