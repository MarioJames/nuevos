-- +goose Up
-- create "relays" table
CREATE TABLE "runs"."relays" ("run_id" text NOT NULL, "tenant" text NOT NULL, "subject" text NOT NULL, "model" text NOT NULL, "token_hash" bytea NOT NULL, "expires_at" timestamptz NOT NULL, "input_tokens" bigint NOT NULL DEFAULT 0, "cached_tokens" bigint NOT NULL DEFAULT 0, "output_tokens" bigint NOT NULL DEFAULT 0, PRIMARY KEY ("run_id"), CONSTRAINT "relays_token_hash_key" UNIQUE ("token_hash"), CONSTRAINT "relays_run_id_fkey" FOREIGN KEY ("run_id") REFERENCES "runs"."runs" ("id") ON UPDATE NO ACTION ON DELETE CASCADE);

-- +goose Down
-- reverse: create "relays" table
DROP TABLE "runs"."relays";
