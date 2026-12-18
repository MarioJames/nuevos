-- +goose Up
-- create "collections" table
CREATE TABLE "knowledge"."collections" ("tenant" text NOT NULL, "id" text NOT NULL, "name" text NOT NULL, "description" text NOT NULL DEFAULT '', "created_by" text NOT NULL, "created_at" timestamptz NOT NULL DEFAULT now(), PRIMARY KEY ("tenant", "id"));

-- +goose Down
-- reverse: create "collections" table
DROP TABLE "knowledge"."collections";
