-- +goose Up
-- Add new schema named "notices"
CREATE SCHEMA "notices";
-- create "notices" table
CREATE TABLE "notices"."notices" ("tenant" text NOT NULL, "subject" text NOT NULL, "key" text NOT NULL, "kind" text NOT NULL, "title" text NOT NULL, "href" text NOT NULL, "created_at" timestamptz NOT NULL DEFAULT now(), "read_at" timestamptz NULL, PRIMARY KEY ("tenant", "subject", "key"));

-- +goose Down
-- reverse: create "notices" table
DROP TABLE "notices"."notices";
-- reverse: Add new schema named "notices"
DROP SCHEMA "notices" CASCADE;
