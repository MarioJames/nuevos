-- +goose Up
-- Add new schema named "schedules"
CREATE SCHEMA "schedules";
-- create "tasks" table
CREATE TABLE "schedules"."tasks" ("tenant" text NOT NULL, "id" text NOT NULL, "created_by" text NOT NULL, "name" text NOT NULL, "cron" text NOT NULL, "timezone" text NOT NULL, "request" json NOT NULL, "identity" json NOT NULL, "active" boolean NOT NULL, "paused_reason" text NOT NULL DEFAULT '', "next_at" timestamptz NULL, "created_at" timestamptz NOT NULL DEFAULT now(), "updated_at" timestamptz NOT NULL DEFAULT now(), PRIMARY KEY ("tenant", "id"));
-- create index "tasks_next_at_idx" to table: "tasks"
CREATE INDEX "tasks_next_at_idx" ON "schedules"."tasks" ("next_at") WHERE active;
-- create "starts" table
CREATE TABLE "schedules"."starts" ("tenant" text NOT NULL, "task_id" text NOT NULL, "at" timestamptz NOT NULL, "run_id" text NOT NULL DEFAULT '', "error" text NOT NULL DEFAULT '', "created_at" timestamptz NOT NULL DEFAULT now(), "seq" bigint NOT NULL DEFAULT 0, PRIMARY KEY ("tenant", "task_id", "at"), CONSTRAINT "starts_tenant_task_id_fkey" FOREIGN KEY ("tenant", "task_id") REFERENCES "schedules"."tasks" ("tenant", "id") ON UPDATE NO ACTION ON DELETE CASCADE);
-- create index "starts_run_idx" to table: "starts"
CREATE INDEX "starts_run_idx" ON "schedules"."starts" ("tenant", "run_id");

-- +goose Down
-- reverse: create index "starts_run_idx" to table: "starts"
DROP INDEX "schedules"."starts_run_idx";
-- reverse: create "starts" table
DROP TABLE "schedules"."starts";
-- reverse: create index "tasks_next_at_idx" to table: "tasks"
DROP INDEX "schedules"."tasks_next_at_idx";
-- reverse: create "tasks" table
DROP TABLE "schedules"."tasks";
-- reverse: Add new schema named "schedules"
DROP SCHEMA "schedules" CASCADE;
