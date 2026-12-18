-- +goose Up
-- modify "agents" table
ALTER TABLE "agents"."agents" ADD COLUMN "collections" text[] NULL;

-- +goose Down
-- reverse: modify "agents" table
ALTER TABLE "agents"."agents" DROP COLUMN "collections";
