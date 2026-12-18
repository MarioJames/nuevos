-- +goose Up
-- modify "agents" table
ALTER TABLE "agents"."agents" ADD COLUMN "external" jsonb NULL;

-- +goose Down
-- reverse: modify "agents" table
ALTER TABLE "agents"."agents" DROP COLUMN "external";
