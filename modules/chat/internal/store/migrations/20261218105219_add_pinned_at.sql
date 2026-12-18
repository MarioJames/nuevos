-- +goose Up
-- drop index "conversations_list_idx" from table: "conversations"
DROP INDEX "chat"."conversations_list_idx";
-- modify "conversations" table
ALTER TABLE "chat"."conversations" ADD COLUMN "pinned_at" timestamptz NULL, ADD COLUMN "auto_title" boolean NOT NULL DEFAULT true, ADD COLUMN "first_message" text NOT NULL DEFAULT '';
-- create index "conversations_list_idx" to table: "conversations"
CREATE INDEX "conversations_list_idx" ON "chat"."conversations" ("tenant", "created_by", "pinned_at" DESC NULLS LAST, "active_at" DESC);

-- +goose Down
-- reverse: create index "conversations_list_idx" to table: "conversations"
DROP INDEX "chat"."conversations_list_idx";
-- reverse: modify "conversations" table
ALTER TABLE "chat"."conversations" DROP COLUMN "first_message", DROP COLUMN "auto_title", DROP COLUMN "pinned_at";
-- reverse: drop index "conversations_list_idx" from table: "conversations"
CREATE INDEX "conversations_list_idx" ON "chat"."conversations" ("tenant", "created_by", "active_at" DESC);
