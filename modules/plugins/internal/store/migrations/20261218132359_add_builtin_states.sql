-- +goose Up
-- create "builtin_states" table
CREATE TABLE "plugins"."builtin_states" ("tenant" text NOT NULL, "name" text NOT NULL, "enabled" boolean NOT NULL, "updated_at" timestamptz NOT NULL DEFAULT now(), PRIMARY KEY ("tenant", "name"));

-- +goose Down
-- reverse: create "builtin_states" table
DROP TABLE "plugins"."builtin_states";
