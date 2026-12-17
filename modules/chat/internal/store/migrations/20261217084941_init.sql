-- +goose Up
-- Add new schema named "chat"
CREATE SCHEMA "chat";
-- create "conversations" table
CREATE TABLE "chat"."conversations" ("tenant" text NOT NULL, "id" text NOT NULL, "created_by" text NOT NULL, "agent" text NOT NULL, "title" text NOT NULL, "run_id" text NOT NULL, "active_at" timestamptz NOT NULL DEFAULT now(), "created_at" timestamptz NOT NULL DEFAULT now(), PRIMARY KEY ("tenant", "id"));
-- create index "conversations_list_idx" to table: "conversations"
CREATE INDEX "conversations_list_idx" ON "chat"."conversations" ("tenant", "created_by", "active_at" DESC);
-- create "versions" table
CREATE TABLE "chat"."versions" ("tenant" text NOT NULL, "conversation_id" text NOT NULL, "run_id" text NOT NULL, "status" text NOT NULL DEFAULT 'running', "seq" bigint NOT NULL DEFAULT 0, "created_at" timestamptz NOT NULL DEFAULT now(), PRIMARY KEY ("tenant", "conversation_id", "run_id"), CONSTRAINT "versions_run_id_key" UNIQUE ("run_id"), CONSTRAINT "versions_tenant_conversation_id_fkey" FOREIGN KEY ("tenant", "conversation_id") REFERENCES "chat"."conversations" ("tenant", "id") ON UPDATE NO ACTION ON DELETE CASCADE);

-- +goose Down
-- reverse: create "versions" table
DROP TABLE "chat"."versions";
-- reverse: create index "conversations_list_idx" to table: "conversations"
DROP INDEX "chat"."conversations_list_idx";
-- reverse: create "conversations" table
DROP TABLE "chat"."conversations";
-- reverse: Add new schema named "chat"
DROP SCHEMA "chat" CASCADE;
